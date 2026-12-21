package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"yoguruto/api/internal/db/dbtest"
	"yoguruto/api/internal/migrate"
	"yoguruto/api/internal/store"
	"yoguruto/api/migrations"
)

var ctx = context.Background()

func newStore(t *testing.T) *store.Store {
	t.Helper()
	db := dbtest.New(t, true)
	if _, err := migrate.Run(ctx, db, migrations.FS, nil); err != nil {
		t.Fatal(err)
	}
	return store.New(db)
}

func ptr[T any](v T) *T { return &v }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newEmp(t *testing.T, s *store.Store, name, typ string) int {
	t.Helper()
	id, err := s.SaveEmployee(ctx, store.Employee{Name: name, EmpType: typ, HourlyRate: 50, MonthlySalary: 15000, LateRatePerMin: 2, Active: true})
	must(t, err)
	return id
}

func TestSettingsAndAppState(t *testing.T) {
	s := newStore(t)
	st, err := s.GetSettings(ctx)
	must(t, err)
	if st.ShopName != "Yoguruto" || st.StandardMinutes != 540 || st.OTMultiplier != 1.5 || st.BreakMinutes != 60 || st.BreakMinShiftMinutes != 360 {
		t.Fatalf("defaults: %+v", st)
	}
	st.GraceMinutes, st.ShopName = 5, "Shop"
	must(t, s.SaveSettings(ctx, st))
	got, _ := s.GetSettings(ctx)
	if got.GraceMinutes != 5 || got.ShopName != "Shop" {
		t.Fatalf("%+v", got)
	}
	st.GraceMinutes = 999
	if err := s.SaveSettings(ctx, st); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}

	a, err := s.GetAppState(ctx)
	must(t, err)
	if len(a.CronSecret) < 32 || a.APIURL != nil || a.VAPIDPublic != nil || a.VAPIDPrivateJWK != nil {
		t.Fatalf("%+v", a)
	}
	must(t, s.SetAPIURL(ctx, "https://api.test"))
	ok, err := s.SetVAPIDIfAbsent(ctx, "PUB", []byte(`{"kty":"EC","d":"x"}`))
	must(t, err)
	ok2, _ := s.SetVAPIDIfAbsent(ctx, "OTHER", []byte(`{}`))
	if !ok || ok2 {
		t.Fatalf("vapid set once: %v %v", ok, ok2)
	}
	now := time.Now().Truncate(time.Second)
	must(t, s.RecordTick(ctx, now))
	must(t, s.RecordPush(ctx, now, "sent 1"))
	a, _ = s.GetAppState(ctx)
	if *a.APIURL != "https://api.test" || *a.VAPIDPublic != "PUB" || !a.LastTickAt.Equal(now) || *a.LastPushResult != "sent 1" {
		t.Fatalf("%+v", a)
	}
	var jwk map[string]string
	if err := jsonUnmarshal(a.VAPIDPrivateJWK, &jwk); err != nil || jwk["d"] != "x" {
		t.Fatalf("jwk %s %v", a.VAPIDPrivateJWK, err)
	}
}

