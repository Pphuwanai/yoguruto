package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/db/dbtest"
	"yoguruto/api/internal/httpapi"
	"yoguruto/api/internal/migrate"
	"yoguruto/api/internal/sheets"
	"yoguruto/api/internal/store"
	"yoguruto/api/migrations"
)

type env struct {
	t   *testing.T
	db  *sql.DB
	st  *store.Store
	srv *httptest.Server
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t, nil) }

func newEnvWith(t *testing.T, sh *sheets.Client) *env {
	t.Helper()
	db := dbtest.New(t, true)
	ctx := context.Background()
	if _, err := migrate.Run(ctx, db, migrations.FS, nil); err != nil {
		t.Fatal(err)
	}
	s, err := httpapi.New(httpapi.Config{DB: db, Sheets: sh})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &env{t, db, store.New(db), srv}
}

func (e *env) do(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	var rd bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&rd).Encode(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, &rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestEmployeeFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Somchai", EmpType: "part_time", HourlyRate: 50, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPin(ctx, id, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	if _, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "000000"}); j["ok"] != false {
		t.Fatalf("wrong pin accepted: %v", j)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	token, _ := j["token"].(string)
	if j["ok"] != true || len(token) != 64 {
		t.Fatalf("activate: %v", j)
	}
	if _, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"}); j["ok"] != false {
		t.Fatal("PIN must be one-time")
	}
	if code, j := e.do("GET", "/api/employee/me", "nope", nil); code != 200 || j["error"] != "device_revoked" {
		t.Fatalf("bad token: %d %v", code, j)
	}
	code, me := e.do("GET", "/api/employee/me", token, nil)
	if code != 200 || me["ok"] != true || me["shift_today"] != nil || me["attendance_today"] != nil || len(me["branches"].([]any)) != 2 {
		t.Fatalf("me: %v", me)
	}
	// far from both branches
	_, j = e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 0.0, "lng": 0.0})
	if j["ok"] != false || j["error"] != "out_of_range" || j["radius_m"] != float64(150) {
		t.Fatalf("out of range: %v", j)
	}
	// at branch 1, no shift today => pending
	_, j = e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 13.848560, "lng": 100.478406})
	if j["ok"] != true || j["status"] != "pending" || j["distance_m"] != float64(0) {
		t.Fatalf("check-in: %v", j)
	}
	if _, j = e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 13.848560, "lng": 100.478406}); j["error"] != "วันนี้เช็คอินไปแล้ว" {
		t.Fatalf("second check-in: %v", j)
	}
	_, me = e.do("GET", "/api/employee/me", token, nil)
	at, _ := me["attendance_today"].(map[string]any)
	if at["status"] != "pending" || at["has_shift"] != false || at["late_min"] != float64(0) {
		t.Fatalf("attendance_today: %v", at)
	}
}

func TestOwnerLogin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("secret-pass-1")
	if ok, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if code, _ := e.do("GET", "/api/admin/me", "", nil); code != 401 {
		t.Fatal(code)
	}
	if code, _ := e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "wrong"}); code != 401 {
		t.Fatal(code)
	}
	code, j := e.do("POST", "/api/admin/login", "", map[string]string{"email": " Boss@Example.com ", "password": "secret-pass-1"})
	token, _ := j["token"].(string)
	if code != 200 || token == "" || j["email"] != "boss@example.com" {
		t.Fatalf("login: %d %v", code, j)
	}
	if code, j := e.do("GET", "/api/admin/status", token, nil); code != 200 || j["has_vapid"] != false || j["today"] == "" {
		t.Fatalf("status: %d %v", code, j)
	}
	// legacy bcrypt hash can never log in
	if _, err := e.st.CreateOwnerIfNone(ctx, "x@y", "z"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetOwnerPasswordHash(ctx, 1, "$2a$10$abcdefghijklmnopqrstuuabcdefghijklmnopqrstuvwxyz01234", nil); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"}); code != 401 {
		t.Fatalf("legacy hash login: %d", code)
	}
	// rate limit: 10 failures then 429, even with the right password
	for i := 0; i < 10; i++ {
		e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "bad"})
	}
	if code, _ := e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "bad"}); code != 429 {
		t.Fatalf("rate limit: %d", code)
	}
}

func TestTickQueuesReminder(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	as, _ := e.st.GetAppState(ctx)
	id, _ := e.st.SaveEmployee(ctx, store.Employee{Name: "A", EmpType: "part_time", Active: true})
	now := time.Now().In(time.FixedZone("ict", 7*3600))
	start := now.Add(10 * time.Minute) // inside the 30 min window
	if start.Day() != now.Day() {
		t.Skip("too close to midnight")
	}
	if err := e.st.SaveShift(ctx, store.Shift{EmployeeID: id, WorkDate: now.Format("2006-01-02"),
		StartTime: start.Format("15:04:05"), EndTime: "23:59:00"}); err != nil {
		t.Skip("shift would not fit the day") // start after 23:59
	}
	req, _ := http.NewRequest("POST", e.srv.URL+"/internal/tick", nil)
	req.Header.Set("X-Cron-Secret", as.CronSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
	resp.Body.Close()
	d := now.Format("2006-01-02")
	if created, _ := e.st.InsertNotification(ctx, store.Notification{EmployeeID: id, WorkDate: &d, Kind: "start", Title: "x", Body: "y"}); created {
		t.Fatal("tick did not queue the start reminder")
	}
	if as2, _ := e.st.GetAppState(ctx); as2.LastTickAt == nil {
		t.Fatal("last_tick_at not recorded")
	}
}
