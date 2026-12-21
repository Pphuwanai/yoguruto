package store

import (
	"context"
	"time"
)

type Owner struct {
	ID           int
	Email        string
	PasswordHash string
}

// CountOwners returns the number of owner accounts.
func (s *Store) CountOwners(ctx context.Context) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `select count(*) from owners`).Scan(&n)
	return n, mapErr(err)
}

// CreateOwnerIfNone inserts the first owner only while the table is empty (serialised by a table lock).
func (s *Store) CreateOwnerIfNone(ctx context.Context, email, passwordHash string) (bool, error) {
	created := false
	err := s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `lock table owners in share row exclusive mode`); err != nil {
			return err
		}
		var n int
		if err := tx.q.QueryRowContext(ctx, `select count(*) from owners`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		if _, err := tx.q.ExecContext(ctx, `insert into owners (email, password_hash) values ($1, $2)`, email, passwordHash); err != nil {
			return mapErr(err)
		}
		created = true
		return nil
	})
	return created, err
}

// FindOwnerByEmail returns the owner (email is matched as given; callers lower-case it) or ErrNotFound.
func (s *Store) FindOwnerByEmail(ctx context.Context, email string) (Owner, error) {
	var o Owner
	err := s.q.QueryRowContext(ctx, `select id, email, password_hash from owners where email = $1`, email).Scan(&o.ID, &o.Email, &o.PasswordHash)
	return o, mapErr(err)
}

func (s *Store) GetOwner(ctx context.Context, id int) (Owner, error) {
	var o Owner
	err := s.q.QueryRowContext(ctx, `select id, email, password_hash from owners where id = $1`, id).Scan(&o.ID, &o.Email, &o.PasswordHash)
	return o, mapErr(err)
}

// SetOwnerPasswordHash replaces the hash. keepTokenHash != nil deletes every other session of that owner.
func (s *Store) SetOwnerPasswordHash(ctx context.Context, ownerID int, hash string, keepTokenHash *string) error {
	return s.inTx(ctx, func(tx *Store) error {
		n, err := rowsAffected(tx.q.ExecContext(ctx, `update owners set password_hash = $2 where id = $1`, ownerID, hash))
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if keepTokenHash != nil {
			_, err = tx.q.ExecContext(ctx, `delete from owner_sessions where owner_id = $1 and token_hash <> $2`, ownerID, *keepTokenHash)
			return mapErr(err)
		}
		return nil
	})
}

// CreateSession stores a session (tokenHash = sha256 hex of the token).
func (s *Store) CreateSession(ctx context.Context, tokenHash string, ownerID int, expiresAt time.Time) error {
	_, err := s.q.ExecContext(ctx, `insert into owner_sessions (token_hash, owner_id, expires_at) values ($1, $2, $3)`, tokenHash, ownerID, expiresAt)
	return mapErr(err)
}

// TouchSession finds a live session (expires_at > now), slides its expiry to newExpiry and returns the owner.
// ErrNotFound when missing or expired.
func (s *Store) TouchSession(ctx context.Context, tokenHash string, now, newExpiry time.Time) (Owner, error) {
	var o Owner
	err := s.q.QueryRowContext(ctx, `with u as (
			update owner_sessions set last_seen_at = $2, expires_at = $3
			 where token_hash = $1 and expires_at > $2 returning owner_id)
		select o.id, o.email, o.password_hash from u join owners o on o.id = u.owner_id`, tokenHash, now, newExpiry).
		Scan(&o.ID, &o.Email, &o.PasswordHash)
	return o, mapErr(err)
}

// DeleteSession removes a session (no error when absent).
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.q.ExecContext(ctx, `delete from owner_sessions where token_hash = $1`, tokenHash)
	return mapErr(err)
}

// ---- rate limiting ----

// RecordAttempt logs a login / PIN attempt. kind is "pin" (key "") or "owner" (key = lower-cased email).
func (s *Store) RecordAttempt(ctx context.Context, kind, key string, ok bool, at time.Time) error {
	_, err := s.q.ExecContext(ctx, `insert into auth_attempts (kind, key, ok, at) values ($1, left($2, 200), $3, $4)`, kind, key, ok, at)
	return mapErr(err)
}

// CountFailures counts failed attempts of (kind, key) at or after since.
func (s *Store) CountFailures(ctx context.Context, kind, key string, since time.Time) (int, error) {
	var n int
	err := s.q.QueryRowContext(ctx, `select count(*) from auth_attempts where kind = $1 and key = left($2, 200) and not ok and at >= $3`,
		kind, key, since).Scan(&n)
	return n, mapErr(err)
}

// Prune deletes housekeeping data: attempts and notifications older than the given cutoffs and expired sessions.
func (s *Store) Prune(ctx context.Context, now, attemptsBefore, notificationsBefore time.Time) error {
	return s.inTx(ctx, func(tx *Store) error {
		for _, q := range []struct {
			sql string
			arg time.Time
		}{
			{`delete from auth_attempts where at < $1`, attemptsBefore},
			{`delete from owner_sessions where expires_at < $1`, now},
			{`delete from notifications where created_at < $1`, notificationsBefore},
		} {
			if _, err := tx.q.ExecContext(ctx, q.sql, q.arg); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
}
