// Package notify decides which Web Push reminders are due and what they say
// (ported from the SQL cron_tick). Sending stays in internal/webpush; storing
// the notifications rows (unique on employee_id, work_date, kind) stays in
// the store. This package is pure.
//
// Reminders:
//   - "start": shift starts within the next N minutes (window [start-N, start))
//     and the employee has not checked in; shift dates today-1..today+1.
//   - "end": attendance approved/pending whose leave time is within N minutes
//     (window [end-N, end)); work dates today-1..today.
//
// De-duplication: a Reminder's Key is (employee, work_date, kind); the caller
// passes the keys already stored and inserts new ones with ON CONFLICT DO
// NOTHING, so each reminder is created once.
package notify

import (
	"fmt"
	"time"

	"yoguruto/api/internal/schedule"
)

// Kinds.
const (
	KindStart    = "start"
	KindEnd      = "end"
	KindTest     = "test"
	KindMessage  = "message"  // owner replied to a message
	KindDecision = "decision" // owner approved/rejected a check-in or a forgot-check-in request
)

var thaiMonths = [...]string{"ม.ค.", "ก.พ.", "มี.ค.", "เม.ย.", "พ.ค.", "มิ.ย.", "ก.ค.", "ส.ค.", "ก.ย.", "ต.ค.", "พ.ย.", "ธ.ค."}

// ThaiShortDate: "2026-12-30" -> "30 ธ.ค."; input that is not a date is returned unchanged.
func ThaiShortDate(date string) string {
	d, err := schedule.ParseDate(date)
	if err != nil {
		return date
	}
	return fmt.Sprintf("%d %s", d.Day(), thaiMonths[d.Month()-1])
}

// hm cuts "10:00:00" to "10:00".
func hm(t string) string {
	if len(t) >= 5 {
		return t[:5]
	}
	return t
}

// AttendanceDecision is the push for an approved/rejected GPS check-in.
// start/end are the approved shift times (ignored when rejected).
func AttendanceDecision(approved bool, date, start, end string) (title, body string) {
	if approved {
		return "อนุมัติเวลาทำงานแล้ว ✅", fmt.Sprintf("วันที่ %s กะ %s–%s น.", ThaiShortDate(date), hm(start), hm(end))
	}
	return "เวลาทำงานไม่ได้รับอนุมัติ", fmt.Sprintf("เช็คอินวันที่ %s ไม่ได้รับอนุมัติ สงสัยตรงไหนสอบถามเจ้าของร้านได้เลย", ThaiShortDate(date))
}

// ShiftChangedRecheck is the push sent when the owner moved a shift and cancelled the check-in already made
// that day, so the employee must check in again for the new shift.
func ShiftChangedRecheck(date, start, end string) (title, body string) {
	return "กะของคุณเปลี่ยนแล้ว", fmt.Sprintf("วันที่ %s กะใหม่ %s–%s น. การเช็คอินเดิมถูกยกเลิก กดเช็คอินใหม่เมื่อมาถึงร้านนะ",
		ThaiShortDate(date), hm(start), hm(end))
}

// RequestDecision is the push for an approved/rejected forgot-check-in request.
// checkIn is the recorded check-in time (ignored when rejected).
func RequestDecision(approved bool, date, checkIn string) (title, body string) {
	if approved {
		return "อนุมัติคำขอลืมเช็คอินแล้ว ✅", fmt.Sprintf("วันที่ %s บันทึกเวลาเข้า %s น.", ThaiShortDate(date), hm(checkIn))
	}
	return "คำขอลืมเช็คอินไม่ได้รับอนุมัติ", fmt.Sprintf("คำขอวันที่ %s ไม่ได้รับอนุมัติ สงสัยตรงไหนสอบถามเจ้าของร้านได้เลย", ThaiShortDate(date))
}

// Test push texts and cooldown.
const (
	TestTitle    = "ทดสอบแจ้งเตือน"
	TestBody     = "ถ้าเห็นข้อความนี้ แปลว่าแจ้งเตือนใช้งานได้แล้ว"
	TestCooldown = time.Minute
	ErrNoPush    = "ยังไม่ได้เปิดการแจ้งเตือน"
	ErrTestSoon  = "เพิ่งทดสอบไป รอ 1 นาทีแล้วลองใหม่"
)

// TestAllowed reports whether a new test push may be queued, given the time of
// the last test push (zero if none).
func TestAllowed(now, lastTest time.Time) bool {
	return lastTest.IsZero() || !lastTest.After(now.Add(-TestCooldown))
}

// Key identifies one notification (the table's unique key).
type Key struct {
	EmployeeID int
	WorkDate   string // YYYY-MM-DD
	Kind       string
}