func TestBranches(t *testing.T) {
	s := newStore(t)
	l, err := s.ListBranches(ctx, true)
	must(t, err)
	if len(l) != 2 || l[0].Name != "สาขา 1" || l[0].Sort != 1 || l[1].RadiusM != 150 {
		t.Fatalf("%+v", l)
	}
	id, err := s.SaveBranch(ctx, store.Branch{Name: "B3", Lat: 1, Lng: 2, RadiusM: 100, Active: true})
	must(t, err)
	_, err = s.SaveBranch(ctx, store.Branch{ID: id, Name: "B3x", Lat: 1, Lng: 2, RadiusM: 100, Active: false})
	must(t, err)
	all, _ := s.ListBranches(ctx, false)
	act, _ := s.ListBranches(ctx, true)
	if len(all) != 3 || len(act) != 2 || all[2].Name != "B3x" || all[2].Sort != 3 {
		t.Fatalf("%+v", all)
	}
	if _, err := s.SaveBranch(ctx, store.Branch{ID: 999, Name: "x", RadiusM: 100}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := s.SaveBranch(ctx, store.Branch{Name: "bad", Lat: 100, RadiusM: 100}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("%v", err)
	}
}

func TestEmployeesPinDeviceFlow(t *testing.T) {
	s := newStore(t)
	a := newEmp(t, s, "Alice", "part_time")
	b := newEmp(t, s, "Bob", "full_time")
	if _, err := s.SaveEmployee(ctx, store.Employee{Name: "x", EmpType: "boss", Active: true}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("emp_type check: %v", err)
	}

	must(t, s.SetPin(ctx, a, "hashA"))
	if err := s.SetPin(ctx, b, "hashA"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate pin: %v", err)
	}
	if err := s.SetPin(ctx, 999, "zz"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	list, _ := s.ListEmployeesAdmin(ctx)
	if len(list) != 2 || list[0].Name != "Alice" || list[0].PinHash == nil || list[0].Device != nil || list[0].Push {
		t.Fatalf("%+v", list)
	}

	// two concurrent activations with the same PIN: exactly one wins
	var wg sync.WaitGroup
	res := make([]error, 2)
	for i := range res {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, res[i] = s.ActivateWithPin(ctx, "hashA", []string{"tok1", "tok2"}[i], ptr("UA"))
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, e := range res {
		if e == nil {
			wins++
		} else if !errors.Is(e, store.ErrNotFound) {
			t.Fatalf("unexpected %v", e)
		}
	}
	if wins != 1 {
		t.Fatalf("activations won = %d", wins)
	}
	if _, err := s.ActivateWithPin(ctx, "hashA", "tok3", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("PIN must be one-time: %v", err)
	}
	winTok := "tok1"
	if res[0] != nil {
		winTok = "tok2"
	}
	now := time.Now()
	d, err := s.AuthDevice(ctx, winTok, now)
	must(t, err)
	if d.EmployeeID != a {
		t.Fatalf("%+v", d)
	}
	if _, err := s.AuthDevice(ctx, "nope", now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}

	// push subscription: one per device
	must(t, s.SaveSubscription(ctx, d.DeviceID, a, store.Subscription{Endpoint: "https://p/1", P256dh: "k", Auth: "a"}))
	must(t, s.SaveSubscription(ctx, d.DeviceID, a, store.Subscription{Endpoint: "https://p/2", P256dh: "k2", Auth: "a2"}))
	must(t, s.SaveSubscription(ctx, d.DeviceID, a, store.Subscription{Endpoint: "https://p/2", P256dh: "k3", Auth: "a3"}))
	if ok, _ := s.HasSubscription(ctx, d.DeviceID); !ok {
		t.Fatal("no subscription")
	}
	list, _ = s.ListEmployeesAdmin(ctx)
	if list[0].Device == nil || !list[0].Push || list[0].PinHash != nil || list[0].Device.UserAgent == nil {
		t.Fatalf("%+v", list[0])
	}

	// a new PIN revokes the device and subscriptions
	must(t, s.SetPin(ctx, a, "hashA2"))
	if _, err := s.AuthDevice(ctx, winTok, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("device should be revoked: %v", err)
	}
	if ok, _ := s.HasSubscription(ctx, d.DeviceID); ok {
		t.Fatal("subscriptions survived")
	}
	// activate again, then RevokeDevice clears the device and the pin
	act, err := s.ActivateWithPin(ctx, "hashA2", "tok9", nil)
	must(t, err)
	if act.Name != "Alice" {
		t.Fatalf("%+v", act)
	}
	must(t, s.SetPin(ctx, a, "hashA3"))
	must(t, s.RevokeDevice(ctx, a))
	e, _ := s.GetEmployee(ctx, a)
	if e.PinHash != nil {
		t.Fatal("pin not cleared by revoke")
	}

	// deactivation revokes everything and blocks PIN activation
	must(t, s.SetPin(ctx, b, "hashB"))
	e, _ = s.GetEmployee(ctx, b)
	e.Active = false
	if _, err := s.SaveEmployee(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ActivateWithPin(ctx, "hashB", "tokb", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("inactive employee activated: %v", err)
	}
	if _, err := s.SaveEmployee(ctx, store.Employee{ID: 999, Name: "n", EmpType: "part_time"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestShiftsAndNotificationReset(t *testing.T) {
	s := newStore(t)
	e := newEmp(t, s, "Alice", "part_time")
	d := "2026-12-21"
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: e, WorkDate: d, StartTime: "10:00", EndTime: "19:00", BranchID: ptr(1)}))
	for _, k := range []string{"start", "end"} {
		c, err := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: k, Title: "t", Body: "b"})
		must(t, err)
		if !c {
			t.Fatal("not created")
		}
	}
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "start", Title: "t", Body: "b"}); c {
		t.Fatal("duplicate reminder created")
	}
	// same times: nothing reset
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: e, WorkDate: d, StartTime: "10:00:00", EndTime: "19:00:00", BranchID: ptr(1)}))
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "end", Title: "t", Body: "b"}); c {
		t.Fatal("end reset without change")
	}
	// end changes: end reset only
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: e, WorkDate: d, StartTime: "10:00", EndTime: "20:00"}))
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "start", Title: "t", Body: "b"}); c {
		t.Fatal("start reset on end change")
	}
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "end", Title: "t", Body: "b"}); !c {
		t.Fatal("end not reset")
	}
	// start changes
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: e, WorkDate: d, StartTime: "11:00", EndTime: "20:00"}))
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "start", Title: "t", Body: "b"}); !c {
		t.Fatal("start not reset")
	}
	if err := s.SaveShift(ctx, store.Shift{EmployeeID: e, WorkDate: d, StartTime: "20:00", EndTime: "10:00"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("end<=start: %v", err)
	}

	v, err := s.FindShift(ctx, e, d)
	must(t, err)
	if v == nil || v.StartTime != "11:00:00" || v.EndTime != "20:00:00" || v.BranchName != nil || v.AttendanceStatus != nil || v.WorkDate != d {
		t.Fatalf("%+v", v)
	}
	if v, _ := s.FindShift(ctx, e, "2026-12-22"); v != nil {
		t.Fatal("unexpected shift")
	}

	// copy-week style insert: existing is kept
	n, err := s.InsertShiftsIfAbsent(ctx, []store.Shift{
		{EmployeeID: e, WorkDate: d, StartTime: "01:00", EndTime: "02:00"},
		{EmployeeID: e, WorkDate: "2026-12-28", StartTime: "10:00", EndTime: "19:00"},
	})
	must(t, err)
	if n != 1 {
		t.Fatalf("inserted %d", n)
	}
	l, _ := s.ListShifts(ctx, "2026-12-21", "2026-12-31", nil)
	if len(l) != 2 || l[0].StartTime != "11:00:00" || !l[0].EmployeeActive {
		t.Fatalf("%+v", l)
	}
	must(t, s.DeleteShift(ctx, e, d))
	must(t, s.DeleteShift(ctx, e, d))
	l, _ = s.ListShifts(ctx, "2026-12-21", "2026-12-31", &e)
	if len(l) != 1 {
		t.Fatalf("%+v", l)
	}
}

