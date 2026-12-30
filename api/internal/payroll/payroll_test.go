package payroll

import (
	"math"
	"testing"
	"time"

	"yoguruto/api/internal/schedule"
)

var (
	st     = DefaultSettings()
	pt50   = Employee{ID: 1, Name: "เอ", Type: PartTime, Active: true, HourlyRate: 50}
	ft15k  = Employee{ID: 2, Name: "บี", Type: FullTime, Active: true, MonthlySalary: 15000, LateRatePerMin: 2}
	pt60   = Employee{ID: 3, Name: "ซี", Type: PartTime, Active: true, HourlyRate: 60}
	nov    = func(d int) time.Time { return schedule.Date(2026, 11, d) }
	clk    = schedule.MustClock
	farNow = time.Date(2026, 12, 1, 0, 0, 0, 0, schedule.BKK)
)

func shift(s, e string) *Shift { return &Shift{Start: clk(s), End: clk(e)} }
func at(day int, hm string) time.Time {
	return schedule.At(nov(day), clk(hm))
}
func near(a, b float64) bool { return math.Abs(a-b) < 0.005 }

func TestCalcDayRulesExamples(t *testing.T) {
	cases := []struct {
		name              string
		emp               Employee
		s, e, cin         string
		late, brk         int
		reg, ot, worked   float64
		payReg, payOT, ld float64
	}{
		// RULES.md examples (part-time 50 baht/h)
		{"10-19 on time = 8h = 400", pt50, "10:00", "19:00", "10:00", 0, 60, 480, 0, 480, 400, 0, 0},
		{"10-21 on time = 8h + 2h OT = 550", pt50, "10:00", "21:00", "10:00", 0, 60, 480, 120, 600, 400, 150, 0},
		{"10-21 arrive 10:30 = 7.5h + 2h OT = 525", pt50, "10:00", "21:00", "10:30", 30, 60, 450, 120, 570, 375, 150, 0},
		{"10-15 5h no break = 250", pt50, "10:00", "15:00", "10:00", 0, 0, 300, 0, 300, 250, 0, 0},
		// test_db cases
		{"early counts from shift start", pt50, "10:00", "19:00", "09:40", 0, 60, 480, 0, 480, 400, 0, 0},
		{"late 30 on 10-19 = 7.5h", pt50, "10:00", "19:00", "10:30", 30, 60, 450, 0, 450, 375, 0, 0},
		{"short 5h shift 60 baht/h = 300", pt60, "10:00", "15:00", "10:00", 0, 0, 300, 0, 300, 300, 0, 0},
		{"FT OT 4h: 15000/30/8*1.5*4 = 375", ft15k, "10:00", "23:00", "10:00", 0, 60, 480, 240, 720, 0, 375, 0},
		{"FT late 45 min = 90", ft15k, "10:00", "19:00", "10:45", 45, 60, 435, 0, 435, 0, 0, 90},
		// 6h shift is the break threshold (>= 360)
		{"exactly 6h shift deducts break", pt50, "10:00", "16:00", "10:00", 0, 60, 300, 0, 300, 250, 0, 0},
		{"5h59 no break", pt50, "10:00", "15:59", "10:00", 0, 0, 359, 0, 359, 299.17, 0, 0},
		// lateness longer than regular part never goes below 0
		{"very late", pt50, "10:00", "19:00", "18:30", 510, 60, 0, 0, 0, 0, 0, 0},
		{"checked in after shift end", pt50, "10:00", "19:00", "20:00", 600, 60, 0, 0, 0, 0, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl := CalcDay(nov(4), c.emp, shift(c.s, c.e), at(4, c.cin), st)
			if cl.LateMin != c.late || cl.BreakMin != c.brk || !near(cl.RegMin, c.reg) || !near(cl.OTMin, c.ot) || !near(cl.WorkedMin, c.worked) {
				t.Errorf("late=%d brk=%d reg=%v ot=%v worked=%v", cl.LateMin, cl.BreakMin, cl.RegMin, cl.OTMin, cl.WorkedMin)
			}
			if !near(cl.PayRegular().Float(), c.payReg) || !near(cl.PayOT().Float(), c.payOT) || !near(cl.LateDeduct().Float(), c.ld) {
				t.Errorf("pay reg=%v ot=%v ld=%v", cl.PayRegular(), cl.PayOT(), cl.LateDeduct())
			}
		})
	}
}

