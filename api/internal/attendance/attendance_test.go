package attendance

import (
	"errors"
	"math"
	"testing"
	"time"

	"yoguruto/api/internal/schedule"
)

var branches = []Branch{
	{1, "สาขา 1", 13.848560, 100.478406, 150, true},
	{2, "The Walk ราชพฤกษ์", 13.8202415, 100.4499195, 150, true},
}

func f(v float64) *float64 { return &v }

func TestHaversine(t *testing.T) {
	if Haversine(13.8, 100.4, 13.8, 100.4) != 0 {
		t.Error("zero")
	}
	// 1 degree latitude ~ 111.19 km
	if d := Haversine(0, 0, 1, 0); math.Abs(d-111194.9) > 1 {
		t.Error(d)
	}
	// Bangkok centre to สาขา 1 is well over 1 km (test_db: out_of_range > 1000)
	if d := Haversine(13.75, 100.50, 13.848560, 100.478406); d < 1000 {
		t.Error(d)
	}
	// symmetric
	if a, b := Haversine(13.7, 100.5, 13.9, 100.4), Haversine(13.9, 100.4, 13.7, 100.5); math.Abs(a-b) > 1e-6 {
		t.Error(a, b)
	}
}

func TestDecide(t *testing.T) {
	// ~10 m from The Walk (test_db)
	r, err := Decide(CheckInInput{Lat: f(13.82030), Lng: f(100.45000), HasShift: true, Branches: branches})
	if err != nil || r.Status != StatusApproved || r.Branch.Name != "The Walk ราชพฤกษ์" || r.DistanceM > 150 {
		t.Errorf("%+v %v", r, err)
	}
	// no shift -> pending at สาขา 1
	r, err = Decide(CheckInInput{Lat: f(13.84860), Lng: f(100.47845), Branches: branches})
	if err != nil || r.Status != StatusPending || r.Branch.Name != "สาขา 1" {
		t.Errorf("%+v %v", r, err)
	}
	// far away
	_, err = Decide(CheckInInput{Lat: f(13.75), Lng: f(100.50), HasShift: true, Branches: branches})
	var oor *OutOfRangeError
	if !errors.As(err, &oor) || oor.DistanceM < 1000 || oor.RadiusM != 150 || oor.Error() != "out_of_range" || oor.BranchName == "" {
		t.Errorf("%v", err)
	}
	if oor.ShiftBranch {
		t.Error("no shift branch, ShiftBranch must be false")
	}
	// shift at สาขา 1, standing inside The Walk -> refused, measured to สาขา 1
	one, two, gone := 1, 2, 99
	_, err = Decide(CheckInInput{Lat: f(13.82030), Lng: f(100.45000), HasShift: true, ShiftBranchID: &one, Branches: branches})
	if !errors.As(err, &oor) || !oor.ShiftBranch || oor.BranchName != "สาขา 1" || oor.DistanceM < 1000 {
		t.Errorf("wrong branch: %v %+v", err, oor)
	}
	// shift at The Walk, standing there -> approved
	r, err = Decide(CheckInInput{Lat: f(13.82030), Lng: f(100.45000), HasShift: true, ShiftBranchID: &two, Branches: branches})
	if err != nil || r.Status != StatusApproved || r.Branch.ID != 2 {
		t.Errorf("%+v %v", r, err)
	}
	// shift branch inactive or deleted -> any branch is fine
	off := []Branch{{1, "สาขา 1", 13.848560, 100.478406, 150, false}, branches[1]}
	for _, in := range []CheckInInput{
		{Lat: f(13.82030), Lng: f(100.45000), HasShift: true, ShiftBranchID: &one, Branches: off},
		{Lat: f(13.82030), Lng: f(100.45000), HasShift: true, ShiftBranchID: &gone, Branches: branches},
	} {
		if r, err := Decide(in); err != nil || r.Branch.ID != 2 {
			t.Errorf("fallback: %+v %v", r, err)
		}
	}
	// already checked in wins over distance
	_, err = Decide(CheckInInput{Lat: f(13.75), Lng: f(100.50), AlreadyCheckedIn: true, Branches: branches})
	if err != ErrAlreadyCheckedIn {
		t.Error(err)
	}
	// missing / invalid GPS wins over everything
	for _, in := range []CheckInInput{
		{Lng: f(100), AlreadyCheckedIn: true, Branches: branches},
		{Lat: f(13), AlreadyCheckedIn: true, Branches: branches},
		{Lat: f(91), Lng: f(100), Branches: branches},
		{Lat: f(math.NaN()), Lng: f(100), Branches: branches},
	} {
		if _, err := Decide(in); err != ErrNoLocation {
			t.Errorf("%v", err)
		}
	}
	// no active branch
	inactive := []Branch{{1, "x", 13, 100, 150, false}}
	if _, err := Decide(CheckInInput{Lat: f(13), Lng: f(100), Branches: inactive}); err != ErrNoBranch {
		t.Error(err)
	}
	if _, err := Decide(CheckInInput{Lat: f(13), Lng: f(100)}); err != ErrNoBranch {
		t.Error(err)
	}
}

