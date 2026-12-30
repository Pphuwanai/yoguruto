package notify

import (
	"testing"
	"time"

	"yoguruto/api/internal/schedule"
)

var (
	today = schedule.Date(2026, 11, 20)
	clk   = schedule.MustClock
)

func at(hm string) time.Time { return schedule.At(today, clk(hm)) }

func TestStartReminderWindow(t *testing.T) {
	sh := []ShiftInfo{{EmployeeID: 4, Active: true, WorkDate: today, Start: clk("10:00"), End: clk("23:59")}}
	cases := []struct {
		now  string
		want int
	}{
		{"09:29", 0}, // 31 min before
		{"09:30", 1}, // exactly 30 min before: due
		{"09:50", 1},
		{"09:59", 1},
		{"10:00", 0}, // start reached: window is [start-N, start)
		{"10:30", 0},
	}
	for _, c := range cases {
		got := Due(at(c.now), 30, sh, nil, nil)
		if len(got) != c.want {
			t.Errorf("%s: %d want %d", c.now, len(got), c.want)
		}
	}
	got := Due(at("09:50"), 30, sh, nil, nil)
	r := got[0]
	if r.Kind != KindStart || r.EmployeeID != 4 || r.WorkDate != "2026-11-20" ||
		r.Title != "อีก 30 นาทีเข้างาน" || r.Body != "กะวันนี้ 10:00–23:59 น. อย่าลืมเช็คอินนะ" {
		t.Errorf("%+v", r)
	}
}

func TestStartSkips(t *testing.T) {
	base := ShiftInfo{EmployeeID: 4, Active: true, WorkDate: today, Start: clk("10:00"), End: clk("19:00")}
	now := at("09:45")
	checked := base
	checked.CheckedIn = true
	inactive := base
	inactive.Active = false
	far := base
	far.WorkDate = schedule.AddDays(today, 2)
	for name, s := range map[string]ShiftInfo{"checked in": checked, "inactive": inactive, "date out of range": far} {
		if n := len(Due(now, 30, []ShiftInfo{s}, nil, nil)); n != 0 {
			t.Errorf("%s: %d", name, n)
		}
	}
	// tomorrow 00:10 shift is reminded at today 23:50 (dates today-1..today+1)
	tom := ShiftInfo{EmployeeID: 4, Active: true, WorkDate: schedule.AddDays(today, 1), Start: clk("00:10"), End: clk("05:00")}
	if n := len(Due(at("23:50"), 30, []ShiftInfo{tom}, nil, nil)); n != 1 {
		t.Errorf("midnight crossing: %d", n)
	}
	// custom minutes
	if n := len(Due(at("09:15"), 60, []ShiftInfo{base}, nil, nil)); n != 1 {
		t.Error("60 min window")
	}
	if got := Due(at("09:15"), 60, []ShiftInfo{base}, nil, nil); got[0].Title != "อีก 60 นาทีเข้างาน" {
		t.Error(got[0].Title)
	}
}

func TestBranchInBody(t *testing.T) {
	if b := StartBody(clk("10:00"), clk("19:00"), "The Walk ราชพฤกษ์"); b != "กะวันนี้ 10:00–19:00 น. ที่ The Walk ราชพฤกษ์ อย่าลืมเช็คอินนะ" {
		t.Error(b)
	}
}

func TestEndReminder(t *testing.T) {
	// อี: checked in, shift ends 20 min from "now"
	now := at("14:00")
	atts := []AttInfo{{EmployeeID: 5, Active: true, WorkDate: today, Status: "approved", EndTS: at("14:20")}}
	got := Due(now, 30, nil, atts, nil)
	if len(got) != 1 || got[0].Kind != KindEnd || got[0].Title != "อีก 30 นาทีเลิกงาน" || got[0].Body != "เลิกงานเวลา 14:20 น." {
		t.Errorf("%+v", got)
	}
	// boundaries
	if len(Due(at("13:49"), 30, nil, atts, nil)) != 0 || len(Due(at("13:50"), 30, nil, atts, nil)) != 1 ||
		len(Due(at("14:20"), 30, nil, atts, nil)) != 0 {
		t.Error("end window [end-30, end)")
	}
	// rejected / inactive skipped; pending counts
	rej := atts[0]
	rej.Status = "rejected"
	pend := atts[0]
	pend.Status = "pending"
	if len(Due(now, 30, nil, []AttInfo{rej}, nil)) != 0 || len(Due(now, 30, nil, []AttInfo{pend}, nil)) != 1 {
		t.Error("status filter")
	}
	ina := atts[0]
	ina.Active = false
	if len(Due(now, 30, nil, []AttInfo{ina}, nil)) != 0 {
		t.Error("inactive")
	}
	// yesterday's attendance (night shift end past midnight with no-shift +9h) still considered
	y := AttInfo{EmployeeID: 5, Active: true, WorkDate: schedule.AddDays(today, -1), Status: "pending", EndTS: at("00:20")}
	if len(Due(at("00:00"), 30, nil, []AttInfo{y}, nil)) != 1 {
		t.Error("yesterday")
	}
	// pending (no shift) end = check-in + 9h shown in Bangkok time
	if b := EndBody(time.Date(2026, 11, 20, 7, 5, 0, 0, time.UTC)); b != "เลิกงานเวลา 14:05 น." {
		t.Error(b)
	}
}