func TestAttendanceFlows(t *testing.T) {
	s := newStore(t)
	e := newEmp(t, s, "Alice", "part_time")
	d := "2026-12-21"
	at := time.Date(2026, 12, 21, 10, 5, 0, 0, time.FixedZone("ict", 7*3600))

	// concurrent check-ins: exactly one row
	var wg sync.WaitGroup
	created := make([]bool, 5)
	for i := range created {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, c, err := s.InsertCheckin(ctx, store.Attendance{EmployeeID: e, WorkDate: d, CheckInAt: at, Status: "pending", Source: "gps",
				BranchID: ptr(1), Lat: ptr(13.0), Lng: ptr(100.0), DistanceM: ptr(12.5)})
			if err != nil {
				t.Error(err)
			}
			created[i] = c
		}(i)
	}
	wg.Wait()
	n := 0
	for _, c := range created {
		if c {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("created %d rows", n)
	}
	a, err := s.FindAttendance(ctx, e, d)
	must(t, err)
	if a == nil || a.Status != "pending" || !a.CheckInAt.Equal(at) || *a.DistanceM != 12.5 || a.WorkDate != d {
		t.Fatalf("%+v", a)
	}
	if x, _ := s.FindAttendance(ctx, e, "2026-01-01"); x != nil {
		t.Fatal("phantom attendance")
	}

	// pending list + count
	pl, err := s.ListPendingAttendance(ctx)
	must(t, err)
	if len(pl) != 1 || pl[0].Name != "Alice" || pl[0].BranchName == nil || pl[0].ShiftStart != nil {
		t.Fatalf("%+v", pl)
	}
	if na, nr, _ := s.CountPending(ctx); na != 1 || nr != 0 {
		t.Fatalf("%d %d", na, nr)
	}

	// approve creates the shift
	now := time.Now()
	must(t, s.ApproveAttendance(ctx, a.ID, "10:00", "19:00", nil, now))
	a2, _ := s.GetAttendance(ctx, a.ID)
	sh, _ := s.FindShift(ctx, e, d)
	if a2.Status != "approved" || a2.DecidedAt == nil || sh == nil || sh.EndTime != "19:00:00" || *sh.BranchID != 1 {
		t.Fatalf("%+v %+v", a2, sh)
	}
	if err := s.ApproveAttendance(ctx, 9999, "10:00", "19:00", nil, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	must(t, s.SetAttendanceStatus(ctx, a.ID, "rejected", now))
	if err := s.SetAttendanceStatus(ctx, 9999, "rejected", now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}

	// admin set checkin: rejected -> statusIfNew, otherwise unchanged
	must(t, s.AdminSetCheckin(ctx, e, d, at.Add(time.Hour), "approved", now))
	a2, _ = s.GetAttendance(ctx, a.ID)
	if a2.Status != "approved" || a2.Source != "admin" || !a2.CheckInAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("%+v", a2)
	}
	must(t, s.AdminSetCheckin(ctx, e, d, at, "pending", now))
	a2, _ = s.GetAttendance(ctx, a.ID)
	if a2.Status != "approved" {
		t.Fatalf("status must stay approved: %s", a2.Status)
	}
	must(t, s.DeleteAttendance(ctx, a.ID))
	must(t, s.DeleteAttendance(ctx, a.ID))
	if x, _ := s.FindAttendance(ctx, e, d); x != nil {
		t.Fatal("not deleted")
	}
}

