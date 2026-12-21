// Package store is the typed data layer: plain SQL over database/sql + lib/pq, tables only.
//
// Conventions
//   - Dates are "YYYY-MM-DD" strings, times of day "HH:MM:SS" strings, timestamps time.Time.
//     Strings are cast in SQL ($n::date, $n::time), so no driver time-zone surprises.
//   - Nullable columns are pointers (nil = SQL NULL).
//   - Find* returns (nil, nil) when nothing matches; Get* returns ErrNotFound.
//   - No business rules live here (late, pay, validation of ranges ...). Atomic multi-statement
//     operations (check-in, PIN consume, approve flows) are single methods that run in a transaction.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"
)

var (
	ErrNotFound       = errors.New("store: not found")
	ErrConflict       = errors.New("store: unique constraint violated")
	ErrInvalid        = errors.New("store: check / foreign key / not-null violated")
	ErrAlreadyDecided = errors.New("store: request already decided")
	ErrNoShift        = errors.New("store: no shift on that day")
)

type queryer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// Store wraps a pool or, inside WithTx, a transaction.
type Store struct {
	db *sql.DB // nil inside a transaction
	q  queryer
}

// New returns a Store over the pool.
func New(db *sql.DB) *Store { return &Store{db: db, q: db} }

// Ping checks connectivity ("select 1").
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.q.QueryRowContext(ctx, `select 1`).Scan(&one)
}

// WithTx runs fn in one transaction; fn gets a Store bound to it. Commit on nil, rollback otherwise.
func (s *Store) WithTx(ctx context.Context, fn func(tx *Store) error) error {
	if s.db == nil {
		return errors.New("store: nested transaction")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if err := fn(&Store{q: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// mapErr turns driver constraint errors into the package sentinels (the original error stays wrapped).
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pq.Error
	if errors.As(err, &pe) {
		switch pe.Code.Class() {
		case "23": // integrity constraint violation
			if pe.Code == "23505" {
				return fmt.Errorf("%w: %s", ErrConflict, pe.Message)
			}
			return fmt.Errorf("%w: %s", ErrInvalid, pe.Message)
		case "22": // data exception (bad date/time/number text)
			return fmt.Errorf("%w: %s", ErrInvalid, pe.Message)
		}
	}
	return err
}

func rowsAffected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, mapErr(err)
	}
	return res.RowsAffected()
}