func TestNoDuplicates(t *testing.T) {
	sh := []ShiftInfo{{EmployeeID: 4, Active: true, WorkDate: today, Start: clk("10:00"), End: clk("19:00")}}
	atts := []AttInfo{{EmployeeID: 5, Active: true, WorkDate: today, Status: "approved", EndTS: at("09:50")}}
	now := at("09:45")
	first := Due(now, 30, sh, atts, nil)
	if len(first) != 2 {
		t.Fatalf("%d", len(first))
	}
	sent := map[Key]bool{}
	for _, r := range first {
		sent[r.Key] = true
	}
	if n := len(Due(now.Add(time.Minute), 30, sh, atts, sent)); n != 0 {
		t.Errorf("repeat tick must not duplicate: %d", n)
	}
	// duplicate input rows collapse to one reminder
	if n := len(Due(now, 30, append(sh, sh[0]), nil, nil)); n != 1 {
		t.Errorf("dup input: %d", n)
	}
}

func TestResetKinds(t *testing.T) {
	old := ShiftTimes{today, clk("10:00"), clk("19:00")}
	same := func(k []string, want ...string) bool {
		if len(k) != len(want) {
			return false
		}
		for i := range k {
			if k[i] != want[i] {
				return false
			}
		}
		return true
	}
	if k := ResetKinds(nil, old); !same(k, "end") {
		t.Error("insert", k)
	}
	if k := ResetKinds(&old, ShiftTimes{today, clk("10:15"), clk("19:00")}); !same(k, "start") {
		t.Error("start change", k)
	}
	if k := ResetKinds(&old, ShiftTimes{today, clk("10:00"), clk("20:00")}); !same(k, "end") {
		t.Error("end change", k)
	}
	if k := ResetKinds(&old, ShiftTimes{schedule.AddDays(today, 1), clk("10:00"), clk("19:00")}); !same(k, "start", "end") {
		t.Error("date change", k)
	}
	if k := ResetKinds(&old, old); len(k) != 0 {
		t.Error("no change", k)
	}
	// shift time change -> after reset the reminder fires again
	sh := []ShiftInfo{{EmployeeID: 4, Active: true, WorkDate: today, Start: clk("10:15"), End: clk("19:00")}}
	if n := len(Due(at("09:50"), 30, sh, nil, map[Key]bool{})); n != 1 {
		t.Error("re-notify")
	}
}

func TestTestPush(t *testing.T) {
	now := at("12:00")
	if !TestAllowed(now, time.Time{}) || TestAllowed(now, now.Add(-30*time.Second)) || !TestAllowed(now, now.Add(-time.Minute)) {
		t.Error("cooldown")
	}
	if TestTitle != "ทดสอบแจ้งเตือน" || ErrTestSoon != "เพิ่งทดสอบไป รอ 1 นาทีแล้วลองใหม่" || ErrNoPush != "ยังไม่ได้เปิดการแจ้งเตือน" {
		t.Error("texts")
	}
}

func TestDecisionTexts(t *testing.T) {
	if got := ThaiShortDate("2026-12-30"); got != "30 ธ.ค." {
		t.Error(got)
	}
	if got := ThaiShortDate("2027-01-05"); got != "5 ม.ค." {
		t.Error(got)
	}
	if got := ThaiShortDate("bad"); got != "bad" {
		t.Error(got)
	}
	if ti, b := AttendanceDecision(true, "2026-12-30", "10:00:00", "18:00:00"); ti != "อนุมัติเวลาทำงานแล้ว ✅" || b != "วันที่ 30 ธ.ค. กะ 10:00–18:00 น." {
		t.Error(ti, b)
	}
	if ti, b := AttendanceDecision(false, "2026-12-30", "", ""); ti != "เวลาทำงานไม่ได้รับอนุมัติ" || b == "" {
		t.Error(ti, b)
	}
	if ti, b := RequestDecision(true, "2026-12-28", "09:05"); ti != "อนุมัติคำขอลืมเช็คอินแล้ว ✅" || b != "วันที่ 28 ธ.ค. บันทึกเวลาเข้า 09:05 น." {
		t.Error(ti, b)
	}
	if ti, _ := RequestDecision(false, "2026-12-28", ""); ti != "คำขอลืมเช็คอินไม่ได้รับอนุมัติ" {
		t.Error(ti)
	}
}
