package store

import (
	"context"
	"time"
)

type Employee struct {
	ID             int
	Name           string
	Nickname       *string
	EmpType        string // part_time | full_time
	HourlyRate     float64
	MonthlySalary  float64
	LateRatePerMin float64
	HomeBranchID   *int
	Active         bool
	PinHash        *string
	PinIssuedAt    *time.Time
	CreatedAt      time.Time
}

const employeeCols = `e.id, e.name, e.nickname, e.emp_type, e.hourly_rate, e.monthly_salary, e.late_rate_per_min,
	e.home_branch_id, e.active, e.pin_hash, e.pin_issued_at, e.created_at`

func (e *Employee) scanDest() []any {
	return []any{&e.ID, &e.Name, &e.Nickname, &e.EmpType, &e.HourlyRate, &e.MonthlySalary, &e.LateRatePerMin,
		&e.HomeBranchID, &e.Active, &e.PinHash, &e.PinIssuedAt, &e.CreatedAt}
}

func (s *Store) GetEmployee(ctx context.Context, id int) (Employee, error) {
	var e Employee
	err := s.q.QueryRowContext(ctx, `select `+employeeCols+` from employees e where e.id = $1`, id).Scan(e.scanDest()...)
	return e, mapErr(err)
}

// DeviceInfo describes the currently bound (non-revoked) device of an employee.
type DeviceInfo struct {
	CreatedAt  time.Time
	LastSeenAt *time.Time
	UserAgent  *string
}

type EmployeeAdmin struct {
	Employee
	Device *DeviceInfo
	Push   bool
}

