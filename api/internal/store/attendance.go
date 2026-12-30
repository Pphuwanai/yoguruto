package store

import (
	"context"
	"time"
)

type Attendance struct {
	ID         int
	EmployeeID int
	WorkDate   string // YYYY-MM-DD
	CheckInAt  time.Time
	Status     string // approved | pending | rejected
	Source     string // gps | request | admin
	BranchID   *int
	Lat        *float64
	Lng        *float64
	AccuracyM  *float64
	DistanceM  *float64
	DeviceID   *int
	Note       *string
	DecidedAt  *time.Time
}

const attCols = `a.id, a.employee_id, to_char(a.work_date, 'YYYY-MM-DD'), a.check_in_at, a.status, a.source, a.branch_id,
	a.lat, a.lng, a.accuracy_m, a.distance_m, a.device_id, a.note, a.decided_at`

func (a *Attendance) scanDest() []any {
	return []any{&a.ID, &a.EmployeeID, &a.WorkDate, &a.CheckInAt, &a.Status, &a.Source, &a.BranchID,
		&a.Lat, &a.Lng, &a.AccuracyM, &a.DistanceM, &a.DeviceID, &a.Note, &a.DecidedAt}
}

func (s *Store) GetAttendance(ctx context.Context, id int) (Attendance, error) {
	var a Attendance
	err := s.q.QueryRowContext(ctx, `select `+attCols+` from attendance a where a.id = $1`, id).Scan(a.scanDest()...)
	return a, mapErr(err)
}

// FindAttendance returns the employee's attendance on a date, or (nil, nil).
func (s *Store) FindAttendance(ctx context.Context, empID int, date string) (*Attendance, error) {
	var a Attendance
	err := s.q.QueryRowContext(ctx, `select `+attCols+` from attendance a where a.employee_id = $1 and a.work_date = $2::date`,
		empID, date).Scan(a.scanDest()...)
	if e := mapErr(err); e == ErrNotFound {
		return nil, nil
	} else if e != nil {
		return nil, e
	}
	return &a, nil
}

// InsertCheckin inserts a GPS check-in (ID, DecidedAt ignored). created=false means a row for that
// (employee, date) already exists (the unique constraint decides, so concurrent taps cannot both win).
func (s *Store) InsertCheckin(ctx context.Context, a Attendance) (id int, created bool, err error) {
	err = s.q.QueryRowContext(ctx, `insert into attendance (employee_id, work_date, check_in_at, status, source, branch_id,
		lat, lng, accuracy_m, distance_m, device_id, note)
		values ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		on conflict (employee_id, work_date) do nothing returning id`,
		a.EmployeeID, a.WorkDate, a.CheckInAt, a.Status, a.Source, a.BranchID,
		a.Lat, a.Lng, a.AccuracyM, a.DistanceM, a.DeviceID, a.Note).Scan(&id)
	if e := mapErr(err); e == ErrNotFound {
		return 0, false, nil
	} else if e != nil {
		return 0, false, e
	}
	return id, true, nil
}

// SetAttendanceStatus sets status and decided_at. Returns ErrNotFound if the row does not exist.
func (s *Store) SetAttendanceStatus(ctx context.Context, id int, status string, at time.Time) error {
	n, err := rowsAffected(s.q.ExecContext(ctx, `update attendance set status = $2, decided_at = $3 where id = $1`, id, status, at))
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAttendance removes a row (no error when absent).
func (s *Store) DeleteAttendance(ctx context.Context, id int) error {
	_, err := s.q.ExecContext(ctx, `delete from attendance where id = $1`, id)
	return mapErr(err)
}

// AdminSetCheckin creates or edits a check-in time (source 'admin'). A new row gets statusIfNew; an existing
// row keeps its status, except 'rejected' which becomes statusIfNew.
func (s *Store) AdminSetCheckin(ctx context.Context, empID int, date string, checkInAt time.Time, statusIfNew string, now time.Time) error {
	_, err := s.q.ExecContext(ctx, `insert into attendance (employee_id, work_date, check_in_at, status, source, decided_at)
		values ($1, $2::date, $3, $4, 'admin', $5)
		on conflict (employee_id, work_date) do update
		  set check_in_at = excluded.check_in_at, source = 'admin', decided_at = excluded.decided_at,
		      status = case when attendance.status = 'rejected' then excluded.status else attendance.status end`,
		empID, date, checkInAt, statusIfNew, now)
	return mapErr(err)
}

// ApproveAttendance (pending check-in on a day without shift): upserts the day's shift with the given
// times, then marks the attendance approved. branchID nil = the attendance's own branch.
// ErrNotFound if the attendance does not exist.
func (s *Store) ApproveAttendance(ctx context.Context, id int, start, end string, branchID *int, now time.Time) error {
	return s.inTx(ctx, func(tx *Store) error {
		var empID int
		var date string
		var attBranch *int
		if err := tx.q.QueryRowContext(ctx, `select employee_id, to_char(work_date, 'YYYY-MM-DD'), branch_id
			from attendance where id = $1 for update`, id).Scan(&empID, &date, &attBranch); err != nil {
			return mapErr(err)
		}
		b := branchID
		if b == nil {
			b = attBranch
		}
		if err := tx.upsertShift(ctx, Shift{EmployeeID: empID, WorkDate: date, StartTime: start, EndTime: end, BranchID: b}, false, false); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `update attendance set status = 'approved', decided_at = $2 where id = $1`, id, now)
		return mapErr(err)
	})
}