func TestRequests(t *testing.T) {
	s := newStore(t)
	e := newEmp(t, s, "Alice", "part_time")
	d := "2026-12-20"
	id, err := s.CreateRequest(ctx, e, d, "09:30", ptr("forgot"))
	must(t, err)
	if has, _ := s.HasPendingRequest(ctx, e, d); !has {
		t.Fatal("pending not found")
	}
	if _, err := s.CreateRequest(ctx, e, d, "09:45", nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("%v", err)
	}
	pr, err := s.ListPendingRequests(ctx)
	must(t, err)
	if len(pr) != 1 || pr[0].RequestedTime != "09:30:00" || pr[0].Name != "Alice" || pr[0].ShiftStart != nil {
		t.Fatalf("%+v", pr)
	}
	now := time.Now()

	// approving without a shift fails and changes nothing
	if err := s.DecideRequest(ctx, store.DecideInput{RequestID: id, Approve: true, Now: now}); !errors.Is(err, store.ErrNoShift) {
		t.Fatalf("%v", err)
	}
	if err := s.DecideRequest(ctx, store.DecideInput{RequestID: id, Approve: true, Start: ptr("10:00"), Now: now}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("%v", err)
	}
	if a, _ := s.FindAttendance(ctx, e, d); a != nil {
		t.Fatal("attendance leaked from failed decision")
	}
	must(t, s.DecideRequest(ctx, store.DecideInput{RequestID: id, Approve: true, Time: ptr("10:12"),
		Start: ptr("10:00"), End: ptr("19:00"), BranchID: ptr(2), Now: now}))
	a, _ := s.FindAttendance(ctx, e, d)
	if a == nil || a.Status != "approved" || a.Source != "request" || *a.BranchID != 2 || *a.Note != "forgot" {
		t.Fatalf("%+v", a)
	}
	if want := time.Date(2026, 12, 20, 10, 12, 0, 0, time.FixedZone("ict", 7*3600)); !a.CheckInAt.Equal(want) {
		t.Fatalf("check_in_at %v want %v", a.CheckInAt, want)
	}
	if err := s.DecideRequest(ctx, store.DecideInput{RequestID: id, Approve: false, Now: now}); !errors.Is(err, store.ErrAlreadyDecided) {
		t.Fatalf("%v", err)
	}
	if err := s.DecideRequest(ctx, store.DecideInput{RequestID: 999, Now: now}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	// reject path
	id2, _ := s.CreateRequest(ctx, e, "2026-12-19", "09:00", nil)
	must(t, s.DecideRequest(ctx, store.DecideInput{RequestID: id2, Approve: false, Now: now}))
	reqs, err := s.ListEmployeeRequests(ctx, e, now.Add(-time.Hour), 10)
	must(t, err)
	if len(reqs) != 2 || reqs[0].WorkDate != d || reqs[0].Status != "approved" || reqs[1].Status != "rejected" || reqs[1].DecidedAt == nil {
		t.Fatalf("%+v", reqs)
	}
}

func TestDayRecords(t *testing.T) {
	s := newStore(t)
	a := newEmp(t, s, "Alice", "part_time")
	b := newEmp(t, s, "Bob", "full_time")
	c := newEmp(t, s, "Cara", "part_time")
	d := "2026-12-21"
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: a, WorkDate: d, StartTime: "10:00", EndTime: "19:00", BranchID: ptr(1)}))
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: b, WorkDate: d, StartTime: "09:00", EndTime: "18:00"})) // absent
	_, _, err := s.InsertCheckin(ctx, store.Attendance{EmployeeID: a, WorkDate: d, CheckInAt: time.Now(), Status: "approved", Source: "gps", BranchID: ptr(2)})
	must(t, err)
	_, _, _ = s.InsertCheckin(ctx, store.Attendance{EmployeeID: c, WorkDate: d, CheckInAt: time.Now(), Status: "pending", Source: "gps"}) // no shift
	must(t, s.SaveShift(ctx, store.Shift{EmployeeID: a, WorkDate: "2026-12-30", StartTime: "10:00", EndTime: "15:00"}))

	recs, err := s.ListDayRecords(ctx, "2026-12-01", "2026-12-31", nil)
	must(t, err)
	if len(recs) != 4 {
		t.Fatalf("%d records: %+v", len(recs), recs)
	}
	// ordered by date, shift start (no-shift last)
	if recs[0].Employee.Name != "Bob" || recs[0].Att != nil || recs[0].Shift == nil || recs[0].WorkDate != d {
		t.Fatalf("%+v", recs[0])
	}
	if r := recs[1]; r.Employee.Name != "Alice" || r.Att == nil || r.Shift == nil || *r.Shift.BranchName != "สาขา 1" || *r.Att.BranchName != "The Walk ราชพฤกษ์" ||
		r.Employee.HourlyRate != 50 || r.Att.Status != "approved" {
		t.Fatalf("%+v", r)
	}
	if r := recs[2]; r.Employee.Name != "Cara" || r.Shift != nil || r.Att == nil || r.Att.Status != "pending" {
		t.Fatalf("%+v", r)
	}
	one, _ := s.ListDayRecords(ctx, "2026-12-01", "2026-12-31", &a)
	if len(one) != 2 {
		t.Fatalf("%d", len(one))
	}

	day, err := s.ListDay(ctx, d)
	must(t, err)
	if len(day) != 3 {
		t.Fatalf("day rows %d", len(day))
	}
	// inactive employee without shift/attendance is hidden; an idle active one is shown
	idle := newEmp(t, s, "Zed", "part_time")
	e, _ := s.GetEmployee(ctx, c)
	e.Active = false
	_, _ = s.SaveEmployee(ctx, e)
	day, _ = s.ListDay(ctx, "2026-12-22")
	if len(day) != 3 || day[0].Employee.ID == c {
		t.Fatalf("%+v", day)
	}
	found := false
	for _, r := range day {
		if r.Employee.ID == idle && r.Shift == nil && r.Att == nil && r.WorkDate == "2026-12-22" {
			found = true
		}
	}
	if !found {
		t.Fatal("idle active employee missing")
	}
}

