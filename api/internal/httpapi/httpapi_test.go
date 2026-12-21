package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lib/pq"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		err      error
		status   int
		msg      string
		internal bool
	}{
		{&pq.Error{Code: "P0001", Message: "ไม่พบพนักงาน"}, 400, "ไม่พบพนักงาน", false},
		{&pq.Error{Code: "23514", Message: "check constraint"}, 400, msgInvalid, false},
		{&pq.Error{Code: "23503", Message: "fk"}, 400, msgInvalid, false},
		{&pq.Error{Code: "23505", Message: "unique"}, 400, msgInvalid, false},
		{&pq.Error{Code: "22P02", Message: "invalid input syntax"}, 400, msgInvalid, false},
		{&pq.Error{Code: "42501", Message: "permission denied"}, 500, msgInternal, true},
		{fmt.Errorf("wrapped: %w", &pq.Error{Code: "P0001", Message: "x"}), 400, "x", false},
		{errBadBody, 400, msgInvalid, false},
		{errors.New("connection reset"), 500, msgInternal, true},
	}
	for _, c := range cases {
		status, msg, internal := classify(c.err)
		if status != c.status || msg != c.msg || internal != c.internal {
			t.Errorf("classify(%v) = %d %q %v, want %d %q %v", c.err, status, msg, internal, c.status, c.msg, c.internal)
		}
	}
}

func TestParsers(t *testing.T) {
	for _, ok := range []string{"2026-12-21", "2024-02-29"} {
		if _, err := parseDate(ok); err != nil {
			t.Errorf("parseDate(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "2026-13-01", "2026-02-30", "21/12/2026", "2026-12-21T10:00"} {
		if _, err := parseDate(bad); err == nil {
			t.Errorf("parseDate(%q) accepted", bad)
		}
	}
	for _, ok := range []string{"00:00", "10:05", "23:59", "10:05:30"} {
		if _, err := parseTime(ok); err != nil {
			t.Errorf("parseTime(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "24:00", "10:60", "1005", "xx"} {
		if _, err := parseTime(bad); err == nil {
			t.Errorf("parseTime(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{"2026-11-15": "2026-11-01", "2026-11": "2026-11-01"} {
		if got, err := parseMonth(in); err != nil || got != want {
			t.Errorf("parseMonth(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := parseMonth("2026"); err == nil {
		t.Error("parseMonth(2026) accepted")
	}
}

func TestConstantTimeEqual(t *testing.T) {
	if !constantTimeEqual("abc", "abc") || constantTimeEqual("abc", "abd") || constantTimeEqual("abc", "abcd") || constantTimeEqual("", "x") {
		t.Fatal("constantTimeEqual wrong")
	}
}

func TestBearer(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if bearer(r) != "" {
		t.Error("empty header must give empty token")
	}
	r.Header.Set("Authorization", "Bearer  abc123 ")
	if bearer(r) != "abc123" {
		t.Errorf("got %q", bearer(r))
	}
	r.Header.Set("Authorization", "Basic abc")
	if bearer(r) != "" {
		t.Error("non-bearer scheme accepted")
	}
}

func TestCORS(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	run := func(s *Server, method, origin string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/x", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		s.cors(next).ServeHTTP(rec, req)
		return rec
	}
	any, _ := New2(nil)
	if rec := run(any, "GET", "https://a.example"); rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("default must allow any origin")
	}
	if rec := run(any, "OPTIONS", "https://a.example"); rec.Code != 204 || !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Errorf("preflight: %d %v", rec.Code, rec.Header())
	}
	fixed, _ := New2([]string{"https://a.example/", " https://b.example"})
	if rec := run(fixed, "GET", "https://a.example"); rec.Header().Get("Access-Control-Allow-Origin") != "https://a.example" {
		t.Error("listed origin must be echoed (trailing slash in config tolerated)")
	}
	if rec := run(fixed, "GET", "https://evil.example"); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("unlisted origin must not get CORS headers")
	}
	if rec := run(fixed, "GET", ""); rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Code != 200 {
		t.Error("same-origin/no Origin request must pass untouched")
	}
}

// New2 builds a Server for middleware tests without a database.
func New2(origins []string) (*Server, error) {
	s := &Server{}
	for _, o := range origins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		s.origins = append(s.origins, o)
	}
	s.anyOrigin = len(s.origins) == 0
	return s, nil
}
