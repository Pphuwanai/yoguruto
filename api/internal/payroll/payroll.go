// Package payroll implements the Yoguruto day / month calculation rules
// (docs/RULES.md), ported 1:1 from the former SQL view v_day_calc and the
// functions _month_detail / admin_month_summary / emp_month / admin_day.
//
// It is pure: plain structs in, plain structs out. Money is computed with
// exact rational arithmetic (math/big) and rounded to 2 decimals half away
// from zero, matching PostgreSQL numeric round(x, 2), so results are identical
// to the old SQL implementation.
//
// Rules in short:
//   - late      = whole minutes after shift start; <= grace -> 0, else the full amount
//   - early     = counted from the shift start
//   - OT        = part of the scheduled shift beyond StandardMinutes (default 9h incl. break);
//     lateness reduces regular time first
//   - break     = BreakMinutes unpaid, only when the scheduled shift >= BreakMinShiftMinutes
//   - part-time = regular h * rate + OT h * rate * OTMultiplier
//   - full-time = salary + OT pay (salary/days/hours * mult) - late min * late rate
//   - public holiday shift (Shift.Holiday): OT is paid x2 instead of x OTMultiplier, and every regular
//     hour earns one extra hour's pay (PayHoliday). Part-time: reg h*rate*2 + OT h*rate*2 in total.
//     Full-time: salary already covers the holiday, so +1x for regular hours, OT x2.
//   - only approved attendance on a day with a shift is paid; pending is excluded
package payroll

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"time"

	"yoguruto/api/internal/schedule"
)

// Employee types.
const (
	PartTime = "part_time"
	FullTime = "full_time"
)

// Attendance statuses.
const (
	StatusApproved = "approved"
	StatusPending  = "pending"
	StatusRejected = "rejected"
)

// Day states shown to staff / owner.
const (
	StatePresent  = "present"
	StateLate     = "late"
	StateAbsent   = "absent"
	StatePending  = "pending"
	StateRejected = "rejected"
	StateNotIn    = "not_in"
	StateUpcoming = "upcoming"
	StateOff      = "off"
)

// Settings are the shop-wide rules (table settings, id = 1).
type Settings struct {
	GraceMinutes         int
	NotifyBeforeMinutes  int
	StandardMinutes      int // 540 = 9 h including break
	OTMultiplier         float64
	FTDaysPerMonth       float64
	FTHoursPerDay        float64
	BreakMinutes         int
	BreakMinShiftMinutes int
}

// DefaultSettings returns the table defaults.
func DefaultSettings() Settings {
	return Settings{
		GraceMinutes: 0, NotifyBeforeMinutes: 30, StandardMinutes: 540, OTMultiplier: 1.5,
		FTDaysPerMonth: 30, FTHoursPerDay: 8, BreakMinutes: 60, BreakMinShiftMinutes: 360,
	}
}

// Validate mirrors the CHECK constraints of table settings.
func (s Settings) Validate() error {
	in := func(v, lo, hi int) bool { return v >= lo && v <= hi }
	switch {
	case !in(s.GraceMinutes, 0, 120):
		return errors.New("grace_minutes must be 0-120")
	case !in(s.NotifyBeforeMinutes, 5, 180):
		return errors.New("notify_before_minutes must be 5-180")
	case !in(s.StandardMinutes, 60, 1440):
		return errors.New("standard_minutes must be 60-1440")
	case !(s.OTMultiplier >= 1):
		return errors.New("ot_multiplier must be >= 1")
	case !(s.FTDaysPerMonth > 0):
		return errors.New("ft_days_per_month must be > 0")
	case !(s.FTHoursPerDay > 0):
		return errors.New("ft_hours_per_day must be > 0")
	case !in(s.BreakMinutes, 0, 240):
		return errors.New("break_minutes must be 0-240")
	case !in(s.BreakMinShiftMinutes, 0, 1440):
		return errors.New("break_min_shift_minutes must be 0-1440")
	}
	return nil
}

// Employee carries what the calculation needs.
type Employee struct {
	ID             int
	Name           string
	Nickname       string
	Type           string // PartTime | FullTime
	Active         bool
	HourlyRate     float64 // part-time baht/hour
	MonthlySalary  float64 // full-time baht/month
	LateRatePerMin float64 // full-time baht/minute
}

