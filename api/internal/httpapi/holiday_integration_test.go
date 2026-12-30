package httpapi_test

import (
	"context"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

// A holiday shift saved by the owner is paid x2 in the month summary and detail.
func TestHolidayShiftPay(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Somchai", EmpType: "part_time", HourlyRate: 50, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	owner, _ := j["token"].(string)

	day := schedule.FormatDate(schedule.AddDays(schedule.Today(time.Now()), -1))
	month := day[:8] + "01"
	if code, j := e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": day, "start": "10:00", "end": "19:00", "holiday": true}); code != 200 || j["ok"] != true {
		t.Fatalf("save shift: %d %v", code, j)
	}
	if _, err := e.db.ExecContext(ctx, `insert into attendance (employee_id, work_date, check_in_at, status, source)
		values ($1, $2::date, ($2 || ' 10:00:00+07')::timestamptz, 'approved', 'gps')`, id, day); err != nil {
		t.Fatal(err)
	}

	list := e.doList("GET", "/api/admin/shifts?from="+day+"&to="+day, owner)
	if len(list) != 1 || list[0]["holiday"] != true {
		t.Fatalf("shift list: %v", list)
	}
	sum := e.doList("GET", "/api/admin/month/summary?month="+month, owner)
	var me map[string]any
	for _, r := range sum {
		if r["employee_id"] == float64(id) {
			me = r
		}
	}
	// 8h x 50 = 400 regular + 400 holiday extra
	if me == nil || me["pay_regular"] != float64(400) || me["pay_holiday"] != float64(400) || me["holiday_days"] != float64(1) || me["net_pay"] != float64(800) {
		t.Fatalf("summary: %v", me)
	}
	det := e.doList("GET", "/api/admin/month/detail?month="+month, owner)
	if len(det) != 1 || det[0]["holiday"] != true || det[0]["pay_holiday"] != float64(400) {
		t.Fatalf("detail: %v", det)
	}

	// the owner saving the shift without the flag clears it
	if code, j := e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": day, "start": "10:00", "end": "19:00"}); code != 200 || j["ok"] != true {
		t.Fatalf("save shift: %d %v", code, j)
	}
	list = e.doList("GET", "/api/admin/shifts?from="+day+"&to="+day, owner)
	if list[0]["holiday"] != false {
		t.Fatalf("holiday not cleared: %v", list)
	}

	// approving a check-in rewrites the shift times but keeps the holiday flag
	e.do("PUT", "/api/admin/shifts", owner, map[string]any{"employee_id": id, "date": day, "start": "10:00", "end": "19:00", "holiday": true})
	att, err := e.st.FindAttendance(ctx, id, day)
	if err != nil || att == nil {
		t.Fatal(att, err)
	}
	if code, j := e.do("POST", "/api/admin/attendance/"+itoa(att.ID)+"/approve", owner, map[string]any{"start": "10:00", "end": "20:00"}); code != 200 || j["ok"] != true {
		t.Fatalf("approve: %d %v", code, j)
	}
	list = e.doList("GET", "/api/admin/shifts?from="+day+"&to="+day, owner)
	if list[0]["holiday"] != true || list[0]["end_time"] != "20:00" {
		t.Fatalf("after approve: %v", list)
	}
}