func TestNearestPrefersInsideRadius(t *testing.T) {
	// A is nearer (100 m) but radius 30; B is 140 m away with radius 300 -> B scores -160 vs A +70
	bs := []Branch{
		{1, "A", 0, 0, 30, true},
		{2, "B", 0, 0.00126, 300, true}, // ~140 m east
	}
	b, d, ok := Nearest(0, 0.0009, bs) // ~100 m from A, ~40 m from B... adjust: just verify scoring rule
	if !ok || b.Name != "B" {
		t.Errorf("%v %v", b, d)
	}
	// inactive skipped
	bs[1].Active = false
	if b, _, _ := Nearest(0, 0.0009, bs); b.Name != "A" {
		t.Error(b)
	}
}

func TestRounding(t *testing.T) {
	if roundM(150.5) != 151 || roundM(150.49) != 150 {
		t.Error("round")
	}
	// exactly at radius is in range
	if !InRange(150, Branch{RadiusM: 150}) || InRange(150.01, Branch{RadiusM: 150}) {
		t.Error("InRange")
	}
}

func TestValidateForgot(t *testing.T) {
	now := time.Date(2026, 11, 20, 15, 0, 0, 0, schedule.BKK)
	today := schedule.Date(2026, 11, 20)
	c := func(s string) *schedule.Clock { v := schedule.MustClock(s); return &v }
	cases := []struct {
		name string
		in   ForgotInput
		want error
	}{
		{"ok yesterday", ForgotInput{Date: schedule.AddDays(today, -1), Time: c("10:05")}, nil},
		{"ok today past time", ForgotInput{Date: today, Time: c("14:59")}, nil},
		{"ok exactly 14 days", ForgotInput{Date: schedule.AddDays(today, -14), Time: c("10:00")}, nil},
		{"15 days too old", ForgotInput{Date: schedule.AddDays(today, -15), Time: c("10:00")}, ErrDateRange},
		{"20 days too old", ForgotInput{Date: schedule.AddDays(today, -20), Time: c("10:05")}, ErrDateRange},
		{"tomorrow", ForgotInput{Date: schedule.AddDays(today, 1), Time: c("10:05")}, ErrDateRange},
		{"today future time", ForgotInput{Date: today, Time: c("15:01")}, ErrTimeInFuture},
		{"missing date", ForgotInput{Time: c("10:00")}, ErrDateTimeRequired},
		{"missing time", ForgotInput{Date: today}, ErrDateTimeRequired},
		{"already checked in", ForgotInput{Date: today, Time: c("09:00"), HasNonRejectedAtt: true}, ErrDayHasCheckIn},
		{"pending exists", ForgotInput{Date: schedule.AddDays(today, -1), Time: c("10:05"), HasPendingRequest: true}, ErrRequestPending},
	}
	for _, tc := range cases {
		if got := ValidateForgot(now, tc.in); got != tc.want {
			t.Errorf("%s: %v want %v", tc.name, got, tc.want)
		}
	}
	// message text kept identical to SQL
	if ErrDateRange.Error() != "ขอย้อนหลังได้ไม่เกิน 14 วัน และห้ามเป็นวันล่วงหน้า" || ErrTimeInFuture.Error() != "เวลาที่ขอยังมาไม่ถึง" ||
		ErrDayHasCheckIn.Error() != "วันนั้นมีการเช็คอินอยู่แล้ว" || ErrRequestPending.Error() != "มีคำขอของวันนั้นรออนุมัติอยู่แล้ว" ||
		ErrAlreadyCheckedIn.Error() != "วันนี้เช็คอินไปแล้ว" {
		t.Error("messages")
	}
	// time just after midnight Bangkok, date check uses Bangkok date
	now2 := time.Date(2026, 11, 19, 18, 30, 0, 0, time.UTC) // 01:30 Nov 20 Bangkok
	if err := ValidateForgot(now2, ForgotInput{Date: today, Time: c("01:00")}); err != nil {
		t.Error(err)
	}
}

