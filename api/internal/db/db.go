// Package db opens the PostgreSQL pool used by the API.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"time"

	"github.com/lib/pq"
)

// tzConnector sets the session time zone on every new connection. A plain
// "SET" is used instead of a startup parameter because connection poolers
// (Supavisor / PgBouncer) reject unknown startup options.
type tzConnector struct {
	inner driver.Connector
}

func (c tzConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	ex, ok := conn.(driver.ExecerContext)
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("driver connection does not support ExecContext")
	}
	if _, err := ex.ExecContext(ctx, "SET TIME ZONE 'Asia/Bangkok'", nil); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c tzConnector) Driver() driver.Driver { return c.inner.Driver() }

// Open creates the pool and waits (with backoff, up to maxWait) until the database answers.
func Open(ctx context.Context, dsn string, maxWait time.Duration) (*sql.DB, error) {
	inner, err := pq.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid DATABASE_URL: %w", err)
	}
	pool := sql.OpenDB(tzConnector{inner: inner})
	pool.SetMaxOpenConns(10)
	pool.SetMaxIdleConns(4)
	pool.SetConnMaxLifetime(30 * time.Minute)
	pool.SetConnMaxIdleTime(5 * time.Minute)

	deadline := time.Now().Add(maxWait)
	delay := 500 * time.Millisecond
	for {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = pool.PingContext(pctx)
		cancel()
		if err == nil {
			return pool, nil
		}
		if time.Now().Add(delay).After(deadline) || ctx.Err() != nil {
			pool.Close()
			return nil, fmt.Errorf("database not reachable: %w", err)
		}
		slog.Warn("database not ready, retrying", "err", err.Error(), "in", delay.String())
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		}
		if delay < 5*time.Second {
			delay *= 2
		}
	}
}