// ListEmployeesAdmin returns all employees (active first, then by name) with device / push flags.
func (s *Store) ListEmployeesAdmin(ctx context.Context) ([]EmployeeAdmin, error) {
	rows, err := s.q.QueryContext(ctx, `select `+employeeCols+`,
		d.created_at, d.last_seen_at, d.user_agent,
		exists (select 1 from push_subscriptions p where p.employee_id = e.id)
		from employees e
		left join lateral (select created_at, last_seen_at, user_agent from devices
		                    where employee_id = e.id and revoked_at is null order by id desc limit 1) d on true
		order by e.active desc, e.name, e.id`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []EmployeeAdmin{}
	for rows.Next() {
		var x EmployeeAdmin
		var dc *time.Time
		var ls *time.Time
		var ua *string
		dest := append(x.Employee.scanDest(), &dc, &ls, &ua, &x.Push)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if dc != nil {
			x.Device = &DeviceInfo{CreatedAt: *dc, LastSeenAt: ls, UserAgent: ua}
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SaveEmployee inserts (ID == 0) or updates every profile column and returns the id.
// Deactivating (Active=false) also revokes devices, drops push subscriptions and clears the PIN.
func (s *Store) SaveEmployee(ctx context.Context, e Employee) (int, error) {
	var id int
	err := s.inTx(ctx, func(tx *Store) error {
		if e.ID == 0 {
			return mapErr(tx.q.QueryRowContext(ctx, `insert into employees
				(name, nickname, emp_type, hourly_rate, monthly_salary, late_rate_per_min, home_branch_id, active)
				values ($1, $2, $3, $4, $5, $6, $7, $8) returning id`,
				e.Name, e.Nickname, e.EmpType, e.HourlyRate, e.MonthlySalary, e.LateRatePerMin, e.HomeBranchID, e.Active).Scan(&id))
		}
		if err := tx.q.QueryRowContext(ctx, `update employees set name = $2, nickname = $3, emp_type = $4, hourly_rate = $5,
			monthly_salary = $6, late_rate_per_min = $7, home_branch_id = $8, active = $9 where id = $1 returning id`,
			e.ID, e.Name, e.Nickname, e.EmpType, e.HourlyRate, e.MonthlySalary, e.LateRatePerMin, e.HomeBranchID, e.Active).Scan(&id); err != nil {
			return mapErr(err)
		}
		if !e.Active {
			return tx.revokeAll(ctx, id)
		}
		return nil
	})
	return id, err
}

// inTx joins the current transaction or opens one.
func (s *Store) inTx(ctx context.Context, fn func(tx *Store) error) error {
	if s.db == nil {
		return fn(s)
	}
	return s.WithTx(ctx, fn)
}

// revokeAll revokes the employee's devices, deletes push subscriptions and clears the pending PIN.
func (s *Store) revokeAll(ctx context.Context, empID int) error {
	if err := s.revokeDevices(ctx, empID); err != nil {
		return err
	}
	_, err := s.q.ExecContext(ctx, `update employees set pin_hash = null where id = $1`, empID)
	return mapErr(err)
}

func (s *Store) revokeDevices(ctx context.Context, empID int) error {
	if _, err := s.q.ExecContext(ctx, `update devices set revoked_at = now() where employee_id = $1 and revoked_at is null`, empID); err != nil {
		return mapErr(err)
	}
	_, err := s.q.ExecContext(ctx, `delete from push_subscriptions where employee_id = $1`, empID)
	return mapErr(err)
}

// RevokeDevice unbinds the employee's phone and clears any unused PIN.
func (s *Store) RevokeDevice(ctx context.Context, empID int) error {
	return s.inTx(ctx, func(tx *Store) error { return tx.revokeAll(ctx, empID) })
}

// SetPin stores a new PIN hash (replacing any unused one) and revokes the current device.
// ErrNotFound: no such employee. ErrConflict: another employee already holds that hash (caller retries with a new PIN).
func (s *Store) SetPin(ctx context.Context, empID int, pinHash string) error {
	return s.inTx(ctx, func(tx *Store) error {
		var id int
		if err := tx.q.QueryRowContext(ctx, `update employees set pin_hash = $2, pin_issued_at = now()
			where id = $1 returning id`, empID, pinHash).Scan(&id); err != nil {
			return mapErr(err)
		}
		return tx.revokeDevices(ctx, empID)
	})
}

// Activation is the result of consuming a PIN.
type Activation struct {
	EmployeeID int
	Name       string
	Nickname   *string
}

// ActivateWithPin atomically consumes the PIN (one-time), revokes the previous device and push
// subscriptions, and binds the new device (tokenHash = sha256 hex of the device token).
// Returns ErrNotFound when no active employee holds that PIN hash.
func (s *Store) ActivateWithPin(ctx context.Context, pinHash, tokenHash string, userAgent *string) (Activation, error) {
	var a Activation
	err := s.inTx(ctx, func(tx *Store) error {
		// The conditional update is the atomic "consume": two concurrent requests cannot both match.
		if err := tx.q.QueryRowContext(ctx, `update employees set pin_hash = null
			where pin_hash = $1 and active returning id, name, nickname`, pinHash).Scan(&a.EmployeeID, &a.Name, &a.Nickname); err != nil {
			return mapErr(err)
		}
		if err := tx.revokeDevices(ctx, a.EmployeeID); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `insert into devices (employee_id, token_hash, user_agent) values ($1, $2, left($3, 300))`,
			a.EmployeeID, tokenHash, userAgent)
		return mapErr(err)
	})
	return a, err
}

// DeviceAuth identifies the caller of an employee endpoint.
type DeviceAuth struct {
	DeviceID   int
	EmployeeID int
}

// AuthDevice resolves a device token hash to an active employee's non-revoked device and
// stamps last_seen_at. ErrNotFound means "device_revoked".
func (s *Store) AuthDevice(ctx context.Context, tokenHash string, now time.Time) (DeviceAuth, error) {
	var d DeviceAuth
	err := s.q.QueryRowContext(ctx, `update devices d set last_seen_at = $2
		from employees e
		where d.token_hash = $1 and d.revoked_at is null and e.id = d.employee_id and e.active
		returning d.id, d.employee_id`, tokenHash, now).Scan(&d.DeviceID, &d.EmployeeID)
	return d, mapErr(err)
}

// ---- push subscriptions ----

type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// SaveSubscription keeps exactly one subscription per device (others of the device are dropped) and
// upserts by endpoint.
func (s *Store) SaveSubscription(ctx context.Context, deviceID, empID int, sub Subscription) error {
	return s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `delete from push_subscriptions where device_id = $1 and endpoint <> $2`, deviceID, sub.Endpoint); err != nil {
			return mapErr(err)
		}
		_, err := tx.q.ExecContext(ctx, `insert into push_subscriptions (device_id, employee_id, endpoint, p256dh, auth)
			values ($1, $2, $3, $4, $5)
			on conflict (endpoint) do update set device_id = excluded.device_id, employee_id = excluded.employee_id,
				p256dh = excluded.p256dh, auth = excluded.auth`, deviceID, empID, sub.Endpoint, sub.P256dh, sub.Auth)
		return mapErr(err)
	})
}

func (s *Store) HasSubscription(ctx context.Context, deviceID int) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `select exists (select 1 from push_subscriptions where device_id = $1)`, deviceID).Scan(&ok)
	return ok, mapErr(err)
}
