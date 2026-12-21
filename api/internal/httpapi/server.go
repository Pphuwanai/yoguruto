// Package httpapi is the thin HTTP layer in front of the SQL functions in supabase/setup.sql.
// All business logic and all JSON shapes come from Postgres; Go only authenticates,
// parses input, calls the function and streams the JSON back.
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const maxBody = 64 << 10 // 64 KB

// Config configures the server.
type Config struct {
	DB               *sql.DB
	Log              *slog.Logger
	AllowedOrigins   []string // empty or "*" = any origin
	PublicURL        string   // public base URL of this API (JWT "sub" for web push)
	AllowPrivatePush bool     // tests only: allow push endpoints on loopback/private addresses
}

// Server holds dependencies of all handlers.
type Server struct {
	db        *sql.DB
	log       *slog.Logger
	origins   []string
	anyOrigin bool
	publicURL string
	pushHTTP  pushClient

	secretMu      sync.Mutex
	cronSecret    string
	secretChecked time.Time
}

// New creates the server and loads the cron secret from the database.
func New(cfg Config) (*Server, error) {
	s := &Server{db: cfg.DB, log: cfg.Log, publicURL: cfg.PublicURL}
	if s.log == nil {
		s.log = slog.Default()
	}
	for _, o := range cfg.AllowedOrigins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o == "" {
			continue
		}
		if o == "*" {
			s.anyOrigin = true
		}
		s.origins = append(s.origins, o)
	}
	if len(s.origins) == 0 {
		s.anyOrigin = true
	}
	s.pushHTTP = newPushClient(cfg.AllowPrivatePush)
	if err := s.refreshCronSecret(context.Background()); err != nil {
		return nil, fmt.Errorf("load cron secret: %w", err)
	}
	return s, nil
}

func (s *Server) refreshCronSecret(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var secret string
	if err := s.db.QueryRowContext(ctx, `select cron_secret from app_secrets where id = 1`).Scan(&secret); err != nil {
		return err
	}
	s.secretMu.Lock()
	s.cronSecret, s.secretChecked = secret, time.Now()
	s.secretMu.Unlock()
	return nil
}

// Handler returns the full HTTP handler (routes + middleware).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/vapid-public-key", s.public(`select json_build_object('key', get_vapid_public_key())`))

	// employee (device token)
	mux.HandleFunc("POST /api/employee/activate", s.emp(s.empActivate))
	mux.HandleFunc("GET /api/employee/me", s.emp(s.empMe))
	mux.HandleFunc("POST /api/employee/check-in", s.emp(s.empCheckIn))
	mux.HandleFunc("POST /api/employee/forgot", s.emp(s.empForgot))
	mux.HandleFunc("GET /api/employee/month", s.emp(s.empMonth))
	mux.HandleFunc("POST /api/employee/push", s.emp(s.empPush))
	mux.HandleFunc("POST /api/employee/push/test", s.emp(s.empPushTest))

	// owner (session token)
	mux.HandleFunc("POST /api/admin/login", s.adminLogin)
	mux.HandleFunc("POST /api/admin/logout", s.admin(s.adminLogout))
	mux.HandleFunc("GET /api/admin/me", s.admin(s.adminMe))
	mux.HandleFunc("POST /api/admin/password", s.admin(s.adminPassword))
	mux.HandleFunc("GET /api/admin/status", s.admin(s.adminStatus))
	mux.HandleFunc("GET /api/admin/day", s.admin(s.adminDay))
	mux.HandleFunc("GET /api/admin/shifts", s.admin(s.adminShifts))
	mux.HandleFunc("PUT /api/admin/shifts", s.admin(s.adminSaveShift))
	mux.HandleFunc("DELETE /api/admin/shifts", s.admin(s.adminDeleteShift))
	mux.HandleFunc("POST /api/admin/shifts/copy-week", s.admin(s.adminCopyWeek))
	mux.HandleFunc("GET /api/admin/pending", s.admin(s.adminPending))
	mux.HandleFunc("POST /api/admin/attendance/{id}/approve", s.admin(s.adminApprove))
	mux.HandleFunc("POST /api/admin/attendance/{id}/reject", s.admin(s.adminReject))
	mux.HandleFunc("DELETE /api/admin/attendance/{id}", s.admin(s.adminDeleteAttendance))
	mux.HandleFunc("PUT /api/admin/attendance", s.admin(s.adminSetCheckin))
	mux.HandleFunc("POST /api/admin/requests/{id}/decide", s.admin(s.adminDecide))
	mux.HandleFunc("GET /api/admin/month/summary", s.admin(s.adminMonthSummary))
	mux.HandleFunc("GET /api/admin/month/detail", s.admin(s.adminMonthDetail))
	mux.HandleFunc("GET /api/admin/employees", s.admin(s.adminListEmployees))
	mux.HandleFunc("POST /api/admin/employees", s.admin(s.adminSaveEmployee))
	mux.HandleFunc("POST /api/admin/employees/{id}/pin", s.admin(s.adminIssuePin))
	mux.HandleFunc("POST /api/admin/employees/{id}/revoke", s.admin(s.adminRevoke))
	mux.HandleFunc("GET /api/admin/branches", s.admin(s.adminListBranches))
	mux.HandleFunc("POST /api/admin/branches", s.admin(s.adminSaveBranch))
	mux.HandleFunc("GET /api/admin/settings", s.admin(s.adminGetSettings))
	mux.HandleFunc("PUT /api/admin/settings", s.admin(s.adminSaveSettings))

	// internal (pg_cron via pg_net)
	mux.HandleFunc("POST /internal/tick", s.tick)

	return s.recoverer(s.logRequests(s.cors(s.limitBody(mux))))
}