func TestNotificationsQueue(t *testing.T) {
	s := newStore(t)
	a := newEmp(t, s, "Alice", "part_time")
	b := newEmp(t, s, "Bob", "part_time")
	must(t, s.SetPin(ctx, a, "h"))
	act, err := s.ActivateWithPin(ctx, "h", "tk", nil)
	must(t, err)
	dev, _ := s.AuthDevice(ctx, "tk", time.Now())
	_ = act
	must(t, s.SaveSubscription(ctx, dev.DeviceID, a, store.Subscription{Endpoint: "https://p/a", P256dh: "k", Auth: "x"}))

	d := "2026-12-21"
	for _, n := range []store.Notification{
		{EmployeeID: a, WorkDate: &d, Kind: "start", Title: "t1", Body: "b1"},
		{EmployeeID: b, WorkDate: &d, Kind: "end", Title: "t2", Body: "b2"},
		{EmployeeID: a, Kind: "test", Title: "t3", Body: "b3"},
		{EmployeeID: a, Kind: "test", Title: "t4", Body: "b4"},
	} {
		c, err := s.InsertNotification(ctx, n)
		must(t, err)
		if !c {
			t.Fatalf("not created: %+v", n)
		}
	}
	if ok, _ := s.HasRecentTestNotification(ctx, a, time.Now().Add(-time.Minute)); !ok {
		t.Fatal("recent test not found")
	}
	if ok, _ := s.HasRecentTestNotification(ctx, b, time.Now().Add(-time.Minute)); ok {
		t.Fatal("false recent test")
	}
	now := time.Now()
	out, err := s.ClaimNotifications(ctx, now, now.Add(-2*time.Hour), 3)
	must(t, err)
	if len(out) != 3 || out[0].Title != "t1" || len(out[0].Subs) != 1 || out[0].Subs[0].Endpoint != "https://p/a" || out[1].Subs == nil || len(out[1].Subs) != 0 {
		t.Fatalf("%+v", out)
	}
	out2, _ := s.ClaimNotifications(ctx, now, now.Add(-2*time.Hour), 10)
	if len(out2) != 1 || out2[0].Title != "t4" {
		t.Fatalf("second claim %+v", out2)
	}
	if out3, _ := s.ClaimNotifications(ctx, now, now.Add(-2*time.Hour), 10); len(out3) != 0 {
		t.Fatal("claimed twice")
	}
	must(t, s.ReportNotification(ctx, out[0].ID, "ok 201"))
	must(t, s.DeleteSubscriptions(ctx, []string{"https://p/a", "https://gone"}))
	must(t, s.DeleteSubscriptions(ctx, nil))
	if ok, _ := s.HasSubscription(ctx, dev.DeviceID); ok {
		t.Fatal("subscription not deleted")
	}
}

