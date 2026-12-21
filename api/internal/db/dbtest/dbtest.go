// Package dbtest creates scratch PostgreSQL databases for tests.
//
// Set TEST_DATABASE_URL to an admin DSN (a role that may CREATE DATABASE), e.g.
//
//	postgres://postgres@/postgres?host=/tmp&sslmode=disable
//
// Tests are skipped when it is unset or the server is unreachable. Scratch databases are named yt_a_*.
package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
)

// repoRoot returns the repository root (this file lives in api/internal/db/dbtest).
func repoRoot() string {
	_, f, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(f), "..", "..", "..", ".."))
}

// StubSQL returns the contents of test/stub.sql (fake Supabase roles, cron and net schemas).
func StubSQL(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(), "test", "stub.sql"))
	if err != nil {
		t.Fatalf("read stub.sql: %v", err)
	}
	return string(b)
}

func withDB(dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + name
	return u.String()
}

// New creates an empty scratch database and returns a pool to it; it is dropped on cleanup.
// withStub loads test/stub.sql first (roles anon/authenticated, cron + net schemas).
func New(t testing.TB, withStub bool) *sql.DB {
	t.Helper()
	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adb, err := sql.Open("postgres", admin)
	if err != nil {
		t.Skipf("open admin db: %v", err)
	}
	if err := adb.PingContext(ctx); err != nil {
		adb.Close()
		t.Skipf("database unreachable: %v", err)
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := "yt_a_" + hex.EncodeToString(rnd[:])
	if _, err := adb.ExecContext(ctx, "create database "+pq.QuoteIdentifier(name)); err != nil {
		adb.Close()
		t.Fatalf("create database: %v", err)
	}
	db, err := sql.Open("postgres", withDB(admin, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		_, _ = adb.Exec("drop database if exists " + pq.QuoteIdentifier(name) + " with (force)")
		adb.Close()
	})
	if _, err := db.ExecContext(ctx, `set time zone 'Asia/Bangkok'`); err != nil {
		t.Fatal(err)
	}
	// One connection keeps session settings predictable; tests that need concurrency open more.
	db.SetMaxOpenConns(8)
	if withStub {
		if _, err := db.ExecContext(ctx, StubSQL(t)); err != nil {
			t.Fatalf("load stub.sql: %v", err)
		}
	}
	return db
}

// LoadLegacy installs a legacy setup.sql (lines tagged @supabase-only are dropped, like the old test loader).
func LoadLegacy(t testing.TB, db *sql.DB, sqlText string) {
	t.Helper()
	var b strings.Builder
	for _, l := range strings.SplitAfter(sqlText, "\n") {
		if !strings.Contains(l, "@supabase-only") {
			b.WriteString(l)
		}
	}
	if _, err := db.Exec(b.String()); err != nil {
		t.Fatalf("load legacy setup: %v", err)
	}
}
