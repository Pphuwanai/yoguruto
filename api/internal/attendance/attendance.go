// Package attendance holds the pure check-in rules: haversine distance,
// nearest-branch selection, the GPS check-in decision, the forgot-check-in
// request validation, and the owner-side approve/decide validations.
// Ported from SQL emp_check_in / emp_request_forgot / admin_decide_request /
// admin_approve_attendance / admin_set_checkin. No database, no HTTP.
package attendance

import (
	"errors"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"yoguruto/api/internal/schedule"
)

// Status values of an attendance row.
const (
	StatusApproved = "approved"
	StatusPending  = "pending"
	StatusRejected = "rejected"
)

// MaxBackfillDays is how far back a forgot-check-in request may reach.
const MaxBackfillDays = 14

// Thai error messages (identical to the former SQL messages).
var (
	ErrNoLocation        = errors.New("ไม่พบตำแหน่ง GPS")
	ErrAlreadyCheckedIn  = errors.New("วันนี้เช็คอินไปแล้ว")
	ErrNoBranch          = errors.New("ยังไม่ได้ตั้งค่าสาขา")
	ErrDateTimeRequired  = errors.New("กรุณาระบุวันและเวลา")
	ErrDateRange         = errors.New("ขอย้อนหลังได้ไม่เกิน 14 วัน และห้ามเป็นวันล่วงหน้า")
	ErrTimeInFuture      = errors.New("เวลาที่ขอยังมาไม่ถึง")
	ErrDayHasCheckIn     = errors.New("วันนั้นมีการเช็คอินอยู่แล้ว")
	ErrRequestPending    = errors.New("มีคำขอของวันนั้นรออนุมัติอยู่แล้ว")
	ErrShiftTimesInvalid = errors.New("เวลาเริ่ม-เลิกไม่ถูกต้อง")
	ErrRequestShift      = errors.New("เวลากะไม่ถูกต้อง")
	ErrRequestNoShift    = errors.New("วันนั้นไม่มีกะ กรุณาระบุเวลาเริ่ม-เลิกงาน")
	ErrTimeRequired      = errors.New("กรุณาใส่เวลา")
)

// ErrOutOfRange is the API error code (not Thai text) for a check-in outside the radius.
const ErrOutOfRange = "out_of_range"

// OutOfRangeError is returned by Decide when the nearest branch is too far.
// Callers map it to {error:"out_of_range", branch_name, distance_m, radius_m}.
type OutOfRangeError struct {
	BranchName  string
	DistanceM   int // rounded metres
	RadiusM     int
	ShiftBranch bool // the branch is the one today's shift names (wrong-branch check-in)
}

func (e *OutOfRangeError) Error() string { return ErrOutOfRange }

// Branch is a work location.
type Branch struct {
	ID       int
	Name     string
	Lat, Lng float64
	RadiusM  int
	Active   bool
}

// Validate mirrors the CHECK constraints of table branches plus the name rule.
func (b Branch) Validate() error {
	switch {
	case strings.TrimSpace(b.Name) == "":
		return errors.New("กรุณาใส่ชื่อสาขา")
	case math.IsNaN(b.Lat) || math.IsNaN(b.Lng) || b.Lat < -90 || b.Lat > 90 || b.Lng < -180 || b.Lng > 180:
		return errors.New("กรุณาใส่พิกัด")
	case b.RadiusM < 30 || b.RadiusM > 2000:
		return errors.New("รัศมีต้องอยู่ระหว่าง 30-2000 เมตร")
	}
	return nil
}

const earthRadiusM = 6371000.0

func rad(d float64) float64 { return d * math.Pi / 180 }

// Haversine returns the great-circle distance in metres.
func Haversine(lat1, lng1, lat2, lng2 float64) float64 {
	s1 := math.Sin(rad(lat2-lat1) / 2)
	s2 := math.Sin(rad(lng2-lng1) / 2)
	a := s1*s1 + math.Cos(rad(lat1))*math.Cos(rad(lat2))*s2*s2
	return 2 * earthRadiusM * math.Asin(math.Sqrt(a))
}

// Nearest picks the active branch with the smallest (distance - radius), so a
// branch you are inside beats a nearer-but-smaller one. Ties keep input order.
// ok is false when there is no active branch.
func Nearest(lat, lng float64, branches []Branch) (b Branch, dist float64, ok bool) {
	best := math.Inf(1)
	for _, c := range branches {
		if !c.Active {
			continue
		}
		d := Haversine(lat, lng, c.Lat, c.Lng)
		if score := d - float64(c.RadiusM); score < best {
			best, b, dist, ok = score, c, d, true
		}
	}
	return
}

// InRange reports whether dist is within the branch radius.
func InRange(dist float64, b Branch) bool { return dist <= float64(b.RadiusM) }

// roundM rounds like PostgreSQL round(numeric): half away from zero.
func roundM(d float64) int { return int(math.Round(d)) }

