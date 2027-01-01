package httpapi

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"yoguruto/api/internal/store"
)

type jLeave struct {
	EmployeeID int     `json:"employee_id"`
	WorkDate   string  `json:"work_date"`
	Kind       string  `json:"kind"`
	Note       *string `json:"note"`
}

func leavesJSON(l []store.Leave) []jLeave {
	out := make([]jLeave, 0, len(l))
	for _, x := range l {
		out = append(out, jLeave{x.EmployeeID, x.WorkDate, x.Kind, x.Note})
	}
	return out
}

// GET /api/admin/leaves?from=&to=
func (s *Server) adminLeaves(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	from, err := queryDate(r, "from", "")
	if err != nil {
		return nil, err
	}
	to, err := queryDate(r, "to", "")
	if err != nil {
		return nil, err
	}
	l, err := s.st.ListLeaves(ctx, from, to, nil)
	if err != nil {
		return nil, err
	}
	return leavesJSON(l), nil
}

// PUT /api/admin/leaves {employee_id, date, kind, note}: records a day off and removes that day's shift.
// kind: weekly (default) | sick | vacation | other; other needs a note (the reason).
func (s *Server) adminSaveLeave(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	var b struct {
		EmployeeID int    `json:"employee_id"`
		Date       string `json:"date"`
		Kind       string `json:"kind"`
		Note       string `json:"note"`
	}
	if err := decode(r, &b); err != nil {
		return nil, err
	}
	d, err := parseDate(b.Date)
	if err != nil {
		return nil, err
	}
	var note *string
	if n := strings.TrimSpace(b.Note); n != "" {
		if utf8.RuneCountInString(n) > 200 {
			return nil, bad("หมายเหตุยาวเกิน 200 ตัวอักษร")
		}
		note = &n
	}
	if b.Kind == "" {
		b.Kind = "weekly"
	}
	if !store.LeaveKinds[b.Kind] {
		return nil, bad("ประเภทวันหยุดไม่ถูกต้อง")
	}
	if b.Kind == "other" && note == nil {
		return nil, bad("กรุณาระบุเหตุผลการลา")
	}
	if _, err := s.st.GetEmployee(ctx, b.EmployeeID); err != nil {
		return nil, bad("ไม่พบพนักงาน")
	}
	if err := s.st.SaveLeave(ctx, store.Leave{EmployeeID: b.EmployeeID, WorkDate: d, Kind: b.Kind, Note: note}); err != nil {
		return nil, err
	}
	return okObj, nil
}

// DELETE /api/admin/leaves?employee_id=&date=
func (s *Server) adminDeleteLeave(ctx context.Context, r *http.Request, _ *owner) (any, error) {
	id, err := queryInt(r, "employee_id")
	if err != nil {
		return nil, err
	}
	d, err := queryDate(r, "date", "")
	if err != nil {
		return nil, err
	}
	if err := s.st.DeleteLeave(ctx, id, d); err != nil {
		return nil, err
	}
	return okObj, nil
}