// ---- forgot-to-check-in requests ----

type CheckinRequest struct {
	ID            int
	EmployeeID    int
	WorkDate      string // YYYY-MM-DD
	RequestedTime string // HH:MM:SS
	Reason        *string
	Status        string // pending | approved | rejected
	CreatedAt     time.Time
	DecidedAt     *time.Time
}

const reqCols = `r.id, r.employee_id, to_char(r.work_date, 'YYYY-MM-DD'), r.requested_time::text, r.reason, r.status, r.created_at, r.decided_at`

func (r *CheckinRequest) scanDest() []any {
	return []any{&r.ID, &r.EmployeeID, &r.WorkDate, &r.RequestedTime, &r.Reason, &r.Status, &r.CreatedAt, &r.DecidedAt}
}

// GetRequest returns one forgot-to-check-in request. ErrNotFound if it does not exist.
func (s *Store) GetRequest(ctx context.Context, id int) (CheckinRequest, error) {
	var r CheckinRequest
	err := s.q.QueryRowContext(ctx, `select `+reqCols+` from checkin_requests r where r.id = $1`, id).Scan(r.scanDest()...)
	return r, mapErr(err)
}

// HasPendingRequest reports whether a pending request exists for (employee, date).
func (s *Store) HasPendingRequest(ctx context.Context, empID int, date string) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `select exists (select 1 from checkin_requests
		where employee_id = $1 and work_date = $2::date and status = 'pending')`, empID, date).Scan(&ok)
	return ok, mapErr(err)
}

// CreateRequest inserts a pending request. ErrConflict if one is already pending for that day.
func (s *Store) CreateRequest(ctx context.Context, empID int, date, reqTime string, reason *string) (int, error) {
	var id int
	err := s.q.QueryRowContext(ctx, `insert into checkin_requests (employee_id, work_date, requested_time, reason)
		values ($1, $2::date, $3::time, left($4, 300)) returning id`, empID, date, reqTime, reason).Scan(&id)
	return id, mapErr(err)
}