func TestOTReducedByLatenessLast(t *testing.T) {
	// 10:00-21:00, late 30: lateness reduces regular first, OT stays 2h
	cl := CalcDay(nov(4), pt50, shift("10:00", "21:00"), at(4, "10:30"), st)
	if cl.OTMin != 120 || cl.RegMin != 450 {
		t.Errorf("%+v", cl)
	}
	// late 180 min (arrive 13:00): effective start passes std end 19:00? no -> OT = 21-max(13,19)=120, reg = 480-120-60 = 300
	cl = CalcDay(nov(4), pt50, shift("10:00", "21:00"), at(4, "13:00"), st)
	if cl.OTMin != 120 || cl.RegMin != 300 {
		t.Errorf("%+v", cl)
	}
	// late 600 min (arrive 20:00): OT shrinks: end - max(20:00, 19:00) = 60
	cl = CalcDay(nov(4), pt50, shift("10:00", "21:00"), at(4, "20:00"), st)
	if cl.OTMin != 60 || cl.RegMin != 0 {
		t.Errorf("%+v", cl)
	}
}

func TestGrace(t *testing.T) {
	g := st
	g.GraceMinutes = 5
	e := shift("10:00", "19:00")
	cl := CalcDay(nov(3), pt50, e, at(3, "10:04"), g)
	if cl.LateMin != 0 || cl.LateRawMin != 4 {
		t.Errorf("10:04 within grace: %+v", cl)
	}
	cl = CalcDay(nov(3), pt50, e, at(3, "10:05"), g)
	if cl.LateMin != 0 {
		t.Errorf("10:05 == grace -> 0: %+v", cl)
	}
	cl = CalcDay(nov(3), pt50, e, at(3, "10:06"), g)
	if cl.LateMin != 6 { // full minutes, not minus grace
		t.Errorf("10:06 -> full 6: %+v", cl)
	}
	// seconds floor: 10:05:59 is 5 whole minutes
	cl = CalcDay(nov(3), pt50, e, at(3, "10:05").Add(59*time.Second), g)
	if cl.LateRawMin != 5 || cl.LateMin != 0 {
		t.Errorf("%+v", cl)
	}
	// grace 0: 1 second late = 0 whole minutes
	cl = CalcDay(nov(3), pt50, e, at(3, "10:00").Add(59*time.Second), st)
	if cl.LateMin != 0 {
		t.Errorf("%+v", cl)
	}
}

func TestNoShiftPending(t *testing.T) {
	cin := at(10, "11:00")
	cl := CalcDay(nov(10), pt50, nil, cin, st)
	if cl.HasShift || cl.WorkedMin != 0 || cl.LateMin != 0 {
		t.Errorf("%+v", cl)
	}
	if !cl.EndTS.Equal(cin.Add(9 * time.Hour)) {
		t.Errorf("expected end = check-in + 9h, got %v", cl.EndTS)
	}
	custom := st
	custom.StandardMinutes = 480
	if e := ExpectedEnd(cin, nov(10), nil, custom); !e.Equal(cin.Add(8 * time.Hour)) {
		t.Error(e)
	}
	if e := ExpectedEnd(cin, nov(10), shift("10:00", "19:00"), st); !e.Equal(at(10, "19:00")) {
		t.Error(e)
	}
}

