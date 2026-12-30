package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yoguruto/api/internal/auth"
	"yoguruto/api/internal/store"
)

func (e *env) doList(method, path, token string) []map[string]any {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return out
}

func TestMessages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, err := e.st.SaveEmployee(ctx, store.Employee{Name: "Somchai", EmpType: "part_time", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPin(ctx, id, auth.HashPIN("123456")); err != nil {
		t.Fatal(err)
	}
	_, j := e.do("POST", "/api/employee/activate", "", map[string]string{"pin": "123456"})
	tok, _ := j["token"].(string)
	hash, _ := auth.HashPassword("secret-pass-1")
	if _, err := e.st.CreateOwnerIfNone(ctx, "boss@example.com", hash); err != nil {
		t.Fatal(err)
	}
	_, j = e.do("POST", "/api/admin/login", "", map[string]string{"email": "boss@example.com", "password": "secret-pass-1"})
	own, _ := j["token"].(string)

	if _, j := e.do("POST", "/api/employee/messages", tok, map[string]any{"body": "   "}); j["ok"] != false {
		t.Fatalf("empty body accepted: %v", j)
	}
	if _, j := e.do("POST", "/api/employee/messages", tok, map[string]any{"body": "พี่ A ดุใส่หนู"}); j["ok"] != true {
		t.Fatalf("send named: %v", j)
	}
	if _, j := e.do("POST", "/api/employee/messages", tok, map[string]any{"body": "เรื่องลับ", "anonymous": true}); j["ok"] != true || j["anonymous"] != true {
		t.Fatalf("send anonymous: %v", j)
	}

	// owner: both, unread, anonymous one has no sender and a day-only time
	if _, st := e.do("GET", "/api/admin/status", own, nil); st["unread_messages"] != float64(2) {
		t.Fatalf("unread: %v", st["unread_messages"])
	}
	list := e.doList("GET", "/api/admin/messages", own)
	if len(list) != 2 {
		t.Fatalf("owner list: %v", list)
	}
	var named, anon map[string]any
	for _, m := range list {
		if m["anonymous"] == true {
			anon = m
		} else {
			named = m
		}
	}
	if anon["employee_id"] != nil || anon["name"] != nil || anon["can_reply"] != false || anon["date_only"] != true {
		t.Fatalf("anonymous leaks sender: %v", anon)
	}
	if ca, _ := anon["created_at"].(string); len(ca) < 19 || ca[11:19] != "00:00:00" {
		t.Fatalf("anonymous time not truncated to the day: %v", anon["created_at"])
	}
	if named["name"] != "Somchai" || named["can_reply"] != true || named["read_at"] != nil {
		t.Fatalf("named: %v", named)
	}
	var cnt int
	if err := e.db.QueryRowContext(ctx, `select count(*) from messages where anonymous and employee_id is not null`).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("anonymous rows linked to employee: %d %v", cnt, err)
	}

	// employee sees only the named one
	_, j = e.do("GET", "/api/employee/messages", tok, nil)
	if msgs, _ := j["messages"].([]any); len(msgs) != 1 {
		t.Fatalf("employee list: %v", j)
	}

	nid := itoa(int(named["id"].(float64)))
	aid := itoa(int(anon["id"].(float64)))
	if code, _ := e.do("POST", "/api/admin/messages/"+aid+"/reply", own, map[string]string{"reply": "x"}); code != 400 {
		t.Fatalf("reply to anonymous: %d", code)
	}
	if code, j := e.do("POST", "/api/admin/messages/"+aid+"/read", own, map[string]any{}); code != 200 || j["ok"] != true {
		t.Fatalf("read: %d %v", code, j)
	}
	if code, j := e.do("POST", "/api/admin/messages/"+nid+"/reply", own, map[string]string{"reply": "ขอบคุณที่เล่า เดี๋ยวพี่คุยให้"}); code != 200 || j["ok"] != true {
		t.Fatalf("reply: %d %v", code, j)
	}
	if _, st := e.do("GET", "/api/admin/status", own, nil); st["unread_messages"] != float64(0) {
		t.Fatalf("unread after read+reply: %v", st["unread_messages"])
	}
	// push queued for the sender
	if err := e.db.QueryRowContext(ctx, `select count(*) from notifications where employee_id = $1 and kind = 'message' and work_date is null`, id).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("reply push: %d %v", cnt, err)
	}
	// employee: badge, then list marks seen
	if _, me := e.do("GET", "/api/employee/me", tok, nil); me["unseen_replies"] != float64(1) {
		t.Fatalf("unseen: %v", me["unseen_replies"])
	}
	_, j = e.do("GET", "/api/employee/messages", tok, nil)
	m0 := j["messages"].([]any)[0].(map[string]any)
	if m0["reply"] != "ขอบคุณที่เล่า เดี๋ยวพี่คุยให้" || m0["new_reply"] != true {
		t.Fatalf("employee reply: %v", m0)
	}
	if _, me := e.do("GET", "/api/employee/me", tok, nil); me["unseen_replies"] != float64(0) {
		t.Fatalf("unseen after list: %v", me["unseen_replies"])
	}

	// rate limit: 10 per device per day (2 sent above)
	for i := 0; i < 8; i++ {
		if _, j := e.do("POST", "/api/employee/messages", tok, map[string]any{"body": "x", "anonymous": i%2 == 0}); j["ok"] != true {
			t.Fatalf("send %d: %v", i, j)
		}
	}
	if _, j := e.do("POST", "/api/employee/messages", tok, map[string]any{"body": "x"}); j["ok"] != false {
		t.Fatalf("rate limit: %v", j)
	}
}
