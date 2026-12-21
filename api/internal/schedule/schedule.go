// Package schedule holds the pure date/time helpers and shift rules shared by
// the other domain packages: Asia/Bangkok time, wall-clock times of day,
// shift validation and the "copy last week" mapping.
//
// Nothing here touches a database or HTTP.
package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Asia/Bangkok must work on minimal containers
)

// BKK is the shop's time zone (UTC+7, no DST).
var BKK = loadBKK()

func loadBKK() *time.Location {
	if l, err := time.LoadLocation("Asia/Bangkok"); err == nil {
		return l
	}
	return time.FixedZone("Asia/Bangkok", 7*3600)
}

// Date returns the calendar date y-m-d as midnight in Bangkok.
func Date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, BKK)
}

// Today returns today's date in Bangkok (midnight Bangkok time).
func Today(now time.Time) time.Time {
	n := now.In(BKK)
	return Date(n.Year(), n.Month(), n.Day())
}

// DateOf truncates any instant to its Bangkok calendar date.
func DateOf(t time.Time) time.Time { return Today(t) }

// ParseDate parses "YYYY-MM-DD" (Bangkok midnight).
func ParseDate(s string) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), BKK)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q", s)
	}
	return t, nil
}

// FormatDate renders "YYYY-MM-DD".
func FormatDate(d time.Time) string { return d.In(BKK).Format("2006-01-02") }

// AddDays moves a date by n calendar days (keeps midnight Bangkok).
func AddDays(d time.Time, n int) time.Time {
	d = d.In(BKK)
	return Date(d.Year(), d.Month(), d.Day()+n)
}

// DaysBetween returns b - a in whole calendar days.
func DaysBetween(a, b time.Time) int {
	a, b = Today(a), Today(b)
	return int(b.Sub(a).Round(time.Hour) / (24 * time.Hour))
}

// MonthStart is the first day of d's month.
func MonthStart(d time.Time) time.Time {
	d = d.In(BKK)
	return Date(d.Year(), d.Month(), 1)
}

// NextMonthStart is the first day of the month after d's month.
func NextMonthStart(d time.Time) time.Time {
	d = d.In(BKK)
	return Date(d.Year(), d.Month()+1, 1)
}

// Monday returns the Monday of the week containing d.
func Monday(d time.Time) time.Time {
	d = Today(d)
	off := (int(d.Weekday()) + 6) % 7 // Monday = 0
	return AddDays(d, -off)
}

// IsMonday reports whether d is a Monday.
func IsMonday(d time.Time) bool { return d.In(BKK).Weekday() == time.Monday }

// Clock is a wall-clock time of day (offset from midnight).
type Clock time.Duration

// ParseClock accepts "HH:MM" or "HH:MM:SS".
func ParseClock(s string) (Clock, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("invalid time %q", s)
	}
	var v [3]int
	for i, p := range parts {
		if len(p) == 0 || len(p) > 2 {
			return 0, fmt.Errorf("invalid time %q", s)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid time %q", s)
		}
		v[i] = n
	}
	if v[0] > 23 || v[1] > 59 || v[2] > 59 {
		return 0, fmt.Errorf("invalid time %q", s)
	}
	return Clock(time.Duration(v[0])*time.Hour + time.Duration(v[1])*time.Minute + time.Duration(v[2])*time.Second), nil
}

// MustClock is ParseClock that panics (for tests and constants).
func MustClock(s string) Clock {
	c, err := ParseClock(s)
	if err != nil {
		panic(err)
	}
	return c
}

// HMS renders "HH:MM:SS" (the API's time format).
func (c Clock) HMS() string {
	s := int(time.Duration(c) / time.Second)
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}

// HM renders "HH:MM".
func (c Clock) HM() string { return c.HMS()[:5] }

// String implements fmt.Stringer ("HH:MM:SS").
func (c Clock) String() string { return c.HMS() }

// At returns the instant of clock time c on date d in Bangkok (SQL local_ts).
func At(d time.Time, c Clock) time.Time {
	d = d.In(BKK)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, BKK).Add(time.Duration(c))
}

// ErrShiftOrder is returned when a shift does not end after it starts.
var ErrShiftOrder = errors.New("เวลาเลิกต้องหลังเวลาเข้า (กะข้ามเที่ยงคืนยังไม่รองรับ)")

// ValidateShift enforces end > start (no overnight shifts).
func ValidateShift(start, end Clock) error {
	if end <= start {
		return ErrShiftOrder
	}
	return nil
}

// ShiftRef is one scheduled shift as stored.
type ShiftRef struct {
	EmployeeID int
	WorkDate   time.Time
	Start, End Clock
	BranchID   *int
}

// CopyWeek maps the shifts of the week starting srcMonday onto the week
// starting dstMonday. Shifts of inactive employees (activeEmployees[id] false
// or missing) and shifts whose target (employee, date) already exists are
// skipped, exactly like "insert ... on conflict do nothing". The result lists
// the shifts to insert; len(result) is the count to report.
func CopyWeek(srcMonday, dstMonday time.Time, src []ShiftRef, activeEmployees map[int]bool, existing map[ExistingKey]bool) []ShiftRef {
	srcMonday, dstMonday = Today(srcMonday), Today(dstMonday)
	shift := DaysBetween(srcMonday, dstMonday)
	seen := map[ExistingKey]bool{}
	var out []ShiftRef
	for _, s := range src {
		d := Today(s.WorkDate)
		off := DaysBetween(srcMonday, d)
		if off < 0 || off > 6 || !activeEmployees[s.EmployeeID] {
			continue
		}
		nd := AddDays(d, shift)
		k := ExistingKey{s.EmployeeID, FormatDate(nd)}
		if existing[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, ShiftRef{EmployeeID: s.EmployeeID, WorkDate: nd, Start: s.Start, End: s.End, BranchID: s.BranchID})
	}
	return out
}

// ExistingKey identifies an (employee, date) shift slot.
type ExistingKey struct {
	EmployeeID int
	Date       string // YYYY-MM-DD
}

// Key builds an ExistingKey.
func Key(employeeID int, d time.Time) ExistingKey { return ExistingKey{employeeID, FormatDate(d)} }
