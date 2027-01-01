package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"yoguruto/api/internal/attendance"
	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/payroll"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

// owner is the authenticated shop owner of a request.
type owner struct {
	ID    int
	Email string
	Token string
}

type ownerHandler func(ctx context.Context, r *http.Request, o *owner) (any, error)

var unauthorized = map[string]any{"error": "unauthorized"}

func bad(msg string) error { return &apiError{Status: 400, Msg: msg} }

// authOwner resolves the Bearer session token and slides the 30-day expiry.
func (s *Server) authOwner(ctx context.Context, r *http.Request) (*owner, error) {
	token := bearer(r)
	if !auth.TokenPlausible(token) || len(token) > 200 {
		return nil, nil
	}
	now := time.Now()
	o, err := s.st.TouchSession(ctx, auth.HashToken(token), now, auth.NewSessionExpiry(now))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &owner{ID: o.ID, Email: o.Email, Token: token}, nil
}

// admin wraps an owner handler with session authentication and error mapping.
func (s *Server) admin(h ownerHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		o, err := s.authOwner(ctx, r)
		if err != nil {
			s.fail(w, r, err, false)
			return
		}
		if o == nil {
			writeJSON(w, http.StatusUnauthorized, unauthorized)
			return
		}
		v, err := h(ctx, r, o)
		if err != nil {
			s.fail(w, r, err, false)
			return
		}
		writeJSON(w, 200, v)
	}
}

// ---------------------------------------------------------------- session

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err, false)
		return
	}
	res, err := s.login(ctx, b.Email, b.Password)
	if err != nil {
		s.fail(w, r, err, false)
		return
	}
	switch res.code {
	case "":
		writeJSON(w, 200, map[string]any{"token": res.token, "email": res.email})
	case auth.CodeRateLimited:
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที"})
	default:
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "อีเมลหรือรหัสผ่านไม่ถูกต้อง"})
	}
}

type loginResult struct{ code, token, email string }

func (s *Server) login(ctx context.Context, rawEmail, password string) (loginResult, error) {
	now := time.Now()
	email := auth.NormalizeEmail(rawEmail)
	key := auth.AttemptKey(rawEmail)
	n, err := s.st.CountFailures(ctx, auth.KindOwner, key, auth.WindowStart(now))
	if err != nil {
		return loginResult{}, err
	}
	if auth.Limited(n) {
		return loginResult{code: auth.CodeRateLimited}, nil
	}
	o, err := s.st.FindOwnerByEmail(ctx, email)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return loginResult{}, err
	}
	ok := false
	if found {
		ok = auth.VerifyPassword(password, o.PasswordHash)
		if !ok && auth.IsLegacyHash(o.PasswordHash) {
			auth.DummyVerify(password) // legacy bcrypt cannot be verified: invalid credentials
		}
	} else {
		auth.DummyVerify(password)
	}
	if err := s.st.RecordAttempt(ctx, auth.KindOwner, key, ok, now); err != nil {
		return loginResult{}, err
	}
	if !ok {
		return loginResult{code: auth.CodeInvalid}, nil
	}
	if auth.NeedsRehash(o.PasswordHash) {
		if h, err := auth.HashPassword(password); err == nil {
			_ = s.st.SetOwnerPasswordHash(ctx, o.ID, h, nil)
		}
	}
	token, err := auth.NewToken()
	if err != nil {
		return loginResult{}, err
	}
	if err := s.st.CreateSession(ctx, auth.HashToken(token), o.ID, auth.NewSessionExpiry(now)); err != nil {
		return loginResult{}, err
	}
	return loginResult{token: token, email: o.Email}, nil
}