// Reminder is one notification to create and push.
type Reminder struct {
	Key
	Title string
	Body  string
}

// ShiftInfo is a shift to consider for "start" reminders.
type ShiftInfo struct {
	EmployeeID int
	Active     bool // employee is active
	WorkDate   time.Time
	Start, End schedule.Clock
	BranchName string
	CheckedIn  bool // any attendance row exists for that day
}

// AttInfo is an attendance row to consider for "end" reminders.
type AttInfo struct {
	EmployeeID int
	Active     bool
	WorkDate   time.Time
	Status     string
	EndTS      time.Time // leave time (shift end, or check-in + standard minutes)
}

// Due returns the reminders due at now. sent holds keys already stored; those
// are skipped. notifyBefore is settings.notify_before_minutes.
func Due(now time.Time, notifyBefore int, shifts []ShiftInfo, atts []AttInfo, sent map[Key]bool) []Reminder {
	before := time.Duration(notifyBefore) * time.Minute
	today := schedule.Today(now)
	var out []Reminder
	seen := map[Key]bool{}
	add := func(r Reminder) {
		if sent[r.Key] || seen[r.Key] {
			return
		}
		seen[r.Key] = true
		out = append(out, r)
	}

	for _, s := range shifts {
		d := schedule.Today(s.WorkDate)
		if !s.Active || s.CheckedIn || d.Before(schedule.AddDays(today, -1)) || d.After(schedule.AddDays(today, 1)) {
			continue
		}
		start := schedule.At(d, s.Start)
		if now.Before(start.Add(-before)) || !now.Before(start) {
			continue
		}
		add(Reminder{
			Key:   Key{s.EmployeeID, schedule.FormatDate(d), KindStart},
			Title: StartTitle(notifyBefore),
			Body:  StartBody(s.Start, s.End, s.BranchName),
		})
	}
	for _, a := range atts {
		d := schedule.Today(a.WorkDate)
		if !a.Active || (a.Status != "approved" && a.Status != "pending") ||
			d.Before(schedule.AddDays(today, -1)) || d.After(today) {
			continue
		}
		if now.Before(a.EndTS.Add(-before)) || !now.Before(a.EndTS) {
			continue
		}
		add(Reminder{
			Key:   Key{a.EmployeeID, schedule.FormatDate(d), KindEnd},
			Title: EndTitle(notifyBefore),
			Body:  EndBody(a.EndTS),
		})
	}
	return out
}

// StartTitle: "อีก 30 นาทีเข้างาน".
func StartTitle(minutes int) string {
	return fmt.Sprintf("อีก %d นาทีเข้างาน", minutes)
}

// StartBody: "กะวันนี้ 10:00–19:00 น. ที่ สาขา 1 อย่าลืมเช็คอินนะ" (branch part optional).
func StartBody(start, end schedule.Clock, branch string) string {
	at := ""
	if branch != "" {
		at = " ที่ " + branch
	}
	return fmt.Sprintf("กะวันนี้ %s–%s น.%s อย่าลืมเช็คอินนะ", start.HM(), end.HM(), at)
}

// EndTitle: "อีก 30 นาทีเลิกงาน".
func EndTitle(minutes int) string {
	return fmt.Sprintf("อีก %d นาทีเลิกงาน", minutes)
}

// EndBody: "เลิกงานเวลา 19:00 น." (leave time in Bangkok).
func EndBody(endTS time.Time) string {
	return fmt.Sprintf("เลิกงานเวลา %s น.", endTS.In(schedule.BKK).Format("15:04"))
}

// ShiftTimes is a shift's schedule for change detection.
type ShiftTimes struct {
	WorkDate   time.Time
	Start, End schedule.Clock
}

// ResetKinds says which stored notifications must be deleted (so the reminder
// fires again) when a shift is saved. old is nil for a brand-new shift
// (SQL trigger: insert resets only the "end" flag of that day's attendance).
// An update resets "start" when the start time or date changed, and "end" when
// the end time or date changed.
func ResetKinds(old *ShiftTimes, cur ShiftTimes) []string {
	if old == nil {
		return []string{KindEnd}
	}
	dateChanged := !schedule.Today(old.WorkDate).Equal(schedule.Today(cur.WorkDate))
	var k []string
	if old.Start != cur.Start || dateChanged {
		k = append(k, KindStart)
	}
	if old.End != cur.End || dateChanged {
		k = append(k, KindEnd)
	}
	return k
}

// RetentionBefore is the cut-off for deleting old notification rows (60 days).
func RetentionBefore(now time.Time) time.Time { return now.Add(-60 * 24 * time.Hour) }

// ClaimFreshness: only notifications created within this time are still pushed.
const ClaimFreshness = 2 * time.Hour
