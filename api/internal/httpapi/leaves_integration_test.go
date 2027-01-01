package httpapi_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

// The owner records days off; a day is either a shift or a leave; the month summary counts them.
func TestLeaves(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Bee", EmpType: "full_time", MonthlySalary: 15000, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	owner := e.ownerToken(t)
	first := schedule.MonthStart(schedule.Today(time.Now()))
	d := func(n int) string { return schedule.FormatDate(schedule.AddDays(first, n)) }
	month := d(0)

	if code, j := e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": d(1), "start": "09:00", "end": "18:00"}); code != 200 || j["ok"] != true {
		t.Fatalf("shift: %d %v", code, j)
	}
	for _, x := range []struct {
		day        int
		kind, note string
	}{{1, "sick", "ไข้หวัด"}, {2, "", ""}, {3, "other", "งานบวช"}} {
		if code, j := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": id, "date": d(x.day), "kind": x.kind, "note": x.note}); code != 200 || j["ok"] != true {
			t.Fatalf("leave %d: %d %v", x.day, code, j)
		}
	}
	// the leave replaced the shift of day 1
	if sh, _ := e.st.FindShift(ctx, id, d(1)); sh != nil {
		t.Fatalf("shift should be gone: %+v", sh)
	}
	list := e.doList("GET", "/api/admin/leaves?from="+d(0)+"&to="+d(27), owner)
	if len(list) != 3 || list[0]["work_date"] != d(1) || list[0]["kind"] != "sick" || list[0]["note"] != "ไข้หวัด" ||
		list[1]["kind"] != "weekly" || list[1]["note"] != nil || list[2]["kind"] != "other" || list[2]["note"] != "งานบวช" {
		t.Fatalf("leaves: %v", list)
	}
	leaveDays := func() float64 {
		for _, r := range e.doList("GET", "/api/admin/month/summary?month="+month, owner) {
			if r["employee_id"] == float64(id) {
				return r["leave_days"].(float64)
			}
		}
		return -1
	}
	if n := leaveDays(); n != 3 {
		t.Fatalf("leave_days = %v, want 3", n)
	}
	// saving a shift on a leave day removes the leave
	e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": d(2), "start": "09:00", "end": "18:00"})
	// deleting a leave
	if code, j := e.do("DELETE", "/api/admin/leaves?employee_id="+itoa(id)+"&date="+d(3), owner, nil); code != 200 || j["ok"] != true {
		t.Fatalf("delete: %d %v", code, j)
	}
	if n := leaveDays(); n != 1 {
		t.Fatalf("leave_days = %v, want 1", n)
	}
	// other without a reason, unknown kind
	if code, _ := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": id, "date": d(5), "kind": "other", "note": "  "}); code != 400 {
		t.Fatalf("other without note: %d", code)
	}
	if code, _ := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": id, "date": d(5), "kind": "party"}); code != 400 {
		t.Fatalf("bad kind: %d", code)
	}
	// changing the kind of an existing day off
	if code, _ := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": id, "date": d(1), "kind": "vacation"}); code != 200 {
		t.Fatalf("change kind: %d", code)
	}
	if l := e.doList("GET", "/api/admin/leaves?from="+d(1)+"&to="+d(1), owner); len(l) != 1 || l[0]["kind"] != "vacation" || l[0]["note"] != nil {
		t.Fatalf("after change: %v", l)
	}
	// note too long, unknown employee
	if code, _ := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": id, "date": d(5), "note": strings.Repeat("ก", 201)}); code != 400 {
		t.Fatalf("long note: %d", code)
	}
	if code, _ := e.do("PUT", "/api/admin/leaves", owner, map[string]any{"employee_id": 99999, "date": d(5)}); code != 400 {
		t.Fatalf("unknown employee: %d", code)
	}
	// staff cannot reach it
	if code, _ := e.do("GET", "/api/admin/leaves?from="+d(0)+"&to="+d(27), "", nil); code != 401 {
		t.Fatalf("no auth: %d", code)
	}
}

// ownerToken creates the owner (once) and logs in.
func (e *env) ownerToken(t *testing.T) string {
	t.Helper()
	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(context.Background(), "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	tok, _ := j["token"].(string)
	return tok
}