func TestRoundingHalfAwayFromZero(t *testing.T) {
	// 7 min regular at 50/h: 7/60*50 = 5.8333.. -> 5.83; 0.5 satang cases below
	e := Employee{Type: PartTime, HourlyRate: 0.15}
	// 5h shift, no break: 300 min -> 5h * 0.15 = 0.75
	cl := CalcDay(nov(2), e, shift("10:00", "15:00"), at(2, "10:00"), st)
	if cl.PayRegular() != 75 {
		t.Error(cl.PayRegular())
	}
	// 1 min: shift 10:00-10:01 -> 1/60*0.3 = 0.005 -> rounds up to 0.01
	e2 := Employee{Type: PartTime, HourlyRate: 0.3}
	cl = CalcDay(nov(2), e2, shift("10:00", "10:01"), at(2, "10:00"), st)
	if cl.PayRegular() != 1 {
		t.Errorf("0.005 should round to 0.01, got %v", cl.PayRegular())
	}
}

func TestMonthNovember(t *testing.T) {
	now := farNow
	in := []DayInput{}
	add := func(emp Employee, d int, s, e, cin, status string) {
		di := DayInput{WorkDate: nov(d), Employee: emp, Shift: shift(s, e)}
		if cin != "" {
			di.Att = &Attendance{CheckIn: at(d, cin), Status: status, Source: "gps"}
		}
		in = append(in, di)
	}
	add(pt50, 2, "10:00", "21:00", "10:00", StatusApproved)
	add(pt50, 3, "10:00", "19:00", "10:30", StatusApproved)
	add(pt50, 4, "10:00", "21:00", "10:30", StatusApproved)
	add(pt50, 5, "10:00", "19:00", "09:40", StatusApproved)
	add(pt50, 6, "10:00", "19:00", "", "")
	add(pt50, 7, "10:00", "19:00", "10:00", StatusRejected)
	add(ft15k, 2, "10:00", "23:00", "10:00", StatusApproved)
	add(ft15k, 3, "10:00", "19:00", "10:45", StatusApproved)
	in = append(in, DayInput{WorkDate: nov(10), Employee: pt60, Att: &Attendance{CheckIn: at(10, "11:00"), Status: StatusPending}})
	add(pt60, 11, "10:00", "15:00", "10:00", StatusApproved)

	rows := MonthDetail(now, st, in)
	sum := MonthSummary([]Employee{pt50, ft15k, pt60, {ID: 9, Name: "ออก", Type: PartTime, Active: false}}, rows)
	if len(sum) != 3 {
		t.Fatalf("inactive without rows must be hidden: %d", len(sum))
	}
	by := map[string]Summary{}
	for _, s := range sum {
		by[s.Employee.Name] = s
	}
	a, b, c := by["เอ"], by["บี"], by["ซี"]
	if a.DaysWorked != 4 || a.DaysAbsent != 2 {
		t.Errorf("A days %+v", a)
	}
	if !near(a.OTMin, 240) || a.LateDays != 2 || a.LateMin != 60 || !near(a.RegMin, 1860) || !near(a.WorkedMin, 2100) {
		t.Errorf("A mins %+v", a)
	}
	if a.NetPay != 185000 {
		t.Errorf("A net %v want 1850", a.NetPay)
	}
	if !near(b.PayOT.Float(), 375) || !near(b.LateDeduct.Float(), 90) || b.NetPay != 1528500 {
		t.Errorf("B %+v net %v", b, b.NetPay)
	}
	if b.PayRegular != 1500000 {
		t.Errorf("FT pay_regular = salary: %v", b.PayRegular)
	}
	if c.DaysPending != 1 || c.NetPay != 30000 || !near(c.WorkedMin, 300) {
		t.Errorf("C %+v", c)
	}
	// ordering: part_time first (a, ซี by name), then full_time
	if sum[len(sum)-1].Employee.Type != FullTime {
		t.Errorf("order: %v", sum)
	}

	// detail
	absentA := 0
	var d4 DayRow
	for _, r := range rows {
		if r.Name == "เอ" && r.State == StateAbsent {
			absentA++
			if r.CheckInAt == nil && r.Status != StateAbsent {
				t.Errorf("absent row status %q", r.Status)
			}
		}
		if r.Name == "เอ" && r.WorkDate.Equal(nov(4)) {
			d4 = r
		}
	}
	if absentA != 2 {
		t.Errorf("absent rows %d", absentA)
	}
	if d4.LateMin != 30 || d4.BreakMin != 60 || !near(d4.WorkedMin, 570) || !near(d4.OTMin, 120) ||
		d4.PayRegular != 37500 || d4.PayOT != 15000 || d4.State != StateLate {
		t.Errorf("4 Nov %+v", d4)
	}
	// pending row: no money, no worked minutes
	for _, r := range rows {
		if r.Status == StatusPending && (r.WorkedMin != 0 || r.PayRegular != 0 || r.PayOT != 0 || r.State != StatePending) {
			t.Errorf("pending row %+v", r)
		}
	}
	// ordering by date then name
	for i := 1; i < len(rows); i++ {
		if rows[i].WorkDate.Before(rows[i-1].WorkDate) {
			t.Error("not sorted")
		}
	}

	// staff view (A): 2100 min, OT 240, late 60, absent 2, 6 days, newest first, no money fields by type
	var aRows []DayRow
	for _, r := range rows {
		if r.EmployeeID == 1 {
			aRows = append(aRows, r)
		}
	}
	m := EmployeeMonth(aRows)
	if !near(m.Summary.WorkedMin, 2100) || !near(m.Summary.OTMin, 240) || m.Summary.LateMin != 60 ||
		m.Summary.DaysAbsent != 2 || len(m.Days) != 6 || m.Summary.DaysWorked != 4 {
		t.Errorf("%+v", m.Summary)
	}
	if !m.Days[0].WorkDate.Equal(nov(7)) {
		t.Errorf("newest first: %v", m.Days[0].WorkDate)
	}
}

