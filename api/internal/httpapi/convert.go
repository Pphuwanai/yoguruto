package httpapi

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"yoguruto/api/internal/payroll"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

var okObj = map[string]bool{"ok": true}

// tstamp marshals like PostgreSQL to_json(timestamptz) in Asia/Bangkok: "2026-12-21T10:05:00+07:00"
// (microsecond precision, trailing zeros trimmed).
type tstamp time.Time

func (t tstamp) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(t).In(schedule.BKK).Truncate(time.Microsecond).Format(time.RFC3339Nano))
}

func ts(t time.Time) *tstamp {
	v := tstamp(t)
	return &v
}

func tsp(t *time.Time) *tstamp {
	if t == nil {
		return nil
	}
	return ts(*t)
}

// nz maps "" to JSON null.
func nz(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// hm cuts "HH:MM:SS" to "HH:MM" (nil stays nil).
func hm(s *string) *string {
	if s == nil || len(*s) < 5 {
		return s
	}
	v := (*s)[:5]
	return &v
}

func hmS(s string) string {
	if len(s) < 5 {
		return s
	}
	return s[:5]
}

func clockPtr(c *schedule.Clock) *string {
	if c == nil {
		return nil
	}
	v := c.HMS()
	return &v
}

func mustDate(s string) time.Time {
	d, err := schedule.ParseDate(s)
	if err != nil {
		return time.Time{}
	}
	return d
}

func mustClock(s string) schedule.Clock {
	c, err := schedule.ParseClock(s)
	if err != nil {
		return 0
	}
	return c
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func pSettings(v store.Settings) payroll.Settings {
	return payroll.Settings{
		GraceMinutes: v.GraceMinutes, NotifyBeforeMinutes: v.NotifyBeforeMinutes, StandardMinutes: v.StandardMinutes,
		OTMultiplier: v.OTMultiplier, FTDaysPerMonth: v.FTDaysPerMonth, FTHoursPerDay: v.FTHoursPerDay,
		BreakMinutes: v.BreakMinutes, BreakMinShiftMinutes: v.BreakMinShiftMinutes,
	}
}

func pEmployee(e store.EmployeeRef) payroll.Employee {
	return payroll.Employee{ID: e.ID, Name: e.Name, Nickname: deref(e.Nickname), Type: e.EmpType, Active: e.Active,
		HourlyRate: e.HourlyRate, MonthlySalary: e.MonthlySalary, LateRatePerMin: e.LateRatePerMin}
}

func pShift(s *store.ShiftRec) *payroll.Shift {
	if s == nil {
		return nil
	}
	return &payroll.Shift{Start: mustClock(s.StartTime), End: mustClock(s.EndTime), BranchName: deref(s.BranchName), Holiday: s.Holiday}
}

func pAtt(a *store.AttRec) *payroll.Attendance {
	if a == nil {
		return nil
	}
	return &payroll.Attendance{CheckIn: a.CheckInAt, Status: a.Status, Source: a.Source, BranchName: deref(a.BranchName)}
}

func dayInputs(recs []store.DayRecord) []payroll.DayInput {
	out := make([]payroll.DayInput, 0, len(recs))
	for _, r := range recs {
		out = append(out, payroll.DayInput{WorkDate: mustDate(r.WorkDate), Employee: pEmployee(r.Employee), Shift: pShift(r.Shift), Att: pAtt(r.Att)})
	}
	return out
}

// ---- lenient JSON scalars (the old SQL accepted anything castable from the jsonb text) ----

type flexNum struct {
	V   float64
	Set bool
}

func (f *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	s = strings.Trim(s, `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return errBadBody
	}
	f.V, f.Set = v, true
	return nil
}

// Int returns the value as int; ok is false if it has a fractional part.
func (f flexNum) Int() (int, bool) {
	if f.V != math.Trunc(f.V) || math.Abs(f.V) > 1e9 {
		return 0, false
	}
	return int(f.V), true
}

type flexBool struct {
	V   bool
	Set bool
}

func (f *flexBool) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	switch strings.ToLower(s) {
	case "null":
		return nil
	case "true", "t", "1", "yes", "on":
		f.V, f.Set = true, true
	case "false", "f", "0", "no", "off":
		f.V, f.Set = false, true
	default:
		return errBadBody
	}
	return nil
}

type flexStr struct {
	V   string
	Set bool
}

func (f *flexStr) UnmarshalJSON(b []byte) error {
	if strings.TrimSpace(string(b)) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		// ->> converts numbers to text too
		s = strings.TrimSpace(string(b))
	}
	f.V, f.Set = s, true
	return nil
}
