package httpapi_test

import (
	"context"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/schedule"
	"yoguruto/api/internal/store"
)

// Staff see today and the next 2 days: who works (names, times, branch; themselves flagged; inactive staff
// hidden) only on days they work themselves, and their own day off.
func TestTeamInMe(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	nick := func(s string) *string { return &s }
	joe, _ := e.st.SaveEmployee(ctx, store.Employee{Name: "Joe Smith", Nickname: nick("โจ"), EmpType: "part_time", HourlyRate: 50, Active: true})
	bee, _ := e.st.SaveEmployee(ctx, store.Employee{Name: "Bee Jones", EmpType: "part_time", HourlyRate: 50, Active: true})
	gone, _ := e.st.SaveEmployee(ctx, store.Employee{Name: "Gone", EmpType: "part_time", HourlyRate: 50, Active: true})
	if err := e.st.SetPin(ctx, joe, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	token, _ := j["token"].(string)

	today := schedule.Today(time.Now())
	d := func(n int) string { return schedule.FormatDate(schedule.AddDays(today, n)) }
	for _, sh := range []store.Shift{
		{EmployeeID: joe, WorkDate: d(0), StartTime: "10:00:00", EndTime: "19:00:00"},
		{EmployeeID: bee, WorkDate: d(0), StartTime: "08:00:00", EndTime: "16:00:00"},
		{EmployeeID: joe, WorkDate: d(1), StartTime: "13:00:00", EndTime: "21:00:00"},
		{EmployeeID: bee, WorkDate: d(1), StartTime: "12:00:00", EndTime: "20:00:00"},
		{EmployeeID: gone, WorkDate: d(1), StartTime: "09:00:00", EndTime: "17:00:00"},
		{EmployeeID: bee, WorkDate: d(2), StartTime: "12:00:00", EndTime: "20:00:00"}, // day after tomorrow: not shown
	} {
		if err := e.st.SaveShift(ctx, sh); err != nil {
			t.Fatal(err)
		}
	}
	g, err := e.st.GetEmployee(ctx, gone)
	if err != nil {
		t.Fatal(err)
	}
	g.Active = false
	if _, err := e.st.SaveEmployee(ctx, g); err != nil {
		t.Fatal(err)
	}

	// days[n] for today, tomorrow, day after; team is null unless Joe works that day
	days := func() []map[string]any {
		t.Helper()
		_, me := e.do("GET", "/api/employee/me", token, nil)
		raw, _ := me["days"].([]any)
		if len(raw) != 3 {
			t.Fatalf("days: %v", me["days"])
		}
		out := make([]map[string]any, 3)
		for n, x := range raw {
			out[n] = x.(map[string]any)
			if out[n]["date"] != d(n) {
				t.Fatalf("day %d date: %v", n, out[n])
			}
		}
		return out
	}
	rows := func(day map[string]any) []any { r, _ := day["team"].([]any); return r }

	ds := days()
	td, tm := rows(ds[0]), rows(ds[1])
	if len(td) != 2 || len(tm) != 2 || ds[2]["team"] != nil {
		t.Fatalf("team: %v", ds)
	}
	first, second := td[0].(map[string]any), td[1].(map[string]any)
	// ordered by start: Bee 08:00 (no nickname -> name), then Joe 10:00 (nickname, me)
	if first["name"] != "Bee Jones" || first["start_time"] != "08:00" || first["me"] != false ||
		second["name"] != "โจ" || second["end_time"] != "19:00" || second["me"] != true {
		t.Fatalf("today: %v", td)
	}
	if x := tm[0].(map[string]any); x["name"] != "Bee Jones" || x["start_time"] != "12:00" {
		t.Fatalf("tomorrow: %v", tm)
	}
	for _, k := range []string{"pay", "hourly_rate", "check_in_at", "status"} {
		if _, ok := first[k]; ok {
			t.Fatalf("team row leaks %q: %v", k, first)
		}
	}

	// Joe works the day after tomorrow too: that day shows, with Bee
	if err := e.st.SaveShift(ctx, store.Shift{EmployeeID: joe, WorkDate: d(2), StartTime: "09:00:00", EndTime: "17:00:00"}); err != nil {
		t.Fatal(err)
	}
	if ds = days(); len(rows(ds[2])) != 2 {
		t.Fatalf("day after tomorrow: %v", ds[2])
	}
	// a shift 3 days out is never sent
	if err := e.st.SaveShift(ctx, store.Shift{EmployeeID: joe, WorkDate: d(3), StartTime: "09:00:00", EndTime: "17:00:00"}); err != nil {
		t.Fatal(err)
	}

	// Joe's shift tomorrow is removed: tomorrow is hidden, coworkers included
	if code, j := e.do("DELETE", "/api/admin/shifts?employee_id="+itoa(joe)+"&date="+d(1), e.ownerToken(t), nil); code != 200 || j["ok"] != true {
		t.Fatalf("delete shift: %d %v", code, j)
	}
	if ds = days(); ds[1]["team"] != nil || len(rows(ds[0])) != 2 {
		t.Fatalf("no shift tomorrow must hide it: %v", ds)
	}

	// my own leave is returned per day; a coworker's is not
	for n := range ds {
		if ds[n]["leave"] != nil {
			t.Fatalf("no leave yet: %v", ds)
		}
	}
	for _, l := range []store.Leave{
		{EmployeeID: joe, WorkDate: d(0), Kind: "sick"}, // replaces today's shift
		{EmployeeID: joe, WorkDate: d(1), Kind: "other", Note: nick("งานบวช")},
		{EmployeeID: bee, WorkDate: d(1), Kind: "vacation"},
		{EmployeeID: joe, WorkDate: d(3), Kind: "weekly"}, // 3 days out: not shown
	} {
		if err := e.st.SaveLeave(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	ds = days()
	lt, _ := ds[0]["leave"].(map[string]any)
	lm, _ := ds[1]["leave"].(map[string]any)
	if lt["kind"] != "sick" || ds[0]["team"] != nil || lm["kind"] != "other" || lm["note"] != "งานบวช" ||
		ds[2]["leave"] != nil || len(rows(ds[2])) != 2 {
		t.Fatalf("my leave: %v", ds)
	}
}