func TestAbsentOnlyAfterShiftEnded(t *testing.T) {
	in := []DayInput{{WorkDate: nov(6), Employee: pt50, Shift: shift("10:00", "19:00")}}
	if rows := MonthDetail(at(6, "18:59"), st, in); len(rows) != 0 {
		t.Error("shift not over yet")
	}
	rows := MonthDetail(at(6, "19:01"), st, in)
	if len(rows) != 1 || rows[0].State != StateAbsent || rows[0].CheckInAt != nil || !near(rows[0].SchedMin, 540) || rows[0].Source != "" {
		t.Errorf("%+v", rows)
	}
	// a day with neither shift nor attendance -> nothing
	if rows := MonthDetail(farNow, st, []DayInput{{WorkDate: nov(6), Employee: pt50}}); len(rows) != 0 {
		t.Error("off day")
	}
}

func TestRejectedStates(t *testing.T) {
	onShift := DayInput{WorkDate: nov(7), Employee: pt50, Shift: shift("10:00", "19:00"), Att: &Attendance{CheckIn: at(7, "10:00"), Status: StatusRejected}}
	noShift := DayInput{WorkDate: nov(8), Employee: pt50, Att: &Attendance{CheckIn: at(8, "10:00"), Status: StatusRejected}}
	rows := MonthDetail(farNow, st, []DayInput{onShift, noShift})
	if rows[0].State != StateAbsent || rows[0].WorkedMin != 0 || rows[0].PayRegular != 0 {
		t.Errorf("%+v", rows[0])
	}
	if rows[1].State != StateRejected {
		t.Errorf("%+v", rows[1])
	}
}

func TestApprovedWithoutShiftNotPaid(t *testing.T) {
	in := DayInput{WorkDate: nov(8), Employee: pt50, Att: &Attendance{CheckIn: at(8, "10:00"), Status: StatusApproved}}
	rows := MonthDetail(farNow, st, []DayInput{in})
	r := rows[0]
	if r.State != StatePresent || r.WorkedMin != 0 || r.PayRegular != 0 || r.StartTime != nil {
		t.Errorf("%+v", r)
	}
}

