package store

import (
	"context"
	"time"
)

type Shift struct {
	ID         int
	EmployeeID int
	WorkDate   string // YYYY-MM-DD
	StartTime  string // HH:MM:SS
	EndTime    string // HH:MM:SS
	BranchID   *int
	Note       *string
	Holiday    bool // public holiday: paid at the holiday rate
}

const shiftCols = `s.id, s.employee_id, to_char(s.work_date, 'YYYY-MM-DD'), s.start_time::text, s.end_time::text, s.branch_id, s.note, s.holiday`

func (x *Shift) scanDest() []any {
	return []any{&x.ID, &x.EmployeeID, &x.WorkDate, &x.StartTime, &x.EndTime, &x.BranchID, &x.Note, &x.Holiday}
}

// ShiftView is a shift with its branch name and the attendance status of that day (nil = no attendance row).
type ShiftView struct {
	Shift
	BranchName       *string
	AttendanceStatus *string
	CheckInAt        *time.Time // check-in of that day (nil = no attendance row)
	EmployeeActive   bool
}

// ListShifts returns shifts with work_date in [from, to], ordered by date, start time, id.
// empID != nil restricts to one employee.
func (s *Store) ListShifts(ctx context.Context, from, to string, empID *int) ([]ShiftView, error) {
	rows, err := s.q.QueryContext(ctx, `select `+shiftCols+`, b.name, a.status, a.check_in_at, e.active
		from shifts s
		join employees e on e.id = s.employee_id
		left join branches b on b.id = s.branch_id
		left join attendance a on a.employee_id = s.employee_id and a.work_date = s.work_date
		where s.work_date between $1::date and $2::date and ($3::int is null or s.employee_id = $3)
		order by s.work_date, s.start_time, s.id`, from, to, empID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []ShiftView{}
	for rows.Next() {
		var v ShiftView
		if err := rows.Scan(append(v.Shift.scanDest(), &v.BranchName, &v.AttendanceStatus, &v.CheckInAt, &v.EmployeeActive)...); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// FindShift returns the employee's shift on a date, or (nil, nil).
func (s *Store) FindShift(ctx context.Context, empID int, date string) (*ShiftView, error) {
	l, err := s.ListShifts(ctx, date, date, &empID)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return &l[0], nil
}

// SaveShift upserts the shift of (employee, date). When start or end time changes, the matching
// reminder notification is removed so a fresh one can be queued for the new time.
func (s *Store) SaveShift(ctx context.Context, sh Shift) error {
	return s.inTx(ctx, func(tx *Store) error { return tx.upsertShift(ctx, sh, false, true) })
}

// SaveShiftResetCheckin saves the shift and, in the same transaction, removes that day's check-in so the
// employee can check in again for the new shift (e.g. moved from morning to evening after checking in).
// The day's start/end reminders are cleared too, so the new shift gets fresh ones. removed reports whether
// a check-in existed.
func (s *Store) SaveShiftResetCheckin(ctx context.Context, sh Shift) (removed bool, err error) {
	err = s.inTx(ctx, func(tx *Store) error {
		if err := tx.upsertShift(ctx, sh, false, true); err != nil {
			return err
		}
		n, err := rowsAffected(tx.q.ExecContext(ctx, `delete from attendance where employee_id = $1 and work_date = $2::date`,
			sh.EmployeeID, sh.WorkDate))
		if err != nil {
			return err
		}
		removed = n > 0
		for _, k := range []string{"start", "end"} {
			if err := tx.deleteNotification(ctx, sh.EmployeeID, sh.WorkDate, k); err != nil {
				return err
			}
		}
		return nil
	})
	return removed, err
}

// upsertShift: keepBranch=true keeps the existing branch when sh.BranchID is nil; setHoliday=false keeps
// the existing holiday flag (approvals that only fix times must not clear it).
func (s *Store) upsertShift(ctx context.Context, sh Shift, keepBranch, setHoliday bool) error {
	var startChanged, endChanged bool
	existed := true
	err := s.q.QueryRowContext(ctx, `select start_time <> $3::time, end_time <> $4::time from shifts
		where employee_id = $1 and work_date = $2::date for update`,
		sh.EmployeeID, sh.WorkDate, sh.StartTime, sh.EndTime).Scan(&startChanged, &endChanged)
	if err != nil {
		if e := mapErr(err); e != ErrNotFound {
			return e
		}
		existed = false
	}
	if _, err := s.q.ExecContext(ctx, `insert into shifts (employee_id, work_date, start_time, end_time, branch_id, holiday)
		values ($1, $2::date, $3::time, $4::time, $5, $7)
		on conflict (employee_id, work_date) do update set start_time = excluded.start_time, end_time = excluded.end_time,
			branch_id = case when $6 then coalesce(excluded.branch_id, shifts.branch_id) else excluded.branch_id end,
			holiday = case when $8 then excluded.holiday else shifts.holiday end`,
		sh.EmployeeID, sh.WorkDate, sh.StartTime, sh.EndTime, sh.BranchID, keepBranch, sh.Holiday, setHoliday); err != nil {
		return mapErr(err)
	}
	// a day is either a shift or a leave
	if _, err := s.q.ExecContext(ctx, `delete from leaves where employee_id = $1 and work_date = $2::date`, sh.EmployeeID, sh.WorkDate); err != nil {
		return mapErr(err)
	}
	if !existed || endChanged {
		if err := s.deleteNotification(ctx, sh.EmployeeID, sh.WorkDate, "end"); err != nil {
			return err
		}
	}
	if existed && startChanged {
		return s.deleteNotification(ctx, sh.EmployeeID, sh.WorkDate, "start")
	}
	return nil
}

// DeleteShift removes the shift (no error when absent).
func (s *Store) DeleteShift(ctx context.Context, empID int, date string) error {
	_, err := s.q.ExecContext(ctx, `delete from shifts where employee_id = $1 and work_date = $2::date`, empID, date)
	return mapErr(err)
}

// InsertShiftsIfAbsent inserts shifts that do not exist yet (employee, date) and returns how many were added
// (used by copy-week). Existing shifts are never overwritten.
func (s *Store) InsertShiftsIfAbsent(ctx context.Context, shifts []Shift) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *Store) error {
		for _, sh := range shifts {
			c, err := rowsAffected(tx.q.ExecContext(ctx, `insert into shifts (employee_id, work_date, start_time, end_time, branch_id)
				values ($1, $2::date, $3::time, $4::time, $5) on conflict (employee_id, work_date) do nothing`,
				sh.EmployeeID, sh.WorkDate, sh.StartTime, sh.EndTime, sh.BranchID))
			if err != nil {
				return err
			}
			n += int(c)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// TeamShift is one coworker's shift as staff may see it: name, times and branch only.
type TeamShift struct {
	WorkDate   string // YYYY-MM-DD
	EmployeeID int
	Name       string // nickname, else name
	StartTime  string // HH:MM:SS
	EndTime    string
	BranchName *string
}

// ListTeamShifts returns the shifts of active employees with work_date in [from, to], ordered by date,
// start time, name. Staff use it to see who works with them.
func (s *Store) ListTeamShifts(ctx context.Context, from, to string) ([]TeamShift, error) {
	rows, err := s.q.QueryContext(ctx, `select to_char(s.work_date, 'YYYY-MM-DD'), e.id, coalesce(nullif(trim(e.nickname), ''), e.name),
			s.start_time::text, s.end_time::text, b.name
		from shifts s
		join employees e on e.id = s.employee_id and e.active
		left join branches b on b.id = s.branch_id
		where s.work_date between $1::date and $2::date
		order by s.work_date, s.start_time, 3, e.id`, from, to)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []TeamShift{}
	for rows.Next() {
		var t TeamShift
		if err := rows.Scan(&t.WorkDate, &t.EmployeeID, &t.Name, &t.StartTime, &t.EndTime, &t.BranchName); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
