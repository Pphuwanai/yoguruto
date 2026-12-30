package store

import (
	"context"
	"time"
)

// EmployeeRef is the employee data the day/month calculations need.
type EmployeeRef struct {
	ID             int
	Name           string
	Nickname       *string
	EmpType        string
	HourlyRate     float64
	MonthlySalary  float64
	LateRatePerMin float64
	Active         bool
}

// ShiftRec is a shift plus its branch name.
type ShiftRec struct {
	Shift
	BranchName *string
}

// AttRec is an attendance row plus its branch name.
type AttRec struct {
	Attendance
	BranchName *string
}

// DayRecord is one (employee, date) with its shift and/or attendance (either may be nil).
// WorkDate is always set.
type DayRecord struct {
	WorkDate string
	Employee EmployeeRef
	Shift    *ShiftRec
	Att      *AttRec
}

const recSelect = `e.id, e.name, e.nickname, e.emp_type, e.hourly_rate, e.monthly_salary, e.late_rate_per_min, e.active,
	s.id, s.employee_id, to_char(s.work_date, 'YYYY-MM-DD'), s.start_time::text, s.end_time::text, s.branch_id, s.note, s.holiday, sb.name,
	a.id, a.employee_id, to_char(a.work_date, 'YYYY-MM-DD'), a.check_in_at, a.status, a.source, a.branch_id,
	a.lat, a.lng, a.accuracy_m, a.distance_m, a.device_id, a.note, a.decided_at, ab.name`

func scanRecord(rows interface{ Scan(...any) error }) (DayRecord, error) {
	var d DayRecord
	var sh struct {
		ID, EmployeeID, BranchID *int
		WorkDate, Start, End     *string
		Note, BrName             *string
		Holiday                  *bool
	}
	var at struct {
		ID, EmployeeID *int
		WorkDate       *string
		CheckInAt      *time.Time
		Status, Source *string
		BranchID       *int
		Lat, Lng, Acc  *float64
		Dist           *float64
		DeviceID       *int
		Note           *string
		DecidedAt      *time.Time
		BrName         *string
	}
	e := &d.Employee
	if err := rows.Scan(&e.ID, &e.Name, &e.Nickname, &e.EmpType, &e.HourlyRate, &e.MonthlySalary, &e.LateRatePerMin, &e.Active,
		&sh.ID, &sh.EmployeeID, &sh.WorkDate, &sh.Start, &sh.End, &sh.BranchID, &sh.Note, &sh.Holiday, &sh.BrName,
		&at.ID, &at.EmployeeID, &at.WorkDate, &at.CheckInAt, &at.Status, &at.Source, &at.BranchID,
		&at.Lat, &at.Lng, &at.Acc, &at.Dist, &at.DeviceID, &at.Note, &at.DecidedAt, &at.BrName); err != nil {
		return d, err
	}
	if sh.ID != nil {
		d.Shift = &ShiftRec{Shift: Shift{ID: *sh.ID, EmployeeID: *sh.EmployeeID, WorkDate: *sh.WorkDate,
			StartTime: *sh.Start, EndTime: *sh.End, BranchID: sh.BranchID, Note: sh.Note, Holiday: sh.Holiday != nil && *sh.Holiday}, BranchName: sh.BrName}
		d.WorkDate = *sh.WorkDate
	}
	if at.ID != nil {
		d.Att = &AttRec{Attendance: Attendance{ID: *at.ID, EmployeeID: *at.EmployeeID, WorkDate: *at.WorkDate,
			CheckInAt: *at.CheckInAt, Status: *at.Status, Source: *at.Source, BranchID: at.BranchID,
			Lat: at.Lat, Lng: at.Lng, AccuracyM: at.Acc, DistanceM: at.Dist, DeviceID: at.DeviceID, Note: at.Note},
			BranchName: at.BrName}
		d.Att.DecidedAt = at.DecidedAt
		d.WorkDate = *at.WorkDate
	}
	return d, nil
}

func collect(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
	Close() error
}) ([]DayRecord, error) {
	defer rows.Close()
	out := []DayRecord{}
	for rows.Next() {
		d, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListDayRecords returns every (employee, date) in [from, to] that has a shift and/or an attendance row
// (full outer join), ordered by date, shift start (no-shift last), employee name. empID != nil restricts to one employee.
// This single query feeds the monthly report, the employee month, and reminder selection.
func (s *Store) ListDayRecords(ctx context.Context, from, to string, empID *int) ([]DayRecord, error) {
	rows, err := s.q.QueryContext(ctx, `select `+recSelect+`
		from shifts s
		full outer join attendance a on a.employee_id = s.employee_id and a.work_date = s.work_date
		join employees e on e.id = coalesce(s.employee_id, a.employee_id)
		left join branches sb on sb.id = s.branch_id
		left join branches ab on ab.id = a.branch_id
		where coalesce(s.work_date, a.work_date) between $1::date and $2::date
		  and ($3::int is null or e.id = $3)
		order by coalesce(s.work_date, a.work_date), s.start_time nulls last, e.name, e.id`, from, to, empID)
	if err != nil {
		return nil, mapErr(err)
	}
	return collect(rows)
}

// ListDay returns the owner's "today" view for one date: every active employee plus anyone (inactive
// included) with a shift or attendance that day. Employees with neither have Shift == nil && Att == nil.
func (s *Store) ListDay(ctx context.Context, date string) ([]DayRecord, error) {
	rows, err := s.q.QueryContext(ctx, `select `+recSelect+`
		from employees e
		left join shifts s on s.employee_id = e.id and s.work_date = $1::date
		left join branches sb on sb.id = s.branch_id
		left join attendance a on a.employee_id = e.id and a.work_date = $1::date
		left join branches ab on ab.id = a.branch_id
		where e.active or a.id is not null or s.id is not null
		order by s.start_time nulls last, e.name, e.id`, date)
	if err != nil {
		return nil, mapErr(err)
	}
	recs, err := collect(rows)
	for i := range recs {
		recs[i].WorkDate = date
	}
	return recs, err
}