// Shift is a scheduled shift.
type Shift struct {
	Start, End schedule.Clock
	BranchName string
	Holiday    bool // public holiday (วันหยุดนักขัตฤกษ์)
}

// HolidayMultiplier is the pay factor for hours worked on a public holiday.
const HolidayMultiplier = 2

// Attendance is a check-in record.
type Attendance struct {
	CheckIn    time.Time
	Status     string
	Source     string
	BranchName string
}

// DayInput is everything known about one employee on one work date.
// Shift and/or Att may be nil.
type DayInput struct {
	WorkDate time.Time
	Employee Employee
	Shift    *Shift
	Att      *Attendance
}

// Money is an amount in satang (1/100 baht).
type Money int64

// Float returns the amount in baht.
func (m Money) Float() float64 { return float64(m) / 100 }

// String renders "1234.50".
func (m Money) String() string { return fmt.Sprintf("%.2f", m.Float()) }

// ---- exact arithmetic helpers ------------------------------------------

func ratF(f float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	if !ok {
		return new(big.Rat)
	}
	return r
}

func ratMin(d time.Duration) *big.Rat { return big.NewRat(int64(d), int64(time.Minute)) }

// round2 rounds r to 2 decimals half away from zero and returns hundredths.
func round2(r *big.Rat) int64 {
	n := new(big.Int).Mul(r.Num(), big.NewInt(100))
	neg := n.Sign() < 0
	n.Abs(n)
	q, rem := new(big.Int).QuoRem(n, r.Denom(), new(big.Int))
	if new(big.Int).Mul(rem, big.NewInt(2)).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	v := q.Int64()
	if neg {
		v = -v
	}
	return v
}

func mins2(r *big.Rat) float64 { return float64(round2(r)) / 100 }

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// ---- day calculation (v_day_calc) --------------------------------------

// Calc is the per-day calculation result. Minutes are rounded to 2 decimals;
// money is exact internally and exposed rounded via the Pay* methods.
type Calc struct {
	HasShift   bool
	StartTS    time.Time // zero when no shift
	EndTS      time.Time // shift end, or check-in + StandardMinutes when no shift (display / reminders only)
	SchedMin   float64
	BreakMin   int
	LateRawMin int
	LateMin    int
	RegMin     float64
	OTMin      float64
	WorkedMin  float64 // RegMin + OTMin (rounded after adding)

	payRegular, payOT, lateDeduct, payHoliday *big.Rat
}

// PayRegular is the day's regular pay (part-time only), rounded to 2 dp.
func (c Calc) PayRegular() Money { return Money(round2(c.payRegular)) }

// PayOT is the day's OT pay, rounded to 2 dp.
func (c Calc) PayOT() Money { return Money(round2(c.payOT)) }

// PayHoliday is the extra pay for regular hours on a public holiday, rounded to 2 dp.
func (c Calc) PayHoliday() Money { return Money(round2(c.payHoliday)) }

// LateDeduct is the day's late deduction (full-time only), rounded to 2 dp.
func (c Calc) LateDeduct() Money { return Money(round2(c.lateDeduct)) }

// ExpectedEnd is the leave time: shift end, or check-in + standard minutes when
// the day has no shift (pending check-in).
func ExpectedEnd(checkIn time.Time, workDate time.Time, shift *Shift, st Settings) time.Time {
	if shift != nil {
		return schedule.At(workDate, shift.End)
	}
	return checkIn.Add(time.Duration(st.StandardMinutes) * time.Minute)
}

