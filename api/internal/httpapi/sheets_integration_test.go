package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/sheets"
	"yoguruto/api/internal/store"
)

func TestSheetExport(t *testing.T) {
	var mu sync.Mutex
	var rows []sheets.Row
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Secret string     `json:"secret"`
			Row    sheets.Row `json:"row"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Secret != "s3" {
			_, _ = w.Write([]byte(`{"ok":false,"error":"bad secret"}`))
			return
		}
		mu.Lock()
		rows = append(rows, b.Row)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer hook.Close()
	sc := sheets.New(hook.URL, "s3", nil)
	e := newEnvWith(t, sc)
	ctx := context.Background()

	nick := "ชาย"
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Somchai", Nickname: &nick, EmpType: "part_time", HourlyRate: 50, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPin(ctx, id, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	token, _ := j["token"].(string)

	// failed check-in: no row
	e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 0.0, "lng": 0.0})
	// check-in at branch 1 without a shift => pending
	if _, j = e.do("POST", "/api/employee/check-in", token, map[string]any{"lat": 13.848560, "lng": 100.478406}); j["ok"] != true {
		t.Fatalf("check-in: %v", j)
	}
	sc.Wait()

	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j = e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	owner, _ := j["token"].(string)
	_, me := e.do("GET", "/api/employee/me", token, nil)
	date, _ := me["today"].(string)
	att, err := e.st.FindAttendance(ctx, id, date)
	if err != nil || att == nil {
		t.Fatalf("attendance: %v %v", att, err)
	}
	if code, j := e.do("POST", "/api/admin/attendance/"+itoa(att.ID)+"/approve", owner, map[string]any{"start": "10:00", "end": "18:00"}); code != 200 || j["ok"] != true {
		t.Fatalf("approve: %d %v", code, j)
	}
	sc.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	in, ap := rows[0], rows[1]
	if in.Event != "check_in" || in.EventLabel != "เช็คอิน" || in.Name != "Somchai" || in.Nickname != "ชาย" || in.WorkDate != date ||
		in.Status != "รออนุมัติ" || in.Branch == "" || len(in.CheckIn) != 5 || in.DistanceM != "0" || in.Source != "gps" || in.ShiftStart != "" {
		t.Fatalf("check-in row: %+v", in)
	}
	if ap.Event != "approve" || ap.Status != "ผ่าน" || ap.ShiftStart != "10:00" || ap.ShiftEnd != "18:00" || ap.CheckIn != in.CheckIn || ap.Branch != in.Branch {
		t.Fatalf("approve row: %+v", ap)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
