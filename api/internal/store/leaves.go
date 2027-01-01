package store

import "context"

// Leave is a day off / leave recorded by the owner (counted only, never paid or deducted).
type Leave struct {
	EmployeeID int
	WorkDate   string // YYYY-MM-DD
	Kind       string // weekly | sick | vacation | other
	Note       *string
}

// Leave kinds.
var LeaveKinds = map[string]bool{"weekly": true, "sick": true, "vacation": true, "other": true}

// SaveLeave records (or updates the note of) a day off and removes that day's shift, in one transaction.
// The day's check-in, if any, is kept.
func (s *Store) SaveLeave(ctx context.Context, l Leave) error {
	return s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `insert into leaves (employee_id, work_date, kind, note) values ($1, $2::date, $3, $4)
			on conflict (employee_id, work_date) do update set kind = excluded.kind, note = excluded.note`, l.EmployeeID, l.WorkDate, l.Kind, l.Note); err != nil {
			return mapErr(err)
		}
		if _, err := tx.q.ExecContext(ctx, `delete from shifts where employee_id = $1 and work_date = $2::date`, l.EmployeeID, l.WorkDate); err != nil {
			return mapErr(err)
		}
		for _, k := range []string{"start", "end"} {
			if err := tx.deleteNotification(ctx, l.EmployeeID, l.WorkDate, k); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteLeave removes a day off (no error when absent).
func (s *Store) DeleteLeave(ctx context.Context, empID int, date string) error {
	_, err := s.q.ExecContext(ctx, `delete from leaves where employee_id = $1 and work_date = $2::date`, empID, date)
	return mapErr(err)
}

// ListLeaves returns days off with work_date in [from, to], ordered by date then employee.
// empID != nil restricts to one employee.
func (s *Store) ListLeaves(ctx context.Context, from, to string, empID *int) ([]Leave, error) {
	rows, err := s.q.QueryContext(ctx, `select employee_id, to_char(work_date, 'YYYY-MM-DD'), kind, note from leaves
		where work_date between $1::date and $2::date and ($3::int is null or employee_id = $3)
		order by work_date, employee_id`, from, to, empID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Leave{}
	for rows.Next() {
		var l Leave
		if err := rows.Scan(&l.EmployeeID, &l.WorkDate, &l.Kind, &l.Note); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