// ---------------------------------------------------------------- middleware

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.log.Error("panic", "path", r.URL.Path, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
				writeJSON(w, 500, map[string]any{"error": msgInternal})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// logRequests logs one structured line per request. It never logs headers, query strings or bodies
// (they carry tokens and PINs).
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" && rec.status == 200 {
			return
		}
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"ms", time.Since(start).Milliseconds())
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := s.anyOrigin
			if !allowed {
				for _, o := range s.origins {
					if strings.EqualFold(o, origin) {
						allowed = true
						break
					}
				}
			}
			if allowed {
				h := w.Header()
				if s.anyOrigin {
					h.Set("Access-Control-Allow-Origin", "*")
				} else {
					h.Set("Access-Control-Allow-Origin", origin)
					h.Add("Vary", "Origin")
				}
			}
		}
		if r.Method == http.MethodOptions {
			h := w.Header()
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- helpers

func writeRaw(w http.ResponseWriter, status int, raw []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if len(raw) == 0 {
		raw = []byte("null")
	}
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b, status = []byte(`{"error":"`+msgInternal+`"}`), 500
	}
	writeRaw(w, status, b)
}

// queryJSON runs a query returning a single json column and returns its raw bytes.
func (s *Server) queryJSON(ctx context.Context, query string, args ...any) ([]byte, error) {
	var raw []byte
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Server) exec(ctx context.Context, query string, args ...any) error {
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

var okJSON = []byte(`{"ok":true}`)

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return errBadBody
	}
	return nil
}

// rawObject reads a JSON object body and returns it verbatim (it is passed to SQL as jsonb).
func rawObject(r *http.Request) (string, error) {
	var m map[string]json.RawMessage
	b, err := io.ReadAll(r.Body)
	if err != nil || json.Unmarshal(b, &m) != nil || m == nil {
		return "", errBadBody
	}
	return string(b), nil
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var one int
	if err := s.db.QueryRowContext(ctx, `select 1`).Scan(&one); err != nil {
		s.log.Error("healthz: db unreachable", "err", err.Error())
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
		return
	}
	writeRaw(w, 200, okJSON)
}

// public serves a fixed no-argument query.
func (s *Server) public(query string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		raw, err := s.queryJSON(ctx, query)
		if err != nil {
			s.fail(w, r, err, false)
			return
		}
		writeRaw(w, 200, raw)
	}
}

// fail writes the error response. emp selects the employee envelope ({ok:false,error}).
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error, emp bool) {
	status, msg, internal := classify(err)
	if internal {
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err.Error())
	}
	if emp {
		writeJSON(w, status, map[string]any{"ok": false, "error": msg})
		return
	}
	writeJSON(w, status, map[string]any{"error": msg})
}

// constantTimeEqual compares two secrets without leaking their length or content through timing.
func constantTimeEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}