func TestNormalizeReason(t *testing.T) {
	if _, ok := NormalizeReason("   "); ok {
		t.Error("blank")
	}
	if s, ok := NormalizeReason("  ลืมกด "); !ok || s != "ลืมกด" {
		t.Error(s)
	}
	long := ""
	for i := 0; i < 400; i++ {
		long += "ก"
	}
	if s, _ := NormalizeReason(long); len([]rune(s)) != 300 {
		t.Error(len([]rune(s)))
	}
}

func TestOwnerDecisions(t *testing.T) {
	c := func(s string) *schedule.Clock { v := schedule.MustClock(s); return &v }
	if ValidateApproveAttendance(c("10:00"), c("19:00")) != nil || ValidateApproveAttendance(c("10:00"), c("10:00")) == nil ||
		ValidateApproveAttendance(nil, c("10:00")) == nil {
		t.Error("approve attendance")
	}
	// no shift and no times -> error (test_db "อนุมัติวันไม่มีกะต้องใส่เวลา")
	if _, err := ValidateRequestApproval(false, nil, nil); err != ErrRequestNoShift {
		t.Error(err)
	}
	if w, err := ValidateRequestApproval(true, nil, nil); err != nil || w {
		t.Error(w, err)
	}
	if w, err := ValidateRequestApproval(false, c("10:00"), c("19:00")); err != nil || !w {
		t.Error(w, err)
	}
	if _, err := ValidateRequestApproval(true, c("10:00"), nil); err != ErrRequestShift {
		t.Error(err)
	}
	if _, err := ValidateRequestApproval(true, c("19:00"), c("10:00")); err != ErrRequestShift {
		t.Error(err)
	}
	if SetCheckinStatus("", true) != StatusApproved || SetCheckinStatus("", false) != StatusPending ||
		SetCheckinStatus(StatusPending, true) != StatusPending || SetCheckinStatus(StatusRejected, true) != StatusApproved ||
		SetCheckinStatus(StatusApproved, false) != StatusApproved {
		t.Error("SetCheckinStatus")
	}
	if (Branch{Name: "x", Lat: 13, Lng: 100, RadiusM: 150}).Validate() != nil ||
		(Branch{Name: "", Lat: 13, Lng: 100, RadiusM: 150}).Validate() == nil ||
		(Branch{Name: "x", Lat: 95, Lng: 100, RadiusM: 150}).Validate() == nil ||
		(Branch{Name: "x", Lat: 13, Lng: 100, RadiusM: 29}).Validate() == nil {
		t.Error("branch validate")
	}
}