// CheckInInput is a GPS check-in attempt. Lat/Lng are nil when missing.
type CheckInInput struct {
	Lat, Lng         *float64
	AlreadyCheckedIn bool // any attendance row exists for today (any status)
	HasShift         bool // a shift exists for today
	ShiftBranchID    *int // branch today's shift names; nil = any branch
	Branches         []Branch
}

// CheckInResult is a successful decision.
type CheckInResult struct {
	Status    string // approved (has shift) | pending (no shift)
	Branch    Branch
	Distance  float64 // exact metres, stored as distance_m
	DistanceM int     // rounded, shown to the user
}

// Decide applies the check-in rules in the original order:
// missing GPS -> already checked in -> no branch -> out of range -> status.
// With ShiftBranchID set, "out of range" is measured against that branch only.
// Errors are ErrNoLocation, ErrAlreadyCheckedIn, ErrNoBranch or *OutOfRangeError.
func Decide(in CheckInInput) (CheckInResult, error) {
	if in.Lat == nil || in.Lng == nil || bad(*in.Lat, 90) || bad(*in.Lng, 180) {
		return CheckInResult{}, ErrNoLocation
	}
	if in.AlreadyCheckedIn {
		return CheckInResult{}, ErrAlreadyCheckedIn
	}
	// A shift tied to an active branch allows only that branch. If the branch is
	// inactive or gone, fall back to any branch rather than lock the employee out.
	candidates, pinned := in.Branches, false
	if in.ShiftBranchID != nil {
		for _, c := range in.Branches {
			if c.ID == *in.ShiftBranchID && c.Active {
				candidates, pinned = []Branch{c}, true
				break
			}
		}
	}
	b, dist, ok := Nearest(*in.Lat, *in.Lng, candidates)
	if !ok {
		return CheckInResult{}, ErrNoBranch
	}
	if !InRange(dist, b) {
		return CheckInResult{}, &OutOfRangeError{BranchName: b.Name, DistanceM: roundM(dist), RadiusM: b.RadiusM, ShiftBranch: pinned}
	}
	return CheckInResult{Status: StatusFor(in.HasShift), Branch: b, Distance: dist, DistanceM: roundM(dist)}, nil
}

func bad(v, lim float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) || v < -lim || v > lim }

// StatusFor is the status of a new check-in: approved with a shift, else pending.
func StatusFor(hasShift bool) string {
	if hasShift {
		return StatusApproved
	}
	return StatusPending
}

// ForgotInput is a forgot-check-in request. Date zero / Time nil mean "missing".
type ForgotInput struct {
	Date              time.Time
	Time              *schedule.Clock
	HasNonRejectedAtt bool // attendance for that date with status <> rejected
	HasPendingRequest bool // pending request for that date
}

// ValidateForgot applies the request rules in the original order and returns
// one of the Err* values (or nil). Allowed: today-14 <= date <= today and the
// requested time not in the future.
func ValidateForgot(now time.Time, in ForgotInput) error {
	if in.Date.IsZero() || in.Time == nil {
		return ErrDateTimeRequired
	}
	today := schedule.Today(now)
	d := schedule.Today(in.Date)
	if d.After(today) || schedule.DaysBetween(d, today) > MaxBackfillDays {
		return ErrDateRange
	}
	if schedule.At(d, *in.Time).After(now) {
		return ErrTimeInFuture
	}
	if in.HasNonRejectedAtt {
		return ErrDayHasCheckIn
	}
	if in.HasPendingRequest {
		return ErrRequestPending
	}
	return nil
}

// NormalizeReason is left(nullif(trim(reason),”),300). ok is false when empty.
func NormalizeReason(s string) (string, bool) {
	s = strings.Trim(s, " \t\r\n")
	if s == "" {
		return "", false
	}
	if utf8.RuneCountInString(s) > 300 {
		s = string([]rune(s)[:300])
	}
	return s, true
}

// ValidateApproveAttendance checks the start/end the owner gives when approving
// a pending (no-shift) check-in.
func ValidateApproveAttendance(start, end *schedule.Clock) error {
	if start == nil || end == nil || *end <= *start {
		return ErrShiftTimesInvalid
	}
	return nil
}

// RequestDecision validates approving a forgot request. start/end are the
// optional shift times the owner supplies; hasShift says whether the date
// already has a shift. It returns whether a shift must be created/updated.
func ValidateRequestApproval(hasShift bool, start, end *schedule.Clock) (writeShift bool, err error) {
	if start != nil || end != nil {
		if start == nil || end == nil || *end <= *start {
			return false, ErrRequestShift
		}
		return true, nil
	}
	if !hasShift {
		return false, ErrRequestNoShift
	}
	return false, nil
}

// SetCheckinStatus is the status when the owner adds/edits a check-in time
// (admin_set_checkin): a new row is approved with a shift else pending; an
// existing row keeps its status unless it was rejected (then re-evaluated).
func SetCheckinStatus(existing string, hasShift bool) string {
	if existing == "" || existing == StatusRejected {
		return StatusFor(hasShift)
	}
	return existing
}