func TestFullTimeFormulaWithSettings(t *testing.T) {
	s := st
	s.OTMultiplier = 2
	s.FTDaysPerMonth = 26
	s.FTHoursPerDay = 9
	// 10:00-23:00 -> 4h OT. base = 15000/26/9 = 64.1025.. ; *2*4 = 512.82
	cl := CalcDay(nov(2), ft15k, shift("10:00", "23:00"), at(2, "10:00"), s)
	if cl.PayOT() != 51282 {
		t.Errorf("%v", cl.PayOT())
	}
}

func TestFT15285Example(t *testing.T) {
	in := []DayInput{
		{WorkDate: nov(2), Employee: ft15k, Shift: shift("10:00", "23:00"), Att: &Attendance{CheckIn: at(2, "10:00"), Status: StatusApproved}},
		{WorkDate: nov(3), Employee: ft15k, Shift: shift("10:00", "19:00"), Att: &Attendance{CheckIn: at(3, "10:45"), Status: StatusApproved}},
	}
	s := MonthSummary([]Employee{ft15k}, MonthDetail(farNow, st, in))[0]
	if s.NetPay.String() != "15285.00" {
		t.Error(s.NetPay)
	}
}

func TestDayState(t *testing.T) {
	sh := shift("10:00", "19:00")
	d := nov(5)
	cases := []struct {
		now  time.Time
		sh   *Shift
		st   string
		late int
		want string
	}{
		{at(5, "09:00"), sh, StatusPending, 0, StatePending},
		{at(5, "20:00"), nil, StatusRejected, 0, StateRejected},
		{at(5, "11:00"), sh, StatusApproved, 10, StateLate},
		{at(5, "11:00"), sh, StatusApproved, 0, StatePresent},
		{at(5, "19:01"), sh, "", 0, StateAbsent},
		{at(5, "10:01"), sh, "", 0, StateNotIn},
		{at(5, "09:00"), sh, "", 0, StateUpcoming},
		{at(5, "09:00"), nil, "", 0, StateOff},
	}
	for i, c := range cases {
		if got := DayState(c.now, d, c.sh, c.st, c.late); got != c.want {
			t.Errorf("%d: %s want %s", i, got, c.want)
		}
	}
}

func TestMonthRange(t *testing.T) {
	today := schedule.Date(2026, 12, 21)
	if ValidateMonthRange(schedule.Date(2025, 12, 1), today) != nil {
		t.Error("12 months back ok")
	}
	if ValidateMonthRange(schedule.Date(2025, 11, 30), today) != ErrMonthTooOld {
		t.Error("13 months back rejected")
	}
	if ValidateMonthRange(schedule.Date(2027, 1, 1), today) != nil {
		t.Error("future ok")
	}
}

func TestSettingsValidate(t *testing.T) {
	if st.Validate() != nil {
		t.Fatal("defaults valid")
	}
	bad := []func(*Settings){
		func(s *Settings) { s.GraceMinutes = 121 }, func(s *Settings) { s.NotifyBeforeMinutes = 4 },
		func(s *Settings) { s.StandardMinutes = 59 }, func(s *Settings) { s.OTMultiplier = 0.9 },
		func(s *Settings) { s.FTDaysPerMonth = 0 }, func(s *Settings) { s.FTHoursPerDay = -1 },
		func(s *Settings) { s.BreakMinutes = 241 }, func(s *Settings) { s.BreakMinShiftMinutes = 1441 },
	}
	for i, f := range bad {
		s := st
		f(&s)
		if s.Validate() == nil {
			t.Errorf("case %d should fail", i)
		}
	}
}

