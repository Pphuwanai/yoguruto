package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"yoguruto/api/internal/attendance"
	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/notify"
	"yoguruto/api/internal/payroll"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

type empHandler func(ctx context.Context, r *http.Request, token string) (any, error)

// emp wraps an employee handler: it answers 200 with {ok:true,...} or {ok:false,error}.
// A missing / unknown token yields {"ok":false,"error":"device_revoked"}.
func (s *Server) emp(h empHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		v, err := h(ctx, r, bearer(r))
		if err != nil {
			var ee *empError
			if errors.As(err, &ee) {
				writeJSON(w, 200, ee.body())
				return
			}
			s.fail(w, r, err, true)
			return
		}
		writeJSON(w, 200, v)
	}
}

// empError is a business-rule failure answered as 200 {ok:false,error,...}.
type empError struct {
	msg   string
	extra map[string]any
}

func (e *empError) Error() string { return e.msg }

func (e *empError) body() map[string]any {
	m := map[string]any{"ok": false, "error": e.msg}
	for k, v := range e.extra {
		m[k] = v
	}
	return m
}

func fail(err error) error { return &empError{msg: err.Error()} }

var errRevoked = &empError{msg: "device_revoked"}

// device resolves the bearer token to a device (and stamps last_seen).
func (s *Server) device(ctx context.Context, token string) (store.DeviceAuth, error) {
	if !auth.TokenPlausible(token) {
		return store.DeviceAuth{}, errRevoked
	}
	d, err := s.st.AuthDevice(ctx, auth.HashToken(token), time.Now())
	if errors.Is(err, store.ErrNotFound) {
		return d, errRevoked
	}
	return d, err
}

// ---------------------------------------------------------------- activate

