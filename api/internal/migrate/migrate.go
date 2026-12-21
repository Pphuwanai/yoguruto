// Package migrate applies embedded, versioned SQL migrations at startup.
//
// Files: NNN_name.sql (versioned, applied once, in order, one transaction each, recorded in
// schema_migrations) and R_name.sql (repeatable, executed on every start after the versioned ones,
// one transaction each, never recorded). A session-level advisory lock serialises concurrent instances.
package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// lockKey is an arbitrary constant identifying the migration lock ("yogurt" in hex-ish).
const lockKey int64 = 0x796f67757274

var (
	versionedRe = regexp.MustCompile(`^(\d{3,})_[A-Za-z0-9_]+\.sql$`)
	repeatRe    = regexp.MustCompile(`^R_[A-Za-z0-9_]+\.sql$`)
)

type file struct {
	name    string
	version int // 0 for repeatable
	sql     string
}

// Load reads and orders the migration files found in the root of fsys.
func Load(fsys fs.FS) (versioned, repeatable []file, err error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, nil, err
	}
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, nil, err
		}
		switch {
		case versionedRe.MatchString(e.Name()):
			v, _ := strconv.Atoi(versionedRe.FindStringSubmatch(e.Name())[1])
			if v <= 0 {
				return nil, nil, fmt.Errorf("migration %s: version must be > 0", e.Name())
			}
			if prev, dup := seen[v]; dup {
				return nil, nil, fmt.Errorf("migrations %s and %s share version %d", prev, e.Name(), v)
			}
			seen[v] = e.Name()
			versioned = append(versioned, file{e.Name(), v, string(b)})
		case repeatRe.MatchString(e.Name()):
			repeatable = append(repeatable, file{e.Name(), 0, string(b)})
		default:
			return nil, nil, fmt.Errorf("migration file %q does not match NNN_name.sql or R_name.sql", e.Name())
		}
	}
	sort.Slice(versioned, func(i, j int) bool { return versioned[i].version < versioned[j].version })
	sort.Slice(repeatable, func(i, j int) bool { return repeatable[i].name < repeatable[j].name })
	return versioned, repeatable, nil
}

// Run applies all pending migrations from fsys. It returns the number of versioned migrations applied.
func Run(ctx context.Context, db *sql.DB, fsys fs.FS, log *slog.Logger) (int, error) {
	if log == nil {
		log = slog.Default()
	}
	versioned, repeatable, err := Load(fsys)
	if err != nil {
		return 0, err
	}

	// One dedicated connection holds the advisory lock for the whole run.
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `select pg_advisory_lock($1)`, lockKey); err != nil {
		return 0, fmt.Errorf("migrate: advisory lock: %w", err)
	}
	defer func() {
		// Use a fresh context: ctx may already be cancelled.
		_, _ = conn.ExecContext(context.Background(), `select pg_advisory_unlock($1)`, lockKey)
	}()

	if _, err := conn.ExecContext(ctx, `create table if not exists public.schema_migrations (
		version    int primary key,
		name       text not null default '',
		applied_at timestamptz not null default now())`); err != nil {
		return 0, fmt.Errorf("migrate: create schema_migrations: %w", err)
	}
	// Tolerate a bare table created by the plain spec (version, applied_at only).
	if _, err := conn.ExecContext(ctx, `alter table public.schema_migrations add column if not exists name text not null default ''`); err != nil {
		return 0, err
	}

	rows, err := conn.QueryContext(ctx, `select version from public.schema_migrations`)
	if err != nil {
		return 0, err
	}
	applied := map[int]bool{}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return 0, err
		}
		applied[v] = true
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	n := 0
	for _, f := range versioned {
		if applied[f.version] {
			continue
		}
		if err := apply(ctx, conn, f, true); err != nil {
			return n, err
		}
		log.Info("migration applied", "file", f.name)
		n++
	}
	for _, f := range repeatable {
		if err := apply(ctx, conn, f, false); err != nil {
			return n, err
		}
	}
	return n, nil
}

func apply(ctx context.Context, conn *sql.Conn, f file, record bool) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if _, err := tx.ExecContext(ctx, f.sql); err != nil {
		return fmt.Errorf("migration %s: %w", f.name, err)
	}
	if record {
		if _, err := tx.ExecContext(ctx,
			`insert into public.schema_migrations (version, name) values ($1, $2)`, f.version, f.name); err != nil {
			return fmt.Errorf("migration %s: record: %w", f.name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migration %s: commit: %w", f.name, err)
	}
	return nil
}