// ListEmployeeRequests returns the employee's requests created at or after since, newest work_date first.
func (s *Store) ListEmployeeRequests(ctx context.Context, empID int, since time.Time, limit int) ([]CheckinRequest, error) {
	rows, err := s.q.QueryContext(ctx, `select `+reqCols+` from checkin_requests r
		where r.employee_id = $1 and r.created_at > $2 order by r.work_date desc, r.id desc limit $3`, empID, since, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []CheckinRequest{}
	for rows.Next() {
		var r CheckinRequest
		if err := rows.Scan(r.scanDest()...); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DecideRequest settles a pending request in one transaction.
//
// Reject: marks it rejected. Approve: optionally upserts the day's shift (Start and End both set), requires a
// shift to exist afterwards (ErrNoShift), upserts the attendance at Time (default: the requested time,
// source 'request', approved) and marks the request approved.
// Errors: ErrNotFound, ErrAlreadyDecided, ErrNoShift, ErrInvalid (only one of Start/End given).
type DecideInput struct {
	RequestID int
	Approve   bool
	Time      *string // HH:MM[:SS]; nil = requested_time
	Start     *string
	End       *string
	BranchID  *int
	Now       time.Time
}

func (s *Store) DecideRequest(ctx context.Context, in DecideInput) error {
	return s.inTx(ctx, func(tx *Store) error {
		var r CheckinRequest
		if err := tx.q.QueryRowContext(ctx, `select `+reqCols+` from checkin_requests r where r.id = $1 for update`, in.RequestID).
			Scan(r.scanDest()...); err != nil {
			return mapErr(err)
		}
		if r.Status != "pending" {
			return ErrAlreadyDecided
		}
		if !in.Approve {
			_, err := tx.q.ExecContext(ctx, `update checkin_requests set status = 'rejected', decided_at = $2 where id = $1`, r.ID, in.Now)
			return mapErr(err)
		}
		if in.Start != nil || in.End != nil {
			if in.Start == nil || in.End == nil {
				return ErrInvalid
			}
			if err := tx.upsertShift(ctx, Shift{EmployeeID: r.EmployeeID, WorkDate: r.WorkDate, StartTime: *in.Start, EndTime: *in.End, BranchID: in.BranchID}, true, false); err != nil {
				return err
			}
		} else {
			var has bool
			if err := tx.q.QueryRowContext(ctx, `select exists (select 1 from shifts where employee_id = $1 and work_date = $2::date)`,
				r.EmployeeID, r.WorkDate).Scan(&has); err != nil {
				return mapErr(err)
			}
			if !has {
				return ErrNoShift
			}
		}
		t := r.RequestedTime
		if in.Time != nil {
			t = *in.Time
		}
		if _, err := tx.q.ExecContext(ctx, `insert into attendance (employee_id, work_date, check_in_at, status, source, branch_id, decided_at, note)
			values ($1, $2::date, ($2::date + $3::time) at time zone 'Asia/Bangkok', 'approved', 'request', $4, $5, $6)
			on conflict (employee_id, work_date) do update
			  set check_in_at = excluded.check_in_at, status = 'approved', source = 'request',
			      branch_id = coalesce(excluded.branch_id, attendance.branch_id), decided_at = excluded.decided_at, note = excluded.note`,
			r.EmployeeID, r.WorkDate, t, in.BranchID, in.Now, r.Reason); err != nil {
			return mapErr(err)
		}
		_, err := tx.q.ExecContext(ctx, `update checkin_requests set status = 'approved', decided_at = $2 where id = $1`, r.ID, in.Now)
		return mapErr(err)
	})
}

// ---- pending lists ----

type PendingAttendance struct {
	Attendance
	Name       string
	Nickname   *string
	BranchName *string
	ShiftStart *string // HH:MM:SS
	ShiftEnd   *string
}

type PendingRequest struct {
	CheckinRequest
	Name          string
	Nickname      *string
	ShiftStart    *string
	ShiftEnd      *string
	ShiftBranchID *int
	HomeBranchID  *int
}

// ListPendingAttendance: all attendance with status 'pending', oldest first.
func (s *Store) ListPendingAttendance(ctx context.Context) ([]PendingAttendance, error) {
	rows, err := s.q.QueryContext(ctx, `select `+attCols+`, e.name, e.nickname, b.name, sh.start_time::text, sh.end_time::text
		from attendance a join employees e on e.id = a.employee_id
		left join branches b on b.id = a.branch_id
		left join shifts sh on sh.employee_id = a.employee_id and sh.work_date = a.work_date
		where a.status = 'pending' order by a.work_date, a.check_in_at, a.id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []PendingAttendance{}
	for rows.Next() {
		var p PendingAttendance
		if err := rows.Scan(append(p.Attendance.scanDest(), &p.Name, &p.Nickname, &p.BranchName, &p.ShiftStart, &p.ShiftEnd)...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListPendingRequests: all requests with status 'pending', oldest first.
func (s *Store) ListPendingRequests(ctx context.Context) ([]PendingRequest, error) {
	rows, err := s.q.QueryContext(ctx, `select `+reqCols+`, e.name, e.nickname, sh.start_time::text, sh.end_time::text, sh.branch_id, e.home_branch_id
		from checkin_requests r join employees e on e.id = r.employee_id
		left join shifts sh on sh.employee_id = r.employee_id and sh.work_date = r.work_date
		where r.status = 'pending' order by r.work_date, r.created_at, r.id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []PendingRequest{}
	for rows.Next() {
		var p PendingRequest
		if err := rows.Scan(append(p.CheckinRequest.scanDest(), &p.Name, &p.Nickname, &p.ShiftStart, &p.ShiftEnd, &p.ShiftBranchID, &p.HomeBranchID)...); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// CountPending returns the number of pending attendance rows and pending requests.
func (s *Store) CountPending(ctx context.Context) (attendance, requests int, err error) {
	err = s.q.QueryRowContext(ctx, `select (select count(*) from attendance where status = 'pending'),
		(select count(*) from checkin_requests where status = 'pending')`).Scan(&attendance, &requests)
	return attendance, requests, mapErr(err)
}