func (s *Server) empActivate(ctx context.Context, r *http.Request, _ string) (any, error) {
	var b struct {
		PIN       string `json:"pin"`
		UserAgent string `json:"user_agent"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.UserAgent == "" {
		b.UserAgent = r.UserAgent()
	}
	now := time.Now()
	n, err := s.st.CountFailures(ctx, auth.KindPIN, "", auth.WindowStart(now))
	if err != nil {
		return nil, err
	}
	if auth.Limited(n) {
		return nil, fail(auth.ErrPINRateLimited)
	}
	token, err := auth.NewToken()
	if err != nil {
		return nil, err
	}
	act, err := s.st.ActivateWithPin(ctx, auth.HashPIN(b.PIN), auth.HashToken(token), &b.UserAgent)
	if errors.Is(err, store.ErrNotFound) {
		if e := s.st.RecordAttempt(ctx, auth.KindPIN, "", false, now); e != nil {
			return nil, e
		}
		return nil, fail(auth.ErrPINInvalid)
	}
	if err != nil {
		return nil, err
	}
	if err := s.st.RecordAttempt(ctx, auth.KindPIN, "", true, now); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "token": token,
		"employee": map[string]any{"id": act.EmployeeID, "name": act.Name, "nickname": act.Nickname}}, nil
}

// ---------------------------------------------------------------- me

type jBranchPub struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
	RadiusM int     `json:"radius_m"`
}

type jShiftToday struct {
	WorkDate   string  `json:"work_date"`
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	BranchName *string `json:"branch_name"`
}

type jAttToday struct {
	ID          int     `json:"id"`
	CheckInAt   *tstamp `json:"check_in_at"`
	Status      string  `json:"status"`
	Source      string  `json:"source"`
	BranchName  *string `json:"branch_name"`
	LateMin     int     `json:"late_min"`
	ExpectedEnd *tstamp `json:"expected_end"`
	HasShift    bool    `json:"has_shift"`
}

type jRequest struct {
	ID            int     `json:"id"`
	WorkDate      string  `json:"work_date"`
	RequestedTime string  `json:"requested_time"`
	Reason        *string `json:"reason"`
	Status        string  `json:"status"`
	CreatedAt     *tstamp `json:"created_at"`
}

func (s *Server) empMe(ctx context.Context, _ *http.Request, token string) (any, error) {
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	today := schedule.Today(now)
	todayS := schedule.FormatDate(today)
	e, err := s.st.GetEmployee(ctx, dev.EmployeeID)
	if err != nil {
		return nil, err
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.st.ListBranches(ctx, false)
	if err != nil {
		return nil, err
	}
	branches := []jBranchPub{}
	names := map[int]string{}
	for _, b := range all {
		names[b.ID] = b.Name
		if b.Active {
			branches = append(branches, jBranchPub{b.ID, b.Name, b.Lat, b.Lng, b.RadiusM})
		}
	}
	shifts, err := s.st.ListShifts(ctx, todayS, schedule.FormatDate(schedule.AddDays(today, 13)), &e.ID)
	if err != nil {
		return nil, err
	}
	upcoming := []jShiftToday{}
	var shiftToday *jShiftToday
	var todayShift *store.ShiftRec
	for _, sh := range shifts {
		j := jShiftToday{sh.WorkDate, sh.StartTime, sh.EndTime, sh.BranchName}
		upcoming = append(upcoming, j)
		if sh.WorkDate == todayS {
			jj := j
			shiftToday = &jj
			todayShift = &store.ShiftRec{Shift: sh.Shift, BranchName: sh.BranchName}
		}
	}
	var attToday *jAttToday
	att, err := s.st.FindAttendance(ctx, e.ID, todayS)
	if err != nil {
		return nil, err
	}
	if att != nil {
		c := payroll.CalcDay(today, payroll.Employee{ID: e.ID, Type: e.EmpType}, pShift(todayShift), att.CheckInAt, pSettings(st))
		var bn *string
		if att.BranchID != nil {
			if n, ok := names[*att.BranchID]; ok {
				bn = &n
			}
		}
		attToday = &jAttToday{ID: att.ID, CheckInAt: ts(att.CheckInAt), Status: att.Status, Source: att.Source, BranchName: bn,
			LateMin: c.LateMin, ExpectedEnd: ts(c.EndTS), HasShift: c.HasShift}
	}
	reqs, err := s.st.ListEmployeeRequests(ctx, e.ID, now.Add(-45*24*time.Hour), 10)
	if err != nil {
		return nil, err
	}
	jr := []jRequest{}
	for _, q := range reqs {
		jr = append(jr, jRequest{q.ID, q.WorkDate, q.RequestedTime, q.Reason, q.Status, ts(q.CreatedAt)})
	}
	push, err := s.st.HasSubscription(ctx, dev.DeviceID)
	if err != nil {
		return nil, err
	}
	unseen, err := s.st.CountUnseenReplies(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	// today and the next 2 days: who works (only on days the caller works themselves: names, times,
	// branch; the caller is flagged "me") and the caller's own day off / leave.
	const aheadDays = 2
	lastS := schedule.FormatDate(schedule.AddDays(today, aheadDays))
	team, err := s.st.ListTeamShifts(ctx, todayS, lastS)
	if err != nil {
		return nil, err
	}
	leaves, err := s.st.ListLeaves(ctx, todayS, lastS, &e.ID)
	if err != nil {
		return nil, err
	}
	type jTeam struct {
		Name       string  `json:"name"`
		StartTime  string  `json:"start_time"`
		EndTime    string  `json:"end_time"`
		BranchName *string `json:"branch_name"`
		Me         bool    `json:"me"`
	}
	type jMyLeave struct {
		Kind string  `json:"kind"`
		Note *string `json:"note"`
	}
	type jDay struct {
		Date  string    `json:"date"`
		Team  []jTeam   `json:"team"`  // null unless the caller has a shift that day
		Leave *jMyLeave `json:"leave"` // null unless the caller is off that day
	}
	byDay := map[string][]jTeam{}
	mine := map[string]bool{}
	for _, t := range team {
		byDay[t.WorkDate] = append(byDay[t.WorkDate], jTeam{t.Name, hmS(t.StartTime), hmS(t.EndTime), t.BranchName, t.EmployeeID == e.ID})
		if t.EmployeeID == e.ID {
			mine[t.WorkDate] = true
		}
	}
	myLeave := map[string]*jMyLeave{}
	for _, l := range leaves {
		myLeave[l.WorkDate] = &jMyLeave{l.Kind, l.Note}
	}
	days := make([]jDay, 0, aheadDays+1)
	for n := 0; n <= aheadDays; n++ {
		ds := schedule.FormatDate(schedule.AddDays(today, n))
		d := jDay{Date: ds, Leave: myLeave[ds]}
		if mine[ds] {
			d.Team = byDay[ds]
		}
		days = append(days, d)
	}
	return map[string]any{
		"ok": true, "now": ts(now), "today": todayS,
		"employee": map[string]any{"id": e.ID, "name": e.Name, "nickname": e.Nickname, "emp_type": e.EmpType},
		"settings": map[string]any{"grace_minutes": st.GraceMinutes, "notify_before_minutes": st.NotifyBeforeMinutes,
			"standard_minutes": st.StandardMinutes, "shop_name": st.ShopName},
		"branches": branches, "shift_today": shiftToday, "attendance_today": attToday,
		"upcoming": upcoming, "requests": jr, "push_enabled": push, "unseen_replies": unseen,
		"days": days,
	}, nil
}

// ---------------------------------------------------------------- check-in

func (s *Server) empCheckIn(ctx context.Context, r *http.Request, token string) (any, error) {
	var b struct {
		Lat      *float64 `json:"lat"`
		Lng      *float64 `json:"lng"`
		Accuracy *float64 `json:"accuracy"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	todayS := schedule.FormatDate(schedule.Today(now))
	existing, err := s.st.FindAttendance(ctx, dev.EmployeeID, todayS)
	if err != nil {
		return nil, err
	}
	shift, err := s.st.FindShift(ctx, dev.EmployeeID, todayS)
	if err != nil {
		return nil, err
	}
	bl, err := s.st.ListBranches(ctx, true)
	if err != nil {
		return nil, err
	}
	branches := make([]attendance.Branch, 0, len(bl))
	for _, x := range bl {
		branches = append(branches, attendance.Branch{ID: x.ID, Name: x.Name, Lat: x.Lat, Lng: x.Lng, RadiusM: x.RadiusM, Active: x.Active})
	}
	var shiftBranch *int
	if shift != nil {
		shiftBranch = shift.BranchID
	}
	res, err := attendance.Decide(attendance.CheckInInput{Lat: b.Lat, Lng: b.Lng, AlreadyCheckedIn: existing != nil,
		HasShift: shift != nil, ShiftBranchID: shiftBranch, Branches: branches})
	if err != nil {
		var oor *attendance.OutOfRangeError
		if errors.As(err, &oor) {
			return nil, &empError{msg: attendance.ErrOutOfRange, extra: map[string]any{
				"branch_name": oor.BranchName, "distance_m": oor.DistanceM, "radius_m": oor.RadiusM,
				"shift_branch": oor.ShiftBranch}}
		}
		return nil, fail(err)
	}
	bid, did := res.Branch.ID, dev.DeviceID
	_, created, err := s.st.InsertCheckin(ctx, store.Attendance{EmployeeID: dev.EmployeeID, WorkDate: todayS, CheckInAt: now,
		Status: res.Status, Source: "gps", BranchID: &bid, Lat: b.Lat, Lng: b.Lng, AccuracyM: b.Accuracy,
		DistanceM: &res.Distance, DeviceID: &did})
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, fail(attendance.ErrAlreadyCheckedIn)
	}
	s.sheetAppend(ctx, sheetCheckIn, dev.EmployeeID, todayS)
	return map[string]any{"ok": true, "status": res.Status, "branch_name": res.Branch.Name, "distance_m": res.DistanceM}, nil
}

