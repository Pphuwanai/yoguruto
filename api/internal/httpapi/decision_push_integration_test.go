package httpapi_test

import (
	"context"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/notify"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

func TestDecisionPush(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Somchai", EmpType: "part_time", HourlyRate: 50, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPin(ctx, id, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	token, _ := j["token"].(string)
	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j = e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	owner, _ := j["token"].(string)

	pushes := func() [][2]string {
		t.Helper()
		rows, err := e.db.QueryContext(ctx, `select title, body from notifications
			where employee_id = $1 and kind = 'decision' and work_date is null order by id`, id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out [][2]string
		for rows.Next() {
			var p [2]string
			if err := rows.Scan(&p[0], &p[1]); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}
	ok := func(what string, code int, j map[string]any) {
		t.Helper()
		if code != 200 || j["ok"] != true {
			t.Fatalf("%s: %d %v", what, code, j)
		}
	}

	// GPS check-in without a shift (pending), then approved with a shift
	if _, j = e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 13.848560, "lng": 100.478406}); j["ok"] != true {
		t.Fatalf("check-in: %v", j)
	}
	_, me := e.do("GET", "/api/employee/me", token, nil)
	today, _ := me["today"].(string)
	att, err := e.st.FindAttendance(ctx, id, today)
	if err != nil || att == nil {
		t.Fatalf("attendance: %v %v", att, err)
	}
	code, j := e.do("POST", "/api/admin/attendance/"+itoa(att.ID)+"/approve", owner, map[string]any{"start": "10:00", "end": "18:00"})
	ok("approve", code, j)
	wantT, wantB := notify.AttendanceDecision(true, today, "10:00", "18:00")
	if p := pushes(); len(p) != 1 || p[0] != [2]string{wantT, wantB} {
		t.Fatalf("after approve: %q", p)
	}

	// reject the same day: one more push; rejecting again: no new push
	code, j = e.do("POST", "/api/admin/attendance/"+itoa(att.ID)+"/reject", owner, nil)
	ok("reject", code, j)
	code, j = e.do("POST", "/api/admin/attendance/"+itoa(att.ID)+"/reject", owner, nil)
	ok("reject again", code, j)
	wantT, wantB = notify.AttendanceDecision(false, today, "", "")
	if p := pushes(); len(p) != 2 || p[1] != [2]string{wantT, wantB} {
		t.Fatalf("after reject: %q", p)
	}

	// forgot-check-in requests: one approved, one rejected
	day := func(n int) string {
		d, _ := schedule.ParseDate(today)
		return schedule.FormatDate(d.Add(time.Duration(-n) * 24 * time.Hour))
	}
	reqID := func(date string) int {
		t.Helper()
		var rid int
		if err := e.db.QueryRowContext(ctx, `select id from checkin_requests where employee_id = $1 and work_date = $2::date`, id, date).Scan(&rid); err != nil {
			t.Fatal(err)
		}
		return rid
	}
	for _, d := range []string{day(1), day(2)} {
		_, j = e.do("POST", "/api/employee/forgot", token, map[string]any{"date": d, "time": "09:05", "reason": "แบตหมด"})
		if j["ok"] != true {
			t.Fatalf("forgot %s: %v", d, j)
		}
	}
	code, j = e.do("POST", "/api/admin/requests/"+itoa(reqID(day(1)))+"/decide", owner, map[string]any{"approve": true, "start": "09:00", "end": "17:00"})
	ok("decide approve", code, j)
	code, j = e.do("POST", "/api/admin/requests/"+itoa(reqID(day(2)))+"/decide", owner, map[string]any{"approve": false})
	ok("decide reject", code, j)
	p := pushes()
	if len(p) != 4 {
		t.Fatalf("pushes = %d, want 4: %q", len(p), p)
	}
	if wantT, wantB = notify.RequestDecision(true, day(1), "09:05"); p[2] != [2]string{wantT, wantB} {
		t.Fatalf("request approved push: %q", p[2])
	}
	if wantT, wantB = notify.RequestDecision(false, day(2), ""); p[3] != [2]string{wantT, wantB} {
		t.Fatalf("request rejected push: %q", p[3])
	}
}

// Joe checks in for a morning shift, the owner moves the shift to the evening and cancels the
// morning check-in: Joe can check in again and gets a push about the new shift.
func TestShiftMovedResetsCheckin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Joe", EmpType: "part_time", HourlyRate: 50, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPin(ctx, id, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	token, _ := j["token"].(string)
	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j = e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	owner, _ := j["token"].(string)
	_, me := e.do("GET", "/api/employee/me", token, nil)
	today, _ := me["today"].(string)
	at := map[string]any{"lat": 13.848560, "lng": 100.478406}

	shift := func(start, end string, reset bool) map[string]any {
		t.Helper()
		code, j := e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": today, "start": start, "end": end, "reset_checkin": reset})
		if code != 200 || j["ok"] != true {
			t.Fatalf("save shift: %d %v", code, j)
		}
		return j
	}
	shift("00:01", "08:00", false)
	if _, j = e.do("POST", "/api/employee/check-in", token, at); j["ok"] != true {
		t.Fatalf("morning check-in: %v", j)
	}

	// moving the shift without reset keeps the check-in: a second check-in is refused
	shift("16:00", "23:00", false)
	if _, j = e.do("POST", "/api/employee/check-in", token, at); j["ok"] == true {
		t.Fatalf("second check-in must be refused without reset: %v", j)
	}
	// with reset the check-in is gone and Joe can check in again
	if j := shift("16:00", "23:00", true); j["checkin_removed"] != true {
		t.Fatalf("reset: %v", j)
	}
	if a, _ := e.st.FindAttendance(ctx, id, today); a != nil {
		t.Fatalf("attendance still there: %+v", a)
	}
	if _, j = e.do("POST", "/api/employee/check-in", token, at); j["ok"] != true || j["status"] != "approved" {
		t.Fatalf("evening check-in: %v", j)
	}
	var title, body string
	if err := e.db.QueryRowContext(ctx, `select title, body from notifications where employee_id = $1 and kind = 'decision'`, id).Scan(&title, &body); err != nil {
		t.Fatal(err)
	}
	if wt, wb := notify.ShiftChangedRecheck(today, "16:00", "23:00"); title != wt || body != wb {
		t.Fatalf("push: %q %q", title, body)
	}
	// reset when there is nothing to remove: ok, no push
	if a, _ := e.st.FindAttendance(ctx, id, today); a != nil {
		if err := e.st.DeleteAttendance(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	if j := shift("17:00", "23:00", true); j["checkin_removed"] != false {
		t.Fatalf("reset without check-in: %v", j)
	}
	var n int
	_ = e.db.QueryRowContext(ctx, `select count(*) from notifications where employee_id = $1 and kind = 'decision'`, id).Scan(&n)
	if n != 1 {
		t.Fatalf("pushes = %d, want 1", n)
	}
}
