package httpapi

import (
	"context"
	"net/http"
	"time"
)

// emp wraps an employee handler: it always answers 200 with the JSON from the emp_* SQL function.
// A missing token is passed through as "" and the SQL answers {"ok":false,"error":"device_revoked"}.
func (s *Server) emp(h func(ctx context.Context, r *http.Request, token string) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		raw, err := h(ctx, r, bearer(r))
		if err != nil {
			s.fail(w, r, err, true)
			return
		}
		writeRaw(w, 200, raw)
	}
}

func (s *Server) empActivate(ctx context.Context, r *http.Request, _ string) ([]byte, error) {
	var b struct {
		PIN       string `json:"pin"`
		UserAgent string `json:"user_agent"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	if b.UserAgent == "" {
		b.UserAgent = r.UserAgent()
	}
	return s.queryJSON(ctx, `select emp_activate($1, $2)`, b.PIN, b.UserAgent)
}

func (s *Server) empMe(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	return s.queryJSON(ctx, `select emp_me($1)`, token)
}

func (s *Server) empCheckIn(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	var b struct {
		Lat      *float64 `json:"lat"`
		Lng      *float64 `json:"lng"`
		Accuracy *float64 `json:"accuracy"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select emp_check_in($1, $2::float8, $3::float8, $4::float8)`, token, b.Lat, b.Lng, b.Accuracy)
}

func (s *Server) empForgot(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	var b struct {
		Date   string `json:"date"`
		Time   string `json:"time"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	d, err := parseDate(b.Date)
	if err != nil {
		return nil, err
	}
	t, err := parseTime(b.Time)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select emp_request_forgot($1, $2::date, $3::time, $4)`, token, d, t, b.Reason)
}

func (s *Server) empMonth(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	var month any // nil = current month
	if v := r.URL.Query().Get("month"); v != "" {
		m, err := parseMonth(v)
		if err != nil {
			return nil, err
		}
		month = m
	}
	return s.queryJSON(ctx, `select emp_month($1, $2::date)`, token, month)
}

func (s *Server) empPush(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	var b struct {
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select emp_save_push($1, $2, $3, $4)`, token, b.Endpoint, b.P256dh, b.Auth)
}

func (s *Server) empPushTest(ctx context.Context, r *http.Request, token string) ([]byte, error) {
	return s.queryJSON(ctx, `select emp_test_push($1)`, token)
}
