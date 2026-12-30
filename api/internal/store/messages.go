package store

import (
	"context"
	"time"
)

// Message is a note from an employee to the owner. Anonymous messages have EmployeeID nil, a day-only
// CreatedAt, and no reply.
type Message struct {
	ID          int64
	EmployeeID  *int
	Anonymous   bool
	Body        string
	CreatedAt   time.Time
	ReadAt      *time.Time
	Reply       *string
	RepliedAt   *time.Time
	ReplySeenAt *time.Time
	// owner list only
	Name     *string
	Nickname *string
}

const msgCols = `m.id, m.employee_id, m.anonymous, m.body, m.created_at, m.read_at, m.reply, m.replied_at, m.reply_seen_at`

func (m *Message) scanDest() []any {
	return []any{&m.ID, &m.EmployeeID, &m.Anonymous, &m.Body, &m.CreatedAt, &m.ReadAt, &m.Reply, &m.RepliedAt, &m.ReplySeenAt}
}

// CreateMessage stores a message. anonymous=true drops the sender and keeps only the date (midnight Bangkok).
func (s *Store) CreateMessage(ctx context.Context, empID int, body string, anonymous bool, now time.Time) (int64, error) {
	var id int64
	var emp *int
	if !anonymous {
		emp = &empID
	}
	err := s.q.QueryRowContext(ctx, `insert into messages (employee_id, anonymous, body, created_at)
		values ($1, $2, $3, case when $2 then date_trunc('day', $4::timestamptz at time zone 'Asia/Bangkok') at time zone 'Asia/Bangkok'
		                         else $4::timestamptz end)
		returning id`, emp, anonymous, body, now).Scan(&id)
	return id, mapErr(err)
}

// CountMessagesSince counts the employee's named messages created at or after since (rate limit).
func (s *Store) CountMessagesSince(ctx context.Context, empID int, since time.Time) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `select count(*) from messages where employee_id = $1 and created_at >= $2`, empID, since).Scan(&n)
	return n, mapErr(err)
}

// ListEmployeeMessages returns the employee's own (named) messages, newest first.
func (s *Store) ListEmployeeMessages(ctx context.Context, empID int, limit int) ([]Message, error) {
	return s.listMessages(ctx, `select `+msgCols+`, null::text, null::text from messages m
		where m.employee_id = $1 order by m.created_at desc, m.id desc limit $2`, empID, limit)
}

// MarkRepliesSeen stamps reply_seen_at on the employee's replied messages not seen yet.
func (s *Store) MarkRepliesSeen(ctx context.Context, empID int, now time.Time) error {
	_, err := s.q.ExecContext(ctx, `update messages set reply_seen_at = $2
		where employee_id = $1 and replied_at is not null and (reply_seen_at is null or reply_seen_at < replied_at)`, empID, now)
	return mapErr(err)
}

// CountUnseenReplies counts the employee's replies not seen yet.
func (s *Store) CountUnseenReplies(ctx context.Context, empID int) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `select count(*) from messages
		where employee_id = $1 and replied_at is not null and (reply_seen_at is null or reply_seen_at < replied_at)`, empID).Scan(&n)
	return n, mapErr(err)
}

// ListMessages returns all messages for the owner, newest first, with the sender's name (nil if anonymous).
func (s *Store) ListMessages(ctx context.Context, limit int) ([]Message, error) {
	return s.listMessages(ctx, `select `+msgCols+`, e.name, e.nickname from messages m
		left join employees e on e.id = m.employee_id
		order by m.created_at desc, m.id desc limit $1`, limit)
}

func (s *Store) listMessages(ctx context.Context, q string, args ...any) ([]Message, error) {
	rows, err := s.q.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(append(m.scanDest(), &m.Name, &m.Nickname)...); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, m)
	}
	return out, mapErr(rows.Err())
}

// CountUnreadMessages counts messages the owner has not opened.
func (s *Store) CountUnreadMessages(ctx context.Context) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `select count(*) from messages where read_at is null`).Scan(&n)
	return n, mapErr(err)
}

// MarkMessageRead stamps read_at once. ErrNotFound if the message does not exist.
func (s *Store) MarkMessageRead(ctx context.Context, id int64, now time.Time) error {
	n, err := rowsAffected(s.q.ExecContext(ctx, `update messages set read_at = coalesce(read_at, $2) where id = $1`, id, now))
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// ReplyMessage sets (or replaces) the owner's reply and queues a push to the sender in one transaction.
// ErrNotFound: no such message. ErrInvalid: anonymous, or the sender no longer exists.
func (s *Store) ReplyMessage(ctx context.Context, id int64, reply string, push Notification, now time.Time) error {
	return s.inTx(ctx, func(tx *Store) error {
		var emp *int
		var anon bool
		if err := tx.q.QueryRowContext(ctx, `select employee_id, anonymous from messages where id = $1 for update`, id).
			Scan(&emp, &anon); err != nil {
			return mapErr(err)
		}
		if anon || emp == nil {
			return ErrInvalid
		}
		if _, err := tx.q.ExecContext(ctx, `update messages set reply = $2, replied_at = $3, read_at = coalesce(read_at, $3)
			where id = $1`, id, reply, now); err != nil {
			return mapErr(err)
		}
		push.EmployeeID = *emp
		_, err := tx.InsertNotification(ctx, push)
		return err
	})
}
