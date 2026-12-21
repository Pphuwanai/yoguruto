package store

import (
	"context"
	"time"

	"github.com/lib/pq"
)

// Notification is a queued push message. Reminders (kind start|end) carry the work date and are unique per
// (employee, work_date, kind); kind 'test' has WorkDate nil.
type Notification struct {
	EmployeeID int
	WorkDate   *string
	Kind       string
	Title      string
	Body       string
}

// InsertNotification queues a message. created=false means that (employee, date, kind) was already queued.
func (s *Store) InsertNotification(ctx context.Context, n Notification) (created bool, err error) {
	c, err := rowsAffected(s.q.ExecContext(ctx, `insert into notifications (employee_id, work_date, kind, title, body)
		values ($1, $2::date, $3, $4, $5) on conflict (employee_id, work_date, kind) do nothing`,
		n.EmployeeID, n.WorkDate, n.Kind, n.Title, n.Body))
	return c > 0, err
}

func (s *Store) deleteNotification(ctx context.Context, empID int, date, kind string) error {
	_, err := s.q.ExecContext(ctx, `delete from notifications where employee_id = $1 and work_date = $2::date and kind = $3`, empID, date, kind)
	return mapErr(err)
}

// HasRecentTestNotification reports whether a 'test' message was queued for the employee at or after since.
func (s *Store) HasRecentTestNotification(ctx context.Context, empID int, since time.Time) (bool, error) {
	var ok bool
	err := s.q.QueryRowContext(ctx, `select exists (select 1 from notifications
		where employee_id = $1 and kind = 'test' and created_at > $2)`, empID, since).Scan(&ok)
	return ok, mapErr(err)
}

// Outgoing is a claimed message with the recipient's push subscriptions.
type Outgoing struct {
	ID         int64
	EmployeeID int
	Kind       string
	Title      string
	Body       string
	Subs       []Subscription
}

// ClaimNotifications marks up to limit unsent messages created after notBefore as sending (result 'sending',
// sent_at = now) so concurrent ticks never send twice, and returns them oldest first with their subscriptions.
func (s *Store) ClaimNotifications(ctx context.Context, now, notBefore time.Time, limit int) ([]Outgoing, error) {
	rows, err := s.q.QueryContext(ctx, `update notifications n set sent_at = $1, result = 'sending'
		where n.id in (select id from notifications where sent_at is null and created_at > $2
		               order by id limit $3 for update skip locked)
		returning n.id, n.employee_id, n.kind, n.title, n.body`, now, notBefore, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	out := []Outgoing{}
	var empIDs []int64
	for rows.Next() {
		var o Outgoing
		if err := rows.Scan(&o.ID, &o.EmployeeID, &o.Kind, &o.Title, &o.Body); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, o)
		empIDs = append(empIDs, int64(o.EmployeeID))
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// UPDATE ... RETURNING has no order guarantee
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	subRows, err := s.q.QueryContext(ctx, `select employee_id, endpoint, p256dh, auth from push_subscriptions
		where employee_id = any($1) order by id`, pq.Array(empIDs))
	if err != nil {
		return nil, mapErr(err)
	}
	defer subRows.Close()
	byEmp := map[int][]Subscription{}
	for subRows.Next() {
		var emp int
		var sub Subscription
		if err := subRows.Scan(&emp, &sub.Endpoint, &sub.P256dh, &sub.Auth); err != nil {
			return nil, err
		}
		byEmp[emp] = append(byEmp[emp], sub)
	}
	if err := subRows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Subs = byEmp[out[i].EmployeeID]
		if out[i].Subs == nil {
			out[i].Subs = []Subscription{}
		}
	}
	return out, nil
}

// ReportNotification records the delivery result of a claimed message.
func (s *Store) ReportNotification(ctx context.Context, id int64, result string) error {
	_, err := s.q.ExecContext(ctx, `update notifications set result = left($2, 300) where id = $1`, id, result)
	return mapErr(err)
}

// DeleteSubscriptions removes push subscriptions by endpoint (push service answered 404/410).
func (s *Store) DeleteSubscriptions(ctx context.Context, endpoints []string) error {
	if len(endpoints) == 0 {
		return nil
	}
	_, err := s.q.ExecContext(ctx, `delete from push_subscriptions where endpoint = any($1)`, pq.Array(endpoints))
	return mapErr(err)
}
