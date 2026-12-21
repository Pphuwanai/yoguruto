package schedule

import (
	"testing"
	"time"
)

func TestClock(t *testing.T) {
	cases := map[string]string{"10:00": "10:00:00", "9:05": "09:05:00", "23:59:59": "23:59:59", "00:00": "00:00:00"}
	for in, want := range cases {
		c, err := ParseClock(in)
		if err != nil || c.HMS() != want {
			t.Errorf("%s: %v %v", in, c, err)
		}
	}
	for _, bad := range []string{"", "24:00", "10", "10:60", "a:b", "10:00:00:00", "-1:00"} {
		if _, err := ParseClock(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
	if MustClock("07:30:15").HM() != "07:30" {
		t.Error("HM")
	}
}

func TestValidateShift(t *testing.T) {
	if ValidateShift(MustClock("10:00"), MustClock("19:00")) != nil {
		t.Error("valid")
	}
	if ValidateShift(MustClock("10:00"), MustClock("10:00")) == nil || ValidateShift(MustClock("22:00"), MustClock("02:00")) == nil {
		t.Error("equal/overnight must fail")
	}
}

func TestAtAndToday(t *testing.T) {
	d, _ := ParseDate("2026-11-04")
	ts := At(d, MustClock("10:30"))
	if ts.UTC().Format(time.RFC3339) != "2026-11-04T03:30:00Z" {
		t.Error(ts.UTC())
	}
	// 2026-11-03 18:00 UTC is already Nov 4 in Bangkok
	now := time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC)
	if FormatDate(Today(now)) != "2026-11-04" {
		t.Error(Today(now))
	}
}

func TestMonday(t *testing.T) {
	for in, want := range map[string]string{"2026-11-02": "2026-11-02", "2026-11-08": "2026-11-02", "2026-11-05": "2026-11-02", "2026-11-09": "2026-11-09"} {
		d, _ := ParseDate(in)
		if got := FormatDate(Monday(d)); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
	d, _ := ParseDate("2026-11-02")
	if !IsMonday(d) {
		t.Error("IsMonday")
	}
	if FormatDate(MonthStart(Date(2026, 11, 20))) != "2026-11-01" || FormatDate(NextMonthStart(Date(2026, 12, 20))) != "2027-01-01" {
		t.Error("month")
	}
	if DaysBetween(Date(2026, 11, 2), Date(2026, 11, 9)) != 7 || DaysBetween(Date(2026, 11, 9), Date(2026, 11, 2)) != -7 {
		t.Error("DaysBetween")
	}
}

func TestCopyWeek(t *testing.T) {
	src, _ := ParseDate("2026-11-02")
	dst, _ := ParseDate("2026-11-09")
	br := 2
	shifts := []ShiftRef{
		{1, Date(2026, 11, 2), MustClock("10:00"), MustClock("19:00"), &br},
		{1, Date(2026, 11, 3), MustClock("10:00"), MustClock("19:00"), nil},
		{2, Date(2026, 11, 8), MustClock("11:00"), MustClock("20:00"), nil},
		{3, Date(2026, 11, 4), MustClock("10:00"), MustClock("19:00"), nil}, // inactive
		{1, Date(2026, 11, 9), MustClock("10:00"), MustClock("19:00"), nil}, // outside source week
		{1, Date(2026, 11, 1), MustClock("10:00"), MustClock("19:00"), nil}, // outside source week
	}
	active := map[int]bool{1: true, 2: true}
	existing := map[ExistingKey]bool{Key(1, Date(2026, 11, 10)): true}
	got := CopyWeek(src, dst, shifts, active, existing)
	if len(got) != 2 {
		t.Fatalf("got %d: %+v", len(got), got)
	}
	if FormatDate(got[0].WorkDate) != "2026-11-09" || got[0].BranchID == nil || *got[0].BranchID != 2 {
		t.Errorf("%+v", got[0])
	}
	if FormatDate(got[1].WorkDate) != "2026-11-15" || got[1].EmployeeID != 2 {
		t.Errorf("%+v", got[1])
	}
	// copying twice: everything now exists -> 0
	for _, g := range got {
		existing[Key(g.EmployeeID, g.WorkDate)] = true
	}
	if n := len(CopyWeek(src, dst, shifts, active, existing)); n != 0 {
		t.Errorf("second copy %d", n)
	}
}