func TestOwnersSessionsAttempts(t *testing.T) {
	s := newStore(t)
	if n, _ := s.CountOwners(ctx); n != 0 {
		t.Fatal(n)
	}
	var wg sync.WaitGroup
	created := make([]bool, 4)
	for i := range created {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := s.CreateOwnerIfNone(ctx, []string{"a@x", "b@x", "c@x", "d@x"}[i], "hash")
			if err != nil {
				t.Error(err)
			}
			created[i] = c
		}(i)
	}
	wg.Wait()
	k := 0
	for _, c := range created {
		if c {
			k++
		}
	}
	if k != 1 {
		t.Fatalf("owners created %d", k)
	}
	if _, err := s.CreateOwnerIfNone(ctx, "UPPER@x", "h"); err != nil {
		t.Logf("second create: %v", err) // returns (false, nil) because table not empty
	}
	var o store.Owner
	for _, em := range []string{"a@x", "b@x", "c@x", "d@x"} {
		if x, err := s.FindOwnerByEmail(ctx, em); err == nil {
			o = x
		}
	}
	if o.ID == 0 || o.PasswordHash != "hash" {
		t.Fatalf("%+v", o)
	}
	if _, err := s.FindOwnerByEmail(ctx, "nobody@x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	now := time.Now()
	must(t, s.CreateSession(ctx, "s1", o.ID, now.Add(24*time.Hour)))
	must(t, s.CreateSession(ctx, "s2", o.ID, now.Add(24*time.Hour)))
	must(t, s.CreateSession(ctx, "old", o.ID, now.Add(-time.Hour)))
	got, err := s.TouchSession(ctx, "s1", now, now.Add(30*24*time.Hour))
	must(t, err)
	if got.ID != o.ID || got.Email != o.Email {
		t.Fatalf("%+v", got)
	}
	if _, err := s.TouchSession(ctx, "old", now, now.Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired session accepted: %v", err)
	}
	must(t, s.SetOwnerPasswordHash(ctx, o.ID, "newhash", ptr("s1")))
	if _, err := s.TouchSession(ctx, "s2", now, now.Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other session survived password change: %v", err)
	}
	if _, err := s.TouchSession(ctx, "s1", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOwnerPasswordHash(ctx, 999, "x", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	must(t, s.DeleteSession(ctx, "s1"))
	must(t, s.DeleteSession(ctx, "s1"))

	// attempts
	for i := 0; i < 3; i++ {
		must(t, s.RecordAttempt(ctx, "owner", "a@x", false, now))
	}
	must(t, s.RecordAttempt(ctx, "owner", "a@x", true, now))
	must(t, s.RecordAttempt(ctx, "owner", "b@x", false, now))
	must(t, s.RecordAttempt(ctx, "pin", "", false, now.Add(-20*time.Minute)))
	must(t, s.RecordAttempt(ctx, "pin", "", false, now))
	if n, _ := s.CountFailures(ctx, "owner", "a@x", now.Add(-15*time.Minute)); n != 3 {
		t.Fatalf("owner failures %d", n)
	}
	if n, _ := s.CountFailures(ctx, "pin", "", now.Add(-15*time.Minute)); n != 1 {
		t.Fatalf("pin failures %d", n)
	}
	e := newEmp(t, s, "Alice", "part_time")
	d := "2026-12-21"
	_, _ = s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "start", Title: "t", Body: "b"})
	must(t, s.Prune(ctx, now, now.Add(time.Minute), now.Add(time.Minute)))
	if n, _ := s.CountFailures(ctx, "pin", "", now.Add(-time.Hour)); n != 0 {
		t.Fatalf("attempts not pruned: %d", n)
	}
	if c, _ := s.InsertNotification(ctx, store.Notification{EmployeeID: e, WorkDate: &d, Kind: "start", Title: "t", Body: "b"}); !c {
		t.Fatal("notification not pruned")
	}
}

func TestWithTxRollback(t *testing.T) {
	s := newStore(t)
	boom := errors.New("boom")
	err := s.WithTx(ctx, func(tx *store.Store) error {
		if _, err := tx.SaveBranch(ctx, store.Branch{Name: "tmp", Lat: 1, Lng: 1, RadiusM: 100, Active: true}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if l, _ := s.ListBranches(ctx, false); len(l) != 2 {
		t.Fatalf("rollback failed: %d branches", len(l))
	}
	must(t, s.Ping(ctx))
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