func (s *Server) adminLogout(ctx context.Context, _ *http.Request, o *owner) (any, error) {
	if err := s.st.DeleteSession(ctx, auth.HashToken(o.Token)); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminMe(_ context.Context, _ *http.Request, o *owner) (any, error) {
	return map[string]any{"email": o.Email}, nil
}

func (s *Server) adminPassword(ctx context.Context, r *http.Request, o *owner) (any, error) {
	var b struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	cur, err := s.st.GetOwner(ctx, o.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, bad(auth.ErrOwnerNotFound.Error())
	}
	if err != nil {
		return nil, err
	}
	hash, err := auth.ChangePassword(cur.PasswordHash, b.Current, b.New)
	if err != nil {
		if errors.Is(err, auth.ErrWrongCurrent) || errors.Is(err, auth.ErrNewPasswordShort) {
			return nil, bad(err.Error())
		}
		return nil, err
	}
	keep := auth.HashToken(o.Token)
	if err := s.st.SetOwnerPasswordHash(ctx, o.ID, hash, &keep); err != nil {
		return nil, err
	}
	return okObj, nil
}

// ---------------------------------------------------------------- reads

func (s *Server) adminStatus(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	as, err := s.st.GetAppState(ctx)
	if err != nil {
		return nil, err
	}
	na, nr, err := s.st.CountPending(ctx)
	if err != nil {
		return nil, err
	}
	nm, err := s.st.CountUnreadMessages(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return map[string]any{
		"has_vapid": as.VAPIDPublic != nil, "api_url": as.APIURL, "last_cron_at": tsp(as.LastTickAt),
		"last_push_at": tsp(as.LastPushAt), "last_push_result": as.LastPushResult, "now": ts(now),
		"today": schedule.FormatDate(schedule.Today(now)), "pending_attendance": na, "pending_requests": nr,
		"unread_messages": nm,
	}, nil
}

func (s *Server) adminDay(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	d, err := queryDate(r, "date", today())
	if err != nil {
		return nil, err
	}
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	recs, err := s.st.ListDay(ctx, d)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	date := mustDate(d)
	type jRow struct {
		EmployeeID    int      `json:"employee_id"`
		Name          string   `json:"name"`
		Nickname      *string  `json:"nickname"`
		EmpType       string   `json:"emp_type"`
		ShiftID       *int     `json:"shift_id"`
		StartTime     *string  `json:"start_time"`
		EndTime       *string  `json:"end_time"`
		ShiftBranch   *string  `json:"shift_branch"`
		AttendanceID  *int     `json:"attendance_id"`
		CheckInAt     *tstamp  `json:"check_in_at"`
		Status        *string  `json:"status"`
		Source        *string  `json:"source"`
		CheckinBranch *string  `json:"checkin_branch"`
		LateMin       *int     `json:"late_min"`
		ExpectedEnd   *tstamp  `json:"expected_end"`
		DistanceM     *float64 `json:"distance_m"`
		AccuracyM     *float64 `json:"accuracy_m"`
		State         string   `json:"state"`
	}
	out := []jRow{}
	for _, rec := range recs {
		e := rec.Employee
		row := jRow{EmployeeID: e.ID, Name: e.Name, Nickname: e.Nickname, EmpType: e.EmpType}
		sh := pShift(rec.Shift)
		if rec.Shift != nil {
			id, st, en := rec.Shift.ID, rec.Shift.StartTime, rec.Shift.EndTime
			row.ShiftID, row.StartTime, row.EndTime, row.ShiftBranch = &id, &st, &en, rec.Shift.BranchName
		}
		attStatus, late := "", 0
		if rec.Att != nil {
			a := rec.Att
			c := payroll.CalcDay(date, pEmployee(e), sh, a.CheckInAt, pSettings(st))
			id, stt, src, lm := a.ID, a.Status, a.Source, c.LateMin
			row.AttendanceID, row.CheckInAt, row.Status, row.Source = &id, ts(a.CheckInAt), &stt, &src
			row.CheckinBranch, row.LateMin, row.ExpectedEnd = a.BranchName, &lm, ts(c.EndTS)
			row.DistanceM, row.AccuracyM = a.DistanceM, a.AccuracyM
			attStatus, late = a.Status, c.LateMin
		}
		row.State = payroll.DayState(now, date, sh, attStatus, late)
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) adminShifts(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	from, err := queryDate(r, "from", "")
	if err != nil {
		return nil, err
	}
	to, err := queryDate(r, "to", "")
	if err != nil {
		return nil, err
	}
	l, err := s.st.ListShifts(ctx, from, to, nil)
	if err != nil {
		return nil, err
	}
	type jShift struct {
		ID         int     `json:"id"`
		EmployeeID int     `json:"employee_id"`
		WorkDate   string  `json:"work_date"`
		StartTime  string  `json:"start_time"`
		EndTime    string  `json:"end_time"`
		BranchID   *int    `json:"branch_id"`
		Note       *string `json:"note"`
		Attendance *string `json:"attendance"`
		CheckInAt  *tstamp `json:"check_in_at"`
		Holiday    bool    `json:"holiday"`
	}
	out := []jShift{}
	for _, x := range l {
		var in *tstamp
		if x.CheckInAt != nil {
			in = ts(*x.CheckInAt)
		}
		out = append(out, jShift{x.ID, x.EmployeeID, x.WorkDate, hmS(x.StartTime), hmS(x.EndTime), x.BranchID, x.Note, x.AttendanceStatus, in, x.Holiday})
	}
	return out, nil
}

func (s *Server) adminPending(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	pa, err := s.st.ListPendingAttendance(ctx)
	if err != nil {
		return nil, err
	}
	pr, err := s.st.ListPendingRequests(ctx)
	if err != nil {
		return nil, err
	}
	type jAtt struct {
		ID         int     `json:"id"`
		EmployeeID int     `json:"employee_id"`
		Name       string  `json:"name"`
		Nickname   *string `json:"nickname"`
		WorkDate   string  `json:"work_date"`
		CheckInAt  *tstamp `json:"check_in_at"`
		BranchID   *int    `json:"branch_id"`
		BranchName *string `json:"branch_name"`
		DistanceM  *int    `json:"distance_m"`
		ShiftStart *string `json:"shift_start"`
		ShiftEnd   *string `json:"shift_end"`
	}
	type jReq struct {
		ID            int     `json:"id"`
		EmployeeID    int     `json:"employee_id"`
		Name          string  `json:"name"`
		Nickname      *string `json:"nickname"`
		WorkDate      string  `json:"work_date"`
		RequestedTime string  `json:"requested_time"`
		Reason        *string `json:"reason"`
		CreatedAt     *tstamp `json:"created_at"`
		ShiftStart    *string `json:"shift_start"`
		ShiftEnd      *string `json:"shift_end"`
		BranchID      *int    `json:"branch_id"`
	}
	atts, reqs := []jAtt{}, []jReq{}
	for _, a := range pa {
		var dist *int
		if a.DistanceM != nil {
			v := int(math.Round(*a.DistanceM))
			dist = &v
		}
		atts = append(atts, jAtt{a.ID, a.EmployeeID, a.Name, a.Nickname, a.WorkDate, ts(a.CheckInAt), a.BranchID, a.BranchName,
			dist, hm(a.ShiftStart), hm(a.ShiftEnd)})
	}
	for _, q := range pr {
		b := q.ShiftBranchID
		if b == nil {
			b = q.HomeBranchID
		}
		reqs = append(reqs, jReq{q.ID, q.EmployeeID, q.Name, q.Nickname, q.WorkDate, hmS(q.RequestedTime), q.Reason, ts(q.CreatedAt),
			hm(q.ShiftStart), hm(q.ShiftEnd), b})
	}
	return map[string]any{"attendance": atts, "requests": reqs}, nil
}

func monthQuery(r *http.Request) (string, error) {
	v := r.URL.Query().Get("month")
	if v == "" {
		v = today()
	}
	return parseMonth(v)
}

// monthRows loads the month's per-day rows and the employees.
func (s *Server) monthRows(ctx context.Context, month string) ([]payroll.DayRow, []payroll.Employee, error) {
	st, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	m := mustDate(month)
	last := schedule.AddDays(schedule.NextMonthStart(m), -1)
	recs, err := s.st.ListDayRecords(ctx, month, schedule.FormatDate(last), nil)
	if err != nil {
		return nil, nil, err
	}
	rows := payroll.MonthDetail(time.Now(), pSettings(st), dayInputs(recs))
	emps, err := s.st.ListEmployeesAdmin(ctx)
	if err != nil {
		return nil, nil, err
	}
	pe := make([]payroll.Employee, 0, len(emps))
	for _, e := range emps {
		pe = append(pe, payroll.Employee{ID: e.ID, Name: e.Name, Nickname: deref(e.Nickname), Type: e.EmpType, Active: e.Active,
			HourlyRate: e.HourlyRate, MonthlySalary: e.MonthlySalary, LateRatePerMin: e.LateRatePerMin})
	}
	return rows, pe, nil
}

func (s *Server) adminMonthSummary(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	m, err := monthQuery(r)
	if err != nil {
		return nil, err
	}
	rows, emps, err := s.monthRows(ctx, m)
	if err != nil {
		return nil, err
	}
	type jSum struct {
		EmployeeID     int     `json:"employee_id"`
		Name           string  `json:"name"`
		Nickname       *string `json:"nickname"`
		EmpType        string  `json:"emp_type"`
		HourlyRate     float64 `json:"hourly_rate"`
		MonthlySalary  float64 `json:"monthly_salary"`
		LateRatePerMin float64 `json:"late_rate_per_min"`
		DaysWorked     int     `json:"days_worked"`
		DaysAbsent     int     `json:"days_absent"`
		DaysPending    int     `json:"days_pending"`
		WorkedMin      float64 `json:"worked_min"`
		RegMin         float64 `json:"reg_min"`
		OTMin          float64 `json:"ot_min"`
		LateDays       int     `json:"late_days"`
		LateMin        int     `json:"late_min"`
		PayRegular     float64 `json:"pay_regular"`
		PayOT          float64 `json:"pay_ot"`
		LateDeduct     float64 `json:"late_deduct"`
		PayHoliday     float64 `json:"pay_holiday"`
		HolidayDays    int     `json:"holiday_days"`
		NetPay         float64 `json:"net_pay"`
		LeaveDays      int     `json:"leave_days"` // days off recorded by the owner (counted only)
	}
	last := schedule.AddDays(schedule.NextMonthStart(mustDate(m)), -1)
	leaves, err := s.st.ListLeaves(ctx, m, schedule.FormatDate(last), nil)
	if err != nil {
		return nil, err
	}
	leaveDays := map[int]int{}
	for _, l := range leaves {
		leaveDays[l.EmployeeID]++
	}
	out := []jSum{}
	for _, x := range payroll.MonthSummary(emps, rows) {
		e := x.Employee
		out = append(out, jSum{e.ID, e.Name, nz(e.Nickname), e.Type, e.HourlyRate, e.MonthlySalary, e.LateRatePerMin,
			x.DaysWorked, x.DaysAbsent, x.DaysPending, x.WorkedMin, x.RegMin, x.OTMin, x.LateDays, x.LateMin,
			x.PayRegular.Float(), x.PayOT.Float(), x.LateDeduct.Float(), x.PayHoliday.Float(), x.HolidayDays, x.NetPay.Float(), leaveDays[e.ID]})
	}
	return out, nil
}

func (s *Server) adminMonthDetail(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	m, err := monthQuery(r)
	if err != nil {
		return nil, err
	}
	rows, _, err := s.monthRows(ctx, m)
	if err != nil {
		return nil, err
	}
	type jRow struct {
		WorkDate   string  `json:"work_date"`
		EmployeeID int     `json:"employee_id"`
		Name       string  `json:"name"`
		Nickname   *string `json:"nickname"`
		EmpType    string  `json:"emp_type"`
		StartTime  *string `json:"start_time"`
		EndTime    *string `json:"end_time"`
		CheckInAt  *tstamp `json:"check_in_at"`
		Status     string  `json:"status"`
		Source     *string `json:"source"`
		BranchName *string `json:"branch_name"`
		SchedMin   float64 `json:"sched_min"`
		BreakMin   int     `json:"break_min"`
		LateMin    int     `json:"late_min"`
		WorkedMin  float64 `json:"worked_min"`
		RegMin     float64 `json:"reg_min"`
		OTMin      float64 `json:"ot_min"`
		PayRegular float64 `json:"pay_regular"`
		PayOT      float64 `json:"pay_ot"`
		LateDeduct float64 `json:"late_deduct"`
		PayHoliday float64 `json:"pay_holiday"`
		Holiday    bool    `json:"holiday"`
		State      string  `json:"state"`
	}
	out := []jRow{}
	for _, x := range rows {
		out = append(out, jRow{schedule.FormatDate(x.WorkDate), x.EmployeeID, x.Name, nz(x.Nickname), x.EmpType,
			clockPtr(x.StartTime), clockPtr(x.EndTime), tsp(x.CheckInAt), x.Status, nz(x.Source), nz(x.BranchName),
			x.SchedMin, x.BreakMin, x.LateMin, x.WorkedMin, x.RegMin, x.OTMin,
			x.PayRegular.Float(), x.PayOT.Float(), x.LateDeduct.Float(), x.PayHoliday.Float(), x.Holiday, x.State})
	}
	return out, nil
}

func (s *Server) adminListEmployees(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	l, err := s.st.ListEmployeesAdmin(ctx)
	if err != nil {
		return nil, err
	}
	type jDev struct {
		CreatedAt  *tstamp `json:"created_at"`
		LastSeenAt *tstamp `json:"last_seen_at"`
		UserAgent  *string `json:"user_agent"`
	}
	type jEmp struct {
		ID             int     `json:"id"`
		Name           string  `json:"name"`
		Nickname       *string `json:"nickname"`
		EmpType        string  `json:"emp_type"`
		HourlyRate     float64 `json:"hourly_rate"`
		MonthlySalary  float64 `json:"monthly_salary"`
		LateRatePerMin float64 `json:"late_rate_per_min"`
		HomeBranchID   *int    `json:"home_branch_id"`
		Active         bool    `json:"active"`
		PinPending     bool    `json:"pin_pending"`
		PinIssuedAt    *tstamp `json:"pin_issued_at"`
		Device         *jDev   `json:"device"`
		Push           bool    `json:"push"`
	}
	out := []jEmp{}
	for _, e := range l {
		j := jEmp{e.ID, e.Name, e.Nickname, e.EmpType, e.HourlyRate, e.MonthlySalary, e.LateRatePerMin, e.HomeBranchID,
			e.Active, e.PinHash != nil, tsp(e.PinIssuedAt), nil, e.Push}
		if e.Device != nil {
			j.Device = &jDev{ts(e.Device.CreatedAt), tsp(e.Device.LastSeenAt), e.Device.UserAgent}
		}
		out = append(out, j)
	}
	return out, nil
}

func (s *Server) adminListBranches(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	l, err := s.st.ListBranches(ctx, false)
	if err != nil {
		return nil, err
	}
	type jB struct {
		ID      int     `json:"id"`
		Name    string  `json:"name"`
		Lat     float64 `json:"lat"`
		Lng     float64 `json:"lng"`
		RadiusM int     `json:"radius_m"`
		Active  bool    `json:"active"`
		Sort    int     `json:"sort"`
	}
	out := []jB{}
	for _, b := range l {
		out = append(out, jB{b.ID, b.Name, b.Lat, b.Lng, b.RadiusM, b.Active, b.Sort})
	}
	return out, nil
}

type jSettings struct {
	ShopName             string  `json:"shop_name"`
	GraceMinutes         int     `json:"grace_minutes"`
	NotifyBeforeMinutes  int     `json:"notify_before_minutes"`
	StandardMinutes      int     `json:"standard_minutes"`
	OTMultiplier         float64 `json:"ot_multiplier"`
	FTDaysPerMonth       float64 `json:"ft_days_per_month"`
	FTHoursPerDay        float64 `json:"ft_hours_per_day"`
	BreakMinutes         int     `json:"break_minutes"`
	BreakMinShiftMinutes int     `json:"break_min_shift_minutes"`
}

func (s *Server) adminGetSettings(ctx context.Context, _ *http.Request, _ *owner) (any, error) {
	v, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	return jSettings(v), nil
}

func (s *Server) adminSaveSettings(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b struct {
		ShopName             flexStr `json:"shop_name"`
		GraceMinutes         flexNum `json:"grace_minutes"`
		NotifyBeforeMinutes  flexNum `json:"notify_before_minutes"`
		StandardMinutes      flexNum `json:"standard_minutes"`
		OTMultiplier         flexNum `json:"ot_multiplier"`
		FTDaysPerMonth       flexNum `json:"ft_days_per_month"`
		FTHoursPerDay        flexNum `json:"ft_hours_per_day"`
		BreakMinutes         flexNum `json:"break_minutes"`
		BreakMinShiftMinutes flexNum `json:"break_min_shift_minutes"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	cur, err := s.st.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	if v := strings.TrimSpace(b.ShopName.V); b.ShopName.Set && v != "" {
		cur.ShopName = v
	}
	for _, f := range []struct {
		src flexNum
		dst *int
	}{{b.GraceMinutes, &cur.GraceMinutes}, {b.NotifyBeforeMinutes, &cur.NotifyBeforeMinutes}, {b.StandardMinutes, &cur.StandardMinutes},
		{b.BreakMinutes, &cur.BreakMinutes}, {b.BreakMinShiftMinutes, &cur.BreakMinShiftMinutes}} {
		if !f.src.Set {
			continue
		}
		n, ok := f.src.Int()
		if !ok {
			return nil, errBadBody
		}
		*f.dst = n
	}
	if b.OTMultiplier.Set {
		cur.OTMultiplier = b.OTMultiplier.V
	}
	if b.FTDaysPerMonth.Set {
		cur.FTDaysPerMonth = b.FTDaysPerMonth.V
	}
	if b.FTHoursPerDay.Set {
		cur.FTHoursPerDay = b.FTHoursPerDay.V
	}
	if err := s.st.SaveSettings(ctx, cur); err != nil {
		return nil, err
	}
	return okObj, nil
}

// ---------------------------------------------------------------- shifts

type shiftBody struct {
	EmployeeID int    `json:"employee_id"`
	Date       string `json:"date"`
	Start      string `json:"start"`
	End        string `json:"end"`
	BranchID   *int   `json:"branch_id"`
	// ResetCheckin removes the day's check-in so the employee can check in again for the new shift.
	ResetCheckin bool `json:"reset_checkin"`
	// Holiday marks the shift as a public holiday (paid at the holiday rate).
	Holiday bool `json:"holiday"`
}

func (s *Server) adminSaveShift(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b shiftBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	d, err := parseDate(b.Date)
	if err != nil {
		return nil, err
	}
	st, err := parseTime(b.Start)
	if err != nil {
		return nil, err
	}
	en, err := parseTime(b.End)
	if err != nil {
		return nil, err
	}
	cs, ce := mustClock(st), mustClock(en)
	if err := schedule.ValidateShift(cs, ce); err != nil {
		return nil, bad(err.Error())
	}
	sh := store.Shift{EmployeeID: b.EmployeeID, WorkDate: d, StartTime: cs.HMS(), EndTime: ce.HMS(), BranchID: b.BranchID, Holiday: b.Holiday}
	if !b.ResetCheckin {
		if err := s.st.SaveShift(ctx, sh); err != nil {
			return nil, err
		}
		return okObj, nil
	}
	removed, err := s.st.SaveShiftResetCheckin(ctx, sh)
	if err != nil {
		return nil, err
	}
	if removed {
		s.pushShiftChanged(ctx, b.EmployeeID, d, cs.HM(), ce.HM())
	}
	return map[string]any{"ok": true, "checkin_removed": removed}, nil
}

func (s *Server) adminDeleteShift(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := queryInt(r, "employee_id")
	if err != nil {
		return nil, err
	}
	d, err := queryDate(r, "date", "")
	if err != nil {
		return nil, err
	}
	if err := s.st.DeleteShift(ctx, id, d); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminCopyWeek(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b struct {
		Src string `json:"src_monday"`
		Dst string `json:"dst_monday"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	src, err := parseDate(b.Src)
	if err != nil {
		return nil, err
	}
	dst, err := parseDate(b.Dst)
	if err != nil {
		return nil, err
	}
	sm, dm := mustDate(src), mustDate(dst)
	srcShifts, err := s.st.ListShifts(ctx, src, schedule.FormatDate(schedule.AddDays(sm, 6)), nil)
	if err != nil {
		return nil, err
	}
	// the destination week is whatever the source offset maps to: load the whole target range
	shift := schedule.DaysBetween(sm, dm)
	dstShifts, err := s.st.ListShifts(ctx, schedule.FormatDate(schedule.AddDays(sm, shift)), schedule.FormatDate(schedule.AddDays(sm, shift+6)), nil)
	if err != nil {
		return nil, err
	}
	refs := make([]schedule.ShiftRef, 0, len(srcShifts))
	active := map[int]bool{}
	for _, x := range srcShifts {
		active[x.EmployeeID] = x.EmployeeActive
		refs = append(refs, schedule.ShiftRef{EmployeeID: x.EmployeeID, WorkDate: mustDate(x.WorkDate),
			Start: mustClock(x.StartTime), End: mustClock(x.EndTime), BranchID: x.BranchID})
	}
	existing := map[schedule.ExistingKey]bool{}
	for _, x := range dstShifts {
		existing[schedule.ExistingKey{EmployeeID: x.EmployeeID, Date: x.WorkDate}] = true
	}
	plan := schedule.CopyWeek(sm, dm, refs, active, existing)
	ins := make([]store.Shift, 0, len(plan))
	for _, p := range plan {
		ins = append(ins, store.Shift{EmployeeID: p.EmployeeID, WorkDate: schedule.FormatDate(p.WorkDate),
			StartTime: p.Start.HMS(), EndTime: p.End.HMS(), BranchID: p.BranchID})
	}
	n, err := s.st.InsertShiftsIfAbsent(ctx, ins)
	if err != nil {
		return nil, err
	}
	return map[string]any{"count": n}, nil
}

// ---------------------------------------------------------------- attendance / requests

func (s *Server) adminApprove(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	var b struct {
		Start    string `json:"start"`
		End      string `json:"end"`
		BranchID *int   `json:"branch_id"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	st, err := parseTime(b.Start)
	if err != nil {
		return nil, err
	}
	en, err := parseTime(b.End)
	if err != nil {
		return nil, err
	}
	cs, ce := mustClock(st), mustClock(en)
	if err := attendance.ValidateApproveAttendance(&cs, &ce); err != nil {
		return nil, bad(err.Error())
	}
	if err := s.st.ApproveAttendance(ctx, id, cs.HMS(), ce.HMS(), b.BranchID, time.Now()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, bad("ไม่พบรายการ")
		}
		return nil, err
	}
	if a, err := s.st.GetAttendance(ctx, id); err == nil {
		s.sheetAppend(ctx, sheetApprove, a.EmployeeID, a.WorkDate)
		s.pushAttendanceDecision(ctx, a, true)
	}
	return okObj, nil
}

func (s *Server) adminReject(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	before, err := s.st.GetAttendance(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return okObj, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.st.SetAttendanceStatus(ctx, id, attendance.StatusRejected, time.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if before.Status != attendance.StatusRejected {
		s.pushAttendanceDecision(ctx, before, false)
	}
	return okObj, nil
}

func (s *Server) adminDeleteAttendance(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.st.DeleteAttendance(ctx, id); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminSetCheckin(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b struct {
		EmployeeID int    `json:"employee_id"`
		Date       string `json:"date"`
		Time       string `json:"time"`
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
	sh, err := s.st.FindShift(ctx, b.EmployeeID, d)
	if err != nil {
		return nil, err
	}
	status := attendance.SetCheckinStatus("", sh != nil)
	if err := s.st.AdminSetCheckin(ctx, b.EmployeeID, d, schedule.At(mustDate(d), mustClock(t)), status, time.Now()); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminDecide(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	var b struct {
		Approve  bool   `json:"approve"`
		Time     string `json:"time"`
		Start    string `json:"start"`
		End      string `json:"end"`
		BranchID *int   `json:"branch_id"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	in := store.DecideInput{RequestID: id, Approve: b.Approve, BranchID: b.BranchID, Now: time.Now()}
	var cs, ce *schedule.Clock
	for _, f := range []struct {
		raw string
		set func(string)
		clk **schedule.Clock
	}{
		{b.Time, func(v string) { in.Time = &v }, nil},
		{b.Start, func(v string) { in.Start = &v }, &cs},
		{b.End, func(v string) { in.End = &v }, &ce},
	} {
		if f.raw == "" {
			continue
		}
		t, err := parseTime(f.raw)
		if err != nil {
			return nil, err
		}
		c := mustClock(t)
		f.set(c.HMS())
		if f.clk != nil {
			*f.clk = &c
		}
	}
	if b.Approve && (cs != nil || ce != nil) {
		if _, err := attendance.ValidateRequestApproval(true, cs, ce); err != nil {
			return nil, bad(err.Error())
		}
	}
	switch err := s.st.DecideRequest(ctx, in); {
	case err == nil:
		if req, err := s.st.GetRequest(ctx, id); err == nil {
			if b.Approve {
				s.sheetAppend(ctx, sheetApproveRequest, req.EmployeeID, req.WorkDate)
			}
			s.pushRequestDecision(ctx, req, b.Approve)
		}
		return okObj, nil
	case errors.Is(err, store.ErrNotFound):
		return nil, bad("ไม่พบคำขอ")
	case errors.Is(err, store.ErrAlreadyDecided):
		return nil, bad("คำขอนี้ถูกตัดสินไปแล้ว")
	case errors.Is(err, store.ErrNoShift):
		return nil, bad(attendance.ErrRequestNoShift.Error())
	default:
		return nil, err
	}
}

// ---------------------------------------------------------------- employees / branches

type employeeBody struct {
	ID             flexNum  `json:"id"`
	Name           flexStr  `json:"name"`
	Nickname       flexStr  `json:"nickname"`
	EmpType        flexStr  `json:"emp_type"`
	HourlyRate     flexNum  `json:"hourly_rate"`
	MonthlySalary  flexNum  `json:"monthly_salary"`
	LateRatePerMin flexNum  `json:"late_rate_per_min"`
	HomeBranchID   flexNum  `json:"home_branch_id"`
	Active         flexBool `json:"active"`
}

func (s *Server) adminSaveEmployee(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b employeeBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(b.Name.V)
	if name == "" {
		return nil, bad("กรุณาใส่ชื่อ")
	}
	if b.EmpType.Set && b.EmpType.V != payroll.PartTime && b.EmpType.V != payroll.FullTime {
		return nil, bad("ประเภทพนักงานไม่ถูกต้อง")
	}
	var nick *string
	if v := strings.TrimSpace(b.Nickname.V); v != "" {
		nick = &v
	}
	var home *int
	if b.HomeBranchID.Set {
		n, ok := b.HomeBranchID.Int()
		if !ok {
			return nil, errBadBody
		}
		home = &n
	}
	e := store.Employee{Name: name, Nickname: nick, EmpType: payroll.PartTime, Active: true, HomeBranchID: home}
	if b.ID.Set {
		id, ok := b.ID.Int()
		if !ok {
			return nil, errBadBody
		}
		cur, err := s.st.GetEmployee(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, bad("ไม่พบพนักงาน")
		}
		if err != nil {
			return nil, err
		}
		e.ID, e.EmpType, e.HourlyRate, e.MonthlySalary, e.LateRatePerMin, e.Active =
			id, cur.EmpType, cur.HourlyRate, cur.MonthlySalary, cur.LateRatePerMin, cur.Active
	}
	if b.EmpType.Set {
		e.EmpType = b.EmpType.V
	}
	if b.HourlyRate.Set {
		e.HourlyRate = b.HourlyRate.V
	}
	if b.MonthlySalary.Set {
		e.MonthlySalary = b.MonthlySalary.V
	}
	if b.LateRatePerMin.Set {
		e.LateRatePerMin = b.LateRatePerMin.V
	}
	if b.Active.Set {
		e.Active = b.Active.V
	}
	id, err := s.st.SaveEmployee(ctx, e)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id}, nil
}

func (s *Server) adminIssuePin(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	for try := 0; try < auth.PINMaxTries; try++ {
		pin, err := auth.GeneratePIN()
		if err != nil {
			return nil, err
		}
		switch err := s.st.SetPin(ctx, id, auth.HashPIN(pin)); {
		case err == nil:
			return map[string]any{"pin": pin}, nil
		case errors.Is(err, store.ErrNotFound):
			return nil, bad("ไม่พบพนักงาน")
		case errors.Is(err, store.ErrConflict): // PIN already held by someone else: draw again
		default:
			return nil, err
		}
	}
	return nil, bad(auth.ErrPINGenerate.Error())
}

func (s *Server) adminRevoke(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.st.RevokeDevice(ctx, id); err != nil {
		return nil, err
	}
	return okObj, nil
}

func (s *Server) adminSaveBranch(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b struct {
		ID      flexNum  `json:"id"`
		Name    flexStr  `json:"name"`
		Lat     flexNum  `json:"lat"`
		Lng     flexNum  `json:"lng"`
		RadiusM flexNum  `json:"radius_m"`
		Active  flexBool `json:"active"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(b.Name.V)
	if name == "" {
		return nil, bad("กรุณาใส่ชื่อสาขา")
	}
	if !b.Lat.Set || !b.Lng.Set {
		return nil, bad("กรุณาใส่พิกัด")
	}
	br := store.Branch{Name: name, Lat: b.Lat.V, Lng: b.Lng.V, RadiusM: 150, Active: true}
	if b.ID.Set {
		id, ok := b.ID.Int()
		if !ok {
			return nil, errBadBody
		}
		old, err := s.st.ListBranches(ctx, false)
		if err != nil {
			return nil, err
		}
		found := false
		for _, o := range old {
			if o.ID == id {
				br.ID, br.RadiusM, br.Active, found = id, o.RadiusM, o.Active, true
			}
		}
		if !found {
			return nil, bad("ไม่พบสาขา")
		}
	}
	if b.RadiusM.Set {
		n, ok := b.RadiusM.Int()
		if !ok {
			return nil, errBadBody
		}
		br.RadiusM = n
	}
	if b.Active.Set {
		br.Active = b.Active.V
	}
	id, err := s.st.SaveBranch(ctx, br)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id}, nil
}
