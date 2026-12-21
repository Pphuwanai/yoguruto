package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// owner is the authenticated shop owner of a request.
type owner struct {
	ID    int
	Email string
	Token string
}

type ownerHandler func(ctx context.Context, r *http.Request, o *owner) ([]byte, error)

var unauthorized = map[string]any{"error": "unauthorized"}

// authOwner resolves the Bearer session token through owner_session() (slides the expiry).
func (s *Server) authOwner(ctx context.Context, r *http.Request) (*owner, error) {
	token := bearer(r)
	if token == "" || len(token) > 200 {
		return nil, nil
	}
	raw, err := s.queryJSON(ctx, `select owner_session($1)`, token)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var v struct {
		OwnerID int    `json:"owner_id"`
		Email   string `json:"email"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return &owner{ID: v.OwnerID, Email: v.Email, Token: token}, nil
}

// admin wraps an owner handler with session authentication and error mapping.
func (s *Server) admin(h ownerHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		o, err := s.authOwner(ctx, r)
		if err != nil {
			s.fail(w, r, err, false)
			return
		}
		if o == nil {
			writeJSON(w, http.StatusUnauthorized, unauthorized)
			return
		}
		raw, err := h(ctx, r, o)
		if err != nil {
			s.fail(w, r, err, false)
			return
		}
		writeRaw(w, 200, raw)
	}
}

// ---------------------------------------------------------------- session

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err, false)
		return
	}
	raw, err := s.queryJSON(ctx, `select owner_login($1, $2)`, b.Email, b.Password)
	if err != nil {
		s.fail(w, r, err, false)
		return
	}
	var res struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
		Email string `json:"email"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		s.fail(w, r, err, false)
		return
	}
	switch {
	case res.OK:
		writeJSON(w, 200, map[string]any{"token": res.Token, "email": res.Email})
	case res.Error == "rate_limited":
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "ลองผิดหลายครั้งเกินไป กรุณารอ 15 นาที"})
	default:
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "อีเมลหรือรหัสผ่านไม่ถูกต้อง"})
	}
}

func (s *Server) adminLogout(ctx context.Context, r *http.Request, o *owner) ([]byte, error) {
	if err := s.exec(ctx, `select owner_logout($1)`, o.Token); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminMe(_ context.Context, _ *http.Request, o *owner) ([]byte, error) {
	return json.Marshal(map[string]any{"email": o.Email})
}

func (s *Server) adminPassword(ctx context.Context, r *http.Request, o *owner) ([]byte, error) {
	var b struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	raw, err := s.queryJSON(ctx, `select owner_set_password($1::int, $2, $3, $4)`, o.ID, b.Current, b.New, o.Token)
	if err != nil {
		return nil, err
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, &apiError{Status: 400, Msg: res.Error}
	}
	return okJSON, nil
}

// ---------------------------------------------------------------- reads

func (s *Server) adminStatus(ctx context.Context, _ *http.Request, _ *owner) ([]byte, error) {
	return s.queryJSON(ctx, `select admin_status()`)
}

func (s *Server) adminDay(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	d, err := queryDate(r, "date", today())
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select coalesce(json_agg(t), '[]'::json) from admin_day($1::date) t`, d)
}

func (s *Server) adminShifts(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	from, err := queryDate(r, "from", "")
	if err != nil {
		return nil, err
	}
	to, err := queryDate(r, "to", "")
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select admin_shifts($1::date, $2::date)`, from, to)
}

func (s *Server) adminPending(ctx context.Context, _ *http.Request, _ *owner) ([]byte, error) {
	return s.queryJSON(ctx, `select admin_pending()`)
}

func monthQuery(r *http.Request) (string, error) {
	v := r.URL.Query().Get("month")
	if v == "" {
		v = today()
	}
	return parseMonth(v)
}

func (s *Server) adminMonthSummary(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	m, err := monthQuery(r)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select coalesce(json_agg(t), '[]'::json) from admin_month_summary($1::date) t`, m)
}

func (s *Server) adminMonthDetail(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	m, err := monthQuery(r)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select coalesce(json_agg(t), '[]'::json) from admin_month_detail($1::date) t`, m)
}

func (s *Server) adminListEmployees(ctx context.Context, _ *http.Request, _ *owner) ([]byte, error) {
	return s.queryJSON(ctx, `select admin_list_employees()`)
}

