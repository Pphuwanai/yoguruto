package migrate_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	_ "github.com/lib/pq"

	"yoguruto/api/internal/db/dbtest"
	"yoguruto/api/internal/migrate"
	"yoguruto/api/migrations"
)

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// assertTablesOnly fails if any function, view or trigger remains in the public schema.
func assertTablesOnly(t *testing.T, db *sql.DB) {
	t.Helper()
	if n := count(t, db, `select count(*) from pg_proc p join pg_namespace n on n.oid = p.pronamespace
		where n.nspname = 'public' and not exists (select 1 from pg_depend d where d.objid = p.oid and d.deptype = 'e')`); n != 0 {
		t.Errorf("%d functions remain in public", n)
	}
	if n := count(t, db, `select count(*) from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = 'public' and c.relkind in ('v','m')`); n != 0 {
		t.Errorf("%d views remain", n)
	}
	if n := count(t, db, `select count(*) from pg_trigger t join pg_class c on c.oid = t.tgrelid
		join pg_namespace n on n.oid = c.relnamespace where n.nspname = 'public' and not t.tgisinternal`); n != 0 {
		t.Errorf("%d triggers remain", n)
	}
}

func assertSecurity(t *testing.T, db *sql.DB) {
	t.Helper()
	if n := count(t, db, `select count(*) from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where n.nspname = 'public' and c.relkind = 'r' and not c.relrowsecurity`); n != 0 {
		t.Errorf("%d tables without RLS", n)
	}
	if n := count(t, db, `select count(*) from pg_policy`); n != 0 {
		t.Errorf("%d policies", n)
	}
	for _, role := range []string{"anon", "authenticated"} {
		if n := count(t, db, `select count(*) from information_schema.role_table_grants
			where table_schema = 'public' and grantee = $1`, role); n != 0 {
			t.Errorf("%s still has %d table grants", role, n)
		}
	}
}