// CalcDay computes the day for a recorded check-in. shift may be nil.
func CalcDay(workDate time.Time, emp Employee, shift *Shift, checkIn time.Time, st Settings) Calc {
	zero := func() *big.Rat { return new(big.Rat) }
	c := Calc{HasShift: shift != nil, payRegular: zero(), payOT: zero(), lateDeduct: zero(), payHoliday: zero()}
	c.EndTS = ExpectedEnd(checkIn, workDate, shift, st)
	if shift == nil {
		return c
	}
	start := schedule.At(workDate, shift.Start)
	end := c.EndTS
	c.StartTS = start
	sched := end.Sub(start)
	c.SchedMin = mins2(ratMin(sched))
	if sched >= time.Duration(st.BreakMinShiftMinutes)*time.Minute {
		c.BreakMin = st.BreakMinutes
	}

	if d := checkIn.Sub(start); d > 0 {
		c.LateRawMin = int(d / time.Minute)
	}
	if c.LateRawMin > st.GraceMinutes {
		c.LateMin = c.LateRawMin
	}
	effStart := start.Add(time.Duration(c.LateMin) * time.Minute)
	span := maxDur(0, end.Sub(effStart))
	stdEnd := start.Add(time.Duration(st.StandardMinutes) * time.Minute)
	ot := maxDur(0, end.Sub(maxTime(effStart, stdEnd)))
	reg := maxDur(0, span-ot-time.Duration(c.BreakMin)*time.Minute)

	regR, otR := ratMin(reg), ratMin(ot)
	c.RegMin = mins2(regR)
	c.OTMin = mins2(otR)
	c.WorkedMin = mins2(new(big.Rat).Add(regR, otR))

	mult := ratF(st.OTMultiplier)
	if shift.Holiday {
		mult = big.NewRat(HolidayMultiplier, 1)
	}
	sixty := big.NewRat(60, 1)
	regH, otH := new(big.Rat).Quo(regR, sixty), new(big.Rat).Quo(otR, sixty)
	var hourly *big.Rat
	if emp.Type == PartTime {
		hourly = ratF(emp.HourlyRate)
		c.payRegular = new(big.Rat).Mul(regH, hourly)
	} else {
		hourly = new(big.Rat).Quo(new(big.Rat).Quo(ratF(emp.MonthlySalary), ratF(st.FTDaysPerMonth)), ratF(st.FTHoursPerDay))
		c.lateDeduct = new(big.Rat).Mul(big.NewRat(int64(c.LateMin), 1), ratF(emp.LateRatePerMin))
	}
	c.payOT = new(big.Rat).Mul(new(big.Rat).Mul(otH, hourly), mult)
	if shift.Holiday {
		c.payHoliday = new(big.Rat).Mul(regH, new(big.Rat).Mul(hourly, big.NewRat(HolidayMultiplier-1, 1)))
	}
	return c
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// ---- month detail (_month_detail) --------------------------------------

// DayRow is one line of the month detail (owner/CSV/staff view).
type DayRow struct {
	WorkDate   time.Time
	EmployeeID int
	Name       string
	Nickname   string
	EmpType    string
	StartTime  *schedule.Clock // nil when the day has no shift
	EndTime    *schedule.Clock
	CheckInAt  *time.Time // nil for absent rows
	Status     string     // approved | pending | rejected | absent
	Source     string     // "" for absent rows
	BranchName string
	SchedMin   float64
	BreakMin   int
	LateMin    int
	WorkedMin  float64
	RegMin     float64
	OTMin      float64
	PayRegular Money
	PayOT      Money
	PayHoliday Money
	LateDeduct Money
	Holiday    bool   // the shift is on a public holiday
	State      string // present | late | absent | pending | rejected
}

// MonthDetail builds the day rows of a month from per-day inputs.
//   - input with attendance -> a row (money/minutes only if approved AND the day has a shift)
//   - input with a shift, no attendance, and the shift already ended -> absent row
//   - anything else is skipped
//
// A rejected check-in on a shift day is state "absent". Rows are ordered by
// date, then name. The caller restricts inputs to the wanted month/employee.
func MonthDetail(now time.Time, st Settings, in []DayInput) []DayRow {
	var rows []DayRow
	for _, d := range in {
		e := d.Employee
		if d.Att != nil {
			c := CalcDay(d.WorkDate, e, d.Shift, d.Att.CheckIn, st)
			paid := d.Att.Status == StatusApproved && d.Shift != nil
			ci := d.Att.CheckIn
			r := DayRow{
				WorkDate: d.WorkDate, EmployeeID: e.ID, Name: e.Name, Nickname: e.Nickname, EmpType: e.Type,
				CheckInAt: &ci, Status: d.Att.Status, Source: d.Att.Source, BranchName: d.Att.BranchName,
				SchedMin: c.SchedMin, BreakMin: c.BreakMin, LateMin: c.LateMin,
			}
			if d.Shift != nil {
				s, en := d.Shift.Start, d.Shift.End
				r.StartTime, r.EndTime = &s, &en
				r.Holiday = d.Shift.Holiday
			}
			if paid {
				r.WorkedMin, r.RegMin, r.OTMin = c.WorkedMin, c.RegMin, c.OTMin
				r.PayRegular, r.PayOT, r.LateDeduct, r.PayHoliday = c.PayRegular(), c.PayOT(), c.LateDeduct(), c.PayHoliday()
			}
			switch d.Att.Status {
			case StatusApproved:
				r.State = StatePresent
				if c.LateMin > 0 {
					r.State = StateLate
				}
			case StatusRejected:
				r.State = StateRejected
				if d.Shift != nil {
					r.State = StateAbsent
				}
			default:
				r.State = d.Att.Status
			}
			rows = append(rows, r)
			continue
		}
		if d.Shift != nil && schedule.At(d.WorkDate, d.Shift.End).Before(now) {
			s, en := d.Shift.Start, d.Shift.End
			rows = append(rows, DayRow{
				WorkDate: d.WorkDate, EmployeeID: e.ID, Name: e.Name, Nickname: e.Nickname, EmpType: e.Type,
				StartTime: &s, EndTime: &en, Status: StateAbsent, BranchName: d.Shift.BranchName, Holiday: d.Shift.Holiday,
				SchedMin: mins2(ratMin(schedule.At(d.WorkDate, en).Sub(schedule.At(d.WorkDate, s)))),
				State:    StateAbsent,
			})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].WorkDate.Equal(rows[j].WorkDate) {
			return rows[i].WorkDate.Before(rows[j].WorkDate)
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// ---- month summary (admin_month_summary) -------------------------------

// Summary is one employee's month totals.
type Summary struct {
	Employee    Employee
	DaysWorked  int // status approved
	DaysAbsent  int // state absent
	DaysPending int // status pending
	WorkedMin   float64
	RegMin      float64
	OTMin       float64
	LateDays    int   // approved and late
	LateMin     int   // sum over approved
	PayRegular  Money // full-time: the monthly salary
	PayOT       Money
	PayHoliday  Money // extra pay for public-holiday hours
	HolidayDays int   // approved days worked on a public holiday
	LateDeduct  Money
	NetPay      Money
}

// MonthSummary totals the rows per employee. Employees are listed when active
// or when they have rows. Order: part_time before full_time (like
// "order by emp_type desc"), then name.
func MonthSummary(employees []Employee, rows []DayRow) []Summary {
	type acc struct {
		worked, absent, pending, lateDays, lateMin, holDays int
		workedMin, regMin, otMin                            int64 // hundredths
		payReg, payOT, lateDed, payHol                      Money
		has                                                 bool
	}
	by := map[int]*acc{}
	for _, r := range rows {
		a := by[r.EmployeeID]
		if a == nil {
			a = &acc{}
			by[r.EmployeeID] = a
		}
		a.has = true
		if r.Status == StatusApproved {
			a.worked++
		}
		if r.State == StateAbsent {
			a.absent++
		}
		if r.Status == StatusPending {
			a.pending++
		}
		a.workedMin += int64(math.Round(r.WorkedMin * 100))
		a.regMin += int64(math.Round(r.RegMin * 100))
		a.otMin += int64(math.Round(r.OTMin * 100))
		if r.Status == StatusApproved && r.LateMin > 0 {
			a.lateDays++
		}
		if r.Status == StatusApproved {
			a.lateMin += r.LateMin
			if r.Holiday {
				a.holDays++
			}
		}
		a.payHol += r.PayHoliday
		a.payReg += r.PayRegular
		a.payOT += r.PayOT
		a.lateDed += r.LateDeduct
	}
	var out []Summary
	for _, e := range employees {
		a := by[e.ID]
		if !e.Active && a == nil {
			continue
		}
		if a == nil {
			a = &acc{}
		}
		s := Summary{
			Employee: e, DaysWorked: a.worked, DaysAbsent: a.absent, DaysPending: a.pending,
			WorkedMin: float64(a.workedMin) / 100, RegMin: float64(a.regMin) / 100, OTMin: float64(a.otMin) / 100,
			LateDays: a.lateDays, LateMin: a.lateMin, PayRegular: a.payReg, PayOT: a.payOT, LateDeduct: a.lateDed,
			PayHoliday: a.payHol, HolidayDays: a.holDays,
		}
		if e.Type == FullTime {
			s.PayRegular = Money(round2(ratF(e.MonthlySalary)))
			s.NetPay = Money(round2(new(big.Rat).Sub(new(big.Rat).Add(ratF(e.MonthlySalary), moneyRat(a.payOT)), moneyRat(a.lateDed)))) + a.payHol
		} else {
			s.NetPay = a.payReg + a.payOT + a.payHol
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Employee, out[j].Employee
		if a.Type != b.Type {
			return a.Type == PartTime // 'part_time' > 'full_time' => desc puts part_time first
		}
		return a.Name < b.Name
	})
	return out
}

func moneyRat(m Money) *big.Rat { return big.NewRat(int64(m), 100) }

// ---- staff month view (emp_month) --------------------------------------

// ErrMonthTooOld is returned for months more than 12 months back.
var ErrMonthTooOld = errors.New("ดูย้อนหลังได้ไม่เกิน 12 เดือน")

// ValidateMonthRange rejects months older than 12 months before today's month.
func ValidateMonthRange(month, today time.Time) error {
	limit := schedule.Date(today.In(schedule.BKK).Year(), today.In(schedule.BKK).Month()-12, 1)
	if schedule.MonthStart(month).Before(limit) {
		return ErrMonthTooOld
	}
	return nil
}

// StaffDay is a day row without any money, for the employee's own view.
type StaffDay struct {
	WorkDate  time.Time
	StartTime *schedule.Clock
	EndTime   *schedule.Clock
	CheckInAt *time.Time
	Status    string
	State     string
	Branch    string
	BreakMin  int
	LateMin   int
	WorkedMin float64
	OTMin     float64
}

// StaffTotals is the staff month summary (hours / late / OT / absences, never money).
type StaffTotals struct {
	DaysWorked, DaysAbsent, DaysPending int
	WorkedMin, RegMin, OTMin            float64
	LateDays, LateMin                   int
}

// StaffMonth is the employee's own month view.
type StaffMonth struct {
	Summary StaffTotals
	Days    []StaffDay // newest first
}

// EmployeeMonth builds the staff view from one employee's month rows.
func EmployeeMonth(rows []DayRow) StaffMonth {
	var m StaffMonth
	var w, rg, ot int64
	for _, r := range rows {
		if r.Status == StatusApproved {
			m.Summary.DaysWorked++
			if r.LateMin > 0 {
				m.Summary.LateDays++
			}
			m.Summary.LateMin += r.LateMin
		}
		if r.State == StateAbsent {
			m.Summary.DaysAbsent++
		}
		if r.Status == StatusPending {
			m.Summary.DaysPending++
		}
		w += int64(math.Round(r.WorkedMin * 100))
		rg += int64(math.Round(r.RegMin * 100))
		ot += int64(math.Round(r.OTMin * 100))
		m.Days = append(m.Days, StaffDay{
			WorkDate: r.WorkDate, StartTime: r.StartTime, EndTime: r.EndTime, CheckInAt: r.CheckInAt,
			Status: r.Status, State: r.State, Branch: r.BranchName, BreakMin: r.BreakMin, LateMin: r.LateMin,
			WorkedMin: r.WorkedMin, OTMin: r.OTMin,
		})
	}
	m.Summary.WorkedMin, m.Summary.RegMin, m.Summary.OTMin = float64(w)/100, float64(rg)/100, float64(ot)/100
	sort.SliceStable(m.Days, func(i, j int) bool { return m.Days[i].WorkDate.After(m.Days[j].WorkDate) })
	return m
}

// ---- owner "today" state (admin_day) -----------------------------------

// DayState derives the owner's per-person state for a date:
// pending / rejected / late / present when there is attendance, otherwise
// absent (shift ended) / not_in (shift started) / upcoming / off.
// attStatus is "" when there is no attendance.
func DayState(now, workDate time.Time, shift *Shift, attStatus string, lateMin int) string {
	switch {
	case attStatus == StatusPending:
		return StatePending
	case attStatus == StatusRejected:
		return StateRejected
	case attStatus != "" && lateMin > 0:
		return StateLate
	case attStatus != "":
		return StatePresent
	case shift != nil && schedule.At(workDate, shift.End).Before(now):
		return StateAbsent
	case shift != nil && schedule.At(workDate, shift.Start).Before(now):
		return StateNotIn
	case shift != nil:
		return StateUpcoming
	}
	return StateOff
}