func (s *Server) adminListBranches(ctx context.Context, _ *http.Request, _ *owner) ([]byte, error) {
	return s.queryJSON(ctx, `select admin_list_branches()`)
}

func (s *Server) adminGetSettings(ctx context.Context, _ *http.Request, _ *owner) ([]byte, error) {
	return s.queryJSON(ctx, `select admin_get_settings()`)
}

// ---------------------------------------------------------------- shifts

type shiftBody struct {
	EmployeeID int    `json:"employee_id"`
	Date       string `json:"date"`
	Start      string `json:"start"`
	End        string `json:"end"`
	BranchID   *int   `json:"branch_id"`
}

func (s *Server) adminSaveShift(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	var b shiftBody
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	d, err := parseDate(b.Date)
	if err != nil {
		return nil, err
	}
	st, err := parseTime(b.Start)
	if err != nil {
		return nil, err
	}
	en, err := parseTime(b.End)
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_save_shift($1::int, $2::date, $3::time, $4::time, $5::int)`,
		b.EmployeeID, d, st, en, b.BranchID); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminDeleteShift(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := queryInt(r, "employee_id")
	if err != nil {
		return nil, err
	}
	d, err := queryDate(r, "date", "")
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_delete_shift($1::int, $2::date)`, id, d); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminCopyWeek(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	var b struct {
		Src string `json:"src_monday"`
		Dst string `json:"dst_monday"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	src, err := parseDate(b.Src)
	if err != nil {
		return nil, err
	}
	dst, err := parseDate(b.Dst)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select json_build_object('count', admin_copy_week($1::date, $2::date))`, src, dst)
}

// ---------------------------------------------------------------- attendance / requests

func (s *Server) adminApprove(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	var b struct {
		Start    string `json:"start"`
		End      string `json:"end"`
		BranchID *int   `json:"branch_id"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	st, err := parseTime(b.Start)
	if err != nil {
		return nil, err
	}
	en, err := parseTime(b.End)
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_approve_attendance($1::int, $2::time, $3::time, $4::int)`, id, st, en, b.BranchID); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminReject(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_reject_attendance($1::int)`, id); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminDeleteAttendance(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_delete_attendance($1::int)`, id); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminSetCheckin(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	var b struct {
		EmployeeID int    `json:"employee_id"`
		Date       string `json:"date"`
		Time       string `json:"time"`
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
	if err := s.exec(ctx, `select admin_set_checkin($1::int, $2::date, $3::time)`, b.EmployeeID, d, t); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminDecide(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	var b struct {
		Approve  bool   `json:"approve"`
		Time     string `json:"time"`
		Start    string `json:"start"`
		End      string `json:"end"`
		BranchID *int   `json:"branch_id"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	t, err := optTime(b.Time)
	if err != nil {
		return nil, err
	}
	st, err := optTime(b.Start)
	if err != nil {
		return nil, err
	}
	en, err := optTime(b.End)
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_decide_request($1::int, $2::boolean, $3::time, $4::time, $5::time, $6::int)`,
		id, b.Approve, t, st, en, b.BranchID); err != nil {
		return nil, err
	}
	return okJSON, nil
}

// ---------------------------------------------------------------- employees / branches / settings

func (s *Server) adminSaveEmployee(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	body, err := rawObject(r)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select json_build_object('id', admin_save_employee($1::jsonb))`, body)
}

func (s *Server) adminIssuePin(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select json_build_object('pin', admin_issue_pin($1::int))`, id)
}

func (s *Server) adminRevoke(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	id, err := pathInt(r, "id")
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_revoke_device($1::int)`, id); err != nil {
		return nil, err
	}
	return okJSON, nil
}

func (s *Server) adminSaveBranch(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	body, err := rawObject(r)
	if err != nil {
		return nil, err
	}
	return s.queryJSON(ctx, `select json_build_object('id', admin_save_branch($1::jsonb))`, body)
}

func (s *Server) adminSaveSettings(ctx context.Context, r *http.Request, _ *owner) ([]byte, error) {
	body, err := rawObject(r)
	if err != nil {
		return nil, err
	}
	if err := s.exec(ctx, `select admin_save_settings($1::jsonb)`, body); err != nil {
		return nil, err
	}
	return okJSON, nil
}