func assertCron(t *testing.T, db *sql.DB) {
	t.Helper()
	if n := count(t, db, `select count(*) from cron.jobs`); n != 1 {
		t.Fatalf("cron jobs = %d, want 1", n)
	}
	var name, schedule, cmd string
	if err := db.QueryRow(`select name, schedule, command from cron.jobs`).Scan(&name, &schedule, &cmd); err != nil {
		t.Fatal(err)
	}
	if name != "yoguruto-tick" || schedule != "* * * * *" ||
		!strings.Contains(cmd, "net.http_post") || !strings.Contains(cmd, "/internal/tick") ||
		!strings.Contains(cmd, "X-Cron-Secret") || strings.Contains(cmd, "cron_tick") {
		t.Errorf("unexpected cron job: %s %s %s", name, schedule, cmd)
	}
	// the command must be a runnable plain SELECT (stub net.http_post records the call)
	if _, err := db.Exec(`update app_state set api_url = 'http://x.test' where id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(cmd); err != nil {
		t.Fatalf("cron command failed: %v", err)
	}
	if n := count(t, db, `select count(*) from net.calls where url = 'http://x.test/internal/tick'`); n != 1 {
		t.Errorf("net.calls = %d, want 1", n)
	}
	var hdr string
	_ = db.QueryRow(`select headers->>'X-Cron-Secret' from net.calls order by id desc limit 1`).Scan(&hdr)
	if len(hdr) < 32 {
		t.Errorf("cron secret header too short: %q", hdr)
	}
}

func TestFreshAndIdempotent(t *testing.T) {
	db := dbtest.New(t, true)
	ctx := context.Background()
	n, err := migrate.Run(ctx, db, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := numVersioned(t); n != want {
		t.Fatalf("applied %d, want %d", n, want)
	}
	assertTablesOnly(t, db)
	assertSecurity(t, db)
	assertCron(t, db)
	if c := count(t, db, `select count(*) from branches`); c != 2 {
		t.Errorf("branches = %d, want 2", c)
	}
	if c := count(t, db, `select count(*) from settings`); c != 1 {
		t.Errorf("settings = %d", c)
	}
	if c := count(t, db, `select length(cron_secret) from app_state where id = 1`); c < 32 {
		t.Errorf("cron_secret length %d", c)
	}
	if c := count(t, db, `select count(*) from schema_migrations where version = 1`); c != 1 {
		t.Errorf("schema_migrations rows = %d", c)
	}
	// second run: nothing to apply, cron job still single, data untouched
	if _, err := db.Exec(`update branches set name = 'edited' where id = (select min(id) from branches)`); err != nil {
		t.Fatal(err)
	}
	n, err = migrate.Run(ctx, db, migrations.FS, nil)
	if err != nil || n != 0 {
		t.Fatalf("rerun: n=%d err=%v", n, err)
	}
	if c := count(t, db, `select count(*) from branches where name = 'edited'`); c != 1 {
		t.Errorf("rerun modified data")
	}
	if c := count(t, db, `select count(*) from cron.jobs`); c != 1 {
		t.Errorf("cron jobs after rerun = %d", c)
	}
}

func TestWithoutCronExtension(t *testing.T) {
	db := dbtest.New(t, false) // no stub: no roles, no cron, no net
	if _, err := migrate.Run(context.Background(), db, migrations.FS, nil); err != nil {
		t.Fatal(err)
	}
	assertTablesOnly(t, db)
}

func TestConcurrentRunsSerialise(t *testing.T) {
	db := dbtest.New(t, true)
	errc := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { _, err := migrate.Run(context.Background(), db, migrations.FS, nil); errc <- err }()
	}
	for i := 0; i < 4; i++ {
		if err := <-errc; err != nil {
			t.Error(err)
		}
	}
	if c := count(t, db, `select count(*) from schema_migrations`); c != numVersioned(t) {
		t.Errorf("schema_migrations rows = %d", c)
	}
}

func TestBadMigrationRollsBack(t *testing.T) {
	db := dbtest.New(t, false)
	fsys := fstest.MapFS{
		"001_a.sql": {Data: []byte(`create table t1 (id int);`)},
		"002_b.sql": {Data: []byte(`create table t2 (id int); select 1/0;`)},
	}
	n, err := migrate.Run(context.Background(), db, fsys, nil)
	if err == nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if c := count(t, db, `select count(*) from information_schema.tables where table_name = 't2'`); c != 0 {
		t.Error("failed migration leaked table t2")
	}
	if c := count(t, db, `select count(*) from schema_migrations`); c != 1 {
		t.Errorf("recorded %d, want 1", c)
	}
}

func TestLoadRejectsBadNames(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"badname":   {"foo.sql": {Data: []byte("select 1")}},
		"duplicate": {"001_a.sql": {Data: []byte("select 1")}, "001_b.sql": {Data: []byte("select 1")}},
	} {
		if _, _, err := migrate.Load(fsys); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestUpgradeFromLegacySetup(t *testing.T) {
	db := dbtest.New(t, true)
	legacy, err := os.ReadFile("testdata/legacy_setup.sql")
	if err != nil {
		t.Fatal(err)
	}
	dbtest.LoadLegacy(t, db, string(legacy))
	if n := count(t, db, `select count(*) from pg_proc p join pg_namespace n on n.oid = p.pronamespace where n.nspname = 'public'`); n < 20 {
		t.Fatalf("legacy install has only %d functions", n)
	}

	// legacy data
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`insert into employees (name, nickname, emp_type, hourly_rate, pin_hash) values ('Somchai', 'Chai', 'part_time', 50, 'pinhash1')`)
	mustExec(`insert into employees (name, emp_type, monthly_salary, late_rate_per_min) values ('Malee', 'full_time', 15000, 2)`)
	mustExec(`insert into devices (employee_id, token_hash) values (1, 'tokhash1')`)
	mustExec(`insert into push_subscriptions (device_id, employee_id, endpoint, p256dh, auth) values (1, 1, 'https://push.example/1', 'k', 'a')`)
	mustExec(`insert into shifts (employee_id, work_date, start_time, end_time, branch_id) values (1, '2026-12-21', '10:00', '19:00', 1)`)
	mustExec(`insert into attendance (employee_id, work_date, check_in_at, branch_id) values (1, '2026-12-21', '2026-12-21 10:05+07', 1)`)
	mustExec(`insert into checkin_requests (employee_id, work_date, requested_time, reason) values (2, '2026-12-20', '09:00', 'forgot')`)
	mustExec(`insert into owners (email, password_hash) values ('boss@example.com', '$2a$10$legacybcrypthashlegacybcrypthashlegacybcrypthashlegacy')`)
	mustExec(`insert into owner_sessions (token_hash, owner_id, expires_at) values ('sess1', 1, now() + interval '5 days')`)
	mustExec(`update branches set name = 'Renamed branch' where id = 1`)
	mustExec(`update settings set grace_minutes = 7, api_url = 'https://api.example.com', last_push_result = 'ok 3'`)
	mustExec(`update app_secrets set vapid_public = 'PUB', vapid_private_jwk = '{"kty":"EC"}'`)
	var oldSecret string
	if err := db.QueryRow(`select cron_secret from app_secrets`).Scan(&oldSecret); err != nil {
		t.Fatal(err)
	}
	mustExec(`insert into pin_attempts (ok) values (false)`)

	n, err := migrate.Run(context.Background(), db, migrations.FS, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != numVersioned(t) {
		t.Fatalf("applied %d", n)
	}
	assertTablesOnly(t, db)
	assertSecurity(t, db)

	// data preserved
	checks := map[string]int{
		`select count(*) from employees where name in ('Somchai','Malee')`:         2,
		`select count(*) from employees where pin_hash = 'pinhash1'`:               1,
		`select count(*) from devices where token_hash = 'tokhash1'`:               1,
		`select count(*) from push_subscriptions`:                                  1,
		`select count(*) from shifts where start_time = '10:00'`:                   1,
		`select count(*) from attendance where status = 'approved'`:                1,
		`select count(*) from checkin_requests where status = 'pending'`:           1,
		`select count(*) from owners where email = 'boss@example.com'`:             1,
		`select count(*) from owner_sessions`:                                      1,
		`select count(*) from branches where name = 'Renamed branch'`:              1,
		`select count(*) from branches`:                                            2,
		`select count(*) from settings where grace_minutes = 7`:                    1,
		`select count(*) from app_state where api_url = 'https://api.example.com'`: 1,
		`select count(*) from app_state where vapid_public = 'PUB'`:                1,
		`select count(*) from app_state where vapid_private_jwk->>'kty' = 'EC'`:    1,
		`select count(*) from app_state where last_push_result = 'ok 3'`:           1,
		`select count(*) from information_schema.tables where table_name in ('app_secrets','notify_outbox','pin_attempts','owner_login_attempts','admins')`: 0,
		`select count(*) from information_schema.columns where table_name = 'settings' and column_name = 'api_url'`:                                         0,
		`select count(*) from information_schema.columns where table_name = 'shifts' and column_name = 'start_notified_at'`:                                 0,
	}
	for q, want := range checks {
		if got := count(t, db, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	var secret string
	if err := db.QueryRow(`select cron_secret from app_state`).Scan(&secret); err != nil || secret != oldSecret {
		t.Errorf("cron secret not preserved: %q vs %q (%v)", secret, oldSecret, err)
	}
	assertCron(t, db) // also proves the legacy 'select public.cron_tick()' job was replaced

	// new constraints work on upgraded data
	if _, err := db.Exec(`insert into notifications (employee_id, work_date, kind, title, body) values (1, '2026-12-21', 'start', 't', 'b')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`insert into notifications (employee_id, work_date, kind, title, body) values (1, '2026-12-21', 'start', 't', 'b')`); err == nil {
		t.Error("duplicate notification accepted")
	}
	if _, err := db.Exec(`insert into notifications (employee_id, work_date, kind, title, body) values (1, null, 'test', 't', 'b'), (1, null, 'test', 't', 'b')`); err != nil {
		t.Errorf("two test notifications rejected: %v", err)
	}
	if _, err := db.Exec(`insert into notifications (employee_id, work_date, kind, title, body) values (1, null, 'start', 't', 'b')`); err == nil {
		t.Error("start notification without date accepted")
	}
}

// numVersioned is the number of NNN_*.sql files shipped in migrations.FS.
func numVersioned(t *testing.T) int {
	t.Helper()
	v, _, err := migrate.Load(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	return len(v)
}