func TestHolidayPay(t *testing.T) {
	hol := func(s, e string) *Shift { return &Shift{Start: clk(s), End: clk(e), Holiday: true} }
	cases := []struct {
		name                  string
		emp                   Employee
		s, e, cin             string
		payReg, payOT, payHol float64
		ld                    float64
	}{
		// part-time 50/h: every hour x2. 8h regular = 400 + 400 holiday extra
		{"PT 10-19 holiday = 8h x2 = 800", pt50, "10:00", "19:00", "10:00", 400, 0, 400, 0},
		// 8h + 2h OT: OT x2 (not 1.5) = 200, total 1000
		{"PT 10-21 holiday OT x2 = 1000", pt50, "10:00", "21:00", "10:00", 400, 200, 400, 0},
		// late 30: 7.5h regular -> 375 + 375
		{"PT late 30 on holiday = 750", pt50, "10:00", "19:00", "10:30", 375, 0, 375, 0},
		// full-time 15000/30/8 = 62.5/h: salary covers the day, +1x for 8h = 500, OT 4h x2 = 500
		{"FT holiday 10-23 = +500 regular, OT 4h x2 = 500", ft15k, "10:00", "23:00", "10:00", 0, 500, 500, 0},
		{"FT late 45 on holiday still deducts", ft15k, "10:00", "19:00", "10:45", 0, 0, 453.13, 90},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cl := CalcDay(nov(4), c.emp, hol(c.s, c.e), at(4, c.cin), st)
			if !near(cl.PayRegular().Float(), c.payReg) || !near(cl.PayOT().Float(), c.payOT) || !near(cl.PayHoliday().Float(), c.payHol) || !near(cl.LateDeduct().Float(), c.ld) {
				t.Errorf("reg=%v ot=%v hol=%v ld=%v", cl.PayRegular(), cl.PayOT(), cl.PayHoliday(), cl.LateDeduct())
			}
		})
	}
	// not a holiday: no extra
	if cl := CalcDay(nov(4), pt50, shift("10:00", "19:00"), at(4, "10:00"), st); cl.PayHoliday() != 0 {
		t.Error(cl.PayHoliday())
	}
}

func TestHolidayInMonth(t *testing.T) {
	in := []DayInput{
		{WorkDate: nov(3), Employee: pt50, Shift: shift("10:00", "19:00"), Att: &Attendance{CheckIn: at(3, "10:00"), Status: StatusApproved}},
		{WorkDate: nov(5), Employee: pt50, Shift: &Shift{Start: clk("10:00"), End: clk("21:00"), Holiday: true}, Att: &Attendance{CheckIn: at(5, "10:00"), Status: StatusApproved}},
		{WorkDate: nov(5), Employee: ft15k, Shift: &Shift{Start: clk("10:00"), End: clk("19:00"), Holiday: true}, Att: &Attendance{CheckIn: at(5, "10:00"), Status: StatusApproved}},
		// holiday shift still pending: not paid, not counted
		{WorkDate: nov(6), Employee: pt50, Shift: &Shift{Start: clk("10:00"), End: clk("19:00"), Holiday: true}, Att: &Attendance{CheckIn: at(6, "10:00"), Status: StatusPending}},
	}
	rows := MonthDetail(farNow, st, in)
	if !rows[1].Holiday || rows[0].Holiday {
		t.Fatalf("holiday flag on rows: %+v", rows)
	}
	sum := MonthSummary([]Employee{pt50, ft15k}, rows)
	pt, ft := sum[0], sum[1]
	// PT: 400 (normal day) + 400 + 200 OT + 400 holiday extra = 1400
	if pt.HolidayDays != 1 || !near(pt.PayHoliday.Float(), 400) || !near(pt.NetPay.Float(), 1400) {
		t.Errorf("pt: %+v", pt)
	}
	// FT: 15000 + 500 holiday extra
	if ft.HolidayDays != 1 || !near(ft.PayHoliday.Float(), 500) || !near(ft.NetPay.Float(), 15500) {
		t.Errorf("ft: %+v", ft)
	}
}