// ---------------------------------------------------------------- forgot

func (s *Server) empForgot(ctx context.Context, r *http.Request, token string) (any, error) {
	var b struct {
		Date   string `json:"date"`
		Time   string `json:"time"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	d, err := parseDate(b.Date)
	if err != nil {
		return nil, err
	}
	t, err := parseTime(b.Time)
	if err != nil {
		return nil, err
	}
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	clock := mustClock(t)
	in := attendance.ForgotInput{Date: mustDate(d), Time: &clock}
	if a, err := s.st.FindAttendance(ctx, dev.EmployeeID, d); err != nil {
		return nil, err
	} else if a != nil && a.Status != attendance.StatusRejected {
		in.HasNonRejectedAtt = true
	}
	if in.HasPendingRequest, err = s.st.HasPendingRequest(ctx, dev.EmployeeID, d); err != nil {
		return nil, err
	}
	if err := attendance.ValidateForgot(now, in); err != nil {
		return nil, fail(err)
	}
	var reason *string
	if v, ok := attendance.NormalizeReason(b.Reason); ok {
		reason = &v
	}
	if _, err := s.st.CreateRequest(ctx, dev.EmployeeID, d, clock.HMS(), reason); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, fail(attendance.ErrRequestPending)
		}
		return nil, err
	}
	return okObj, nil
}

// ---------------------------------------------------------------- month

func (s *Server) empMonth(ctx context.Context, r *http.Request, token string) (any, error) {
	now := time.Now()
	month := schedule.MonthStart(now)
	if v := r.URL.Query().Get("month"); v != "" {
		m, err := parseMonth(v)
		if err != nil {
			return nil, err
		}
		month = mustDate(m)
	}
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	if err := payroll.ValidateMonthRange(month, now); err != nil {
		return nil, fail(err)
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	last := schedule.AddDays(schedule.NextMonthStart(month), -1)
	recs, err := s.st.ListDayRecords(ctx, schedule.FormatDate(month), schedule.FormatDate(last), &dev.EmployeeID)
	if err != nil {
		return nil, err
	}
	m := payroll.EmployeeMonth(payroll.MonthDetail(now, pSettings(st), dayInputs(recs)))
	type jDay struct {
		WorkDate   string  `json:"work_date"`
		StartTime  *string `json:"start_time"`
		EndTime    *string `json:"end_time"`
		CheckInAt  *tstamp `json:"check_in_at"`
		Status     string  `json:"status"`
		State      string  `json:"state"`
		BranchName *string `json:"branch_name"`
		BreakMin   int     `json:"break_min"`
		LateMin    int     `json:"late_min"`
		WorkedMin  float64 `json:"worked_min"`
		OTMin      float64 `json:"ot_min"`
	}
	days := []jDay{}
	for _, d := range m.Days {
		days = append(days, jDay{schedule.FormatDate(d.WorkDate), clockPtr(d.StartTime), clockPtr(d.EndTime), tsp(d.CheckInAt),
			d.Status, d.State, nz(d.Branch), d.BreakMin, d.LateMin, d.WorkedMin, d.OTMin})
	}
	sm := m.Summary
	return map[string]any{"ok": true, "month": schedule.FormatDate(month), "summary": map[string]any{
		"days_worked": sm.DaysWorked, "days_absent": sm.DaysAbsent, "days_pending": sm.DaysPending,
		"worked_min": sm.WorkedMin, "reg_min": sm.RegMin, "ot_min": sm.OTMin, "late_days": sm.LateDays, "late_min": sm.LateMin},
		"days": days}, nil
}

// ---------------------------------------------------------------- push

func (s *Server) empPush(ctx context.Context, r *http.Request, token string) (any, error) {
	var b struct {
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(b.Endpoint, "https://") || b.P256dh == "" || b.Auth == "" {
		return nil, fail(errors.New("ข้อมูลแจ้งเตือนไม่ครบ"))
	}
	if err := s.st.SaveSubscription(ctx, dev.DeviceID, dev.EmployeeID, store.Subscription{Endpoint: b.Endpoint, P256dh: b.P256dh, Auth: b.Auth}); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) empPushTest(ctx context.Context, _ *http.Request, token string) (any, error) {
	dev, err := s.device(ctx, token)
	if err != nil {
		return nil, err
	}
	has, err := s.st.HasSubscription(ctx, dev.DeviceID)
	if err != nil {
		return nil, err
	}
	if !has {
		return nil, &empError{msg: notify.ErrNoPush}
	}
	now := time.Now()
	recent, err := s.st.HasRecentTestNotification(ctx, dev.EmployeeID, now.Add(-notify.TestCooldown))
	if err != nil {
		return nil, err
	}
	if recent {
		return nil, &empError{msg: notify.ErrTestSoon}
	}
	if _, err := s.st.InsertNotification(ctx, store.Notification{EmployeeID: dev.EmployeeID, Kind: notify.KindTest,
		Title: notify.TestTitle, Body: notify.TestBody}); err != nil {
		return nil, err
	}
	return okObj, nil
}
