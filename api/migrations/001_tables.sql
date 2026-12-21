-- 001: tables only. No functions, views or triggers live in the database; all logic is in Go.
-- Safe on a fresh database AND on a database that ran the legacy supabase/setup.sql.
-- (DO blocks below are anonymous one-shot statements, not stored functions.)

-- ---------------------------------------------------------------------
-- 1. Tables (create if absent; legacy tables of the same name are reconciled further down)
-- ---------------------------------------------------------------------
create table if not exists public.settings (
  id                      int primary key default 1 check (id = 1),
  shop_name               text    not null default 'Yoguruto',
  grace_minutes           int     not null default 0   check (grace_minutes between 0 and 120),
  notify_before_minutes   int     not null default 30  check (notify_before_minutes between 5 and 180),
  standard_minutes        int     not null default 540 check (standard_minutes between 60 and 1440),
  ot_multiplier           numeric not null default 1.5 check (ot_multiplier >= 1),
  ft_days_per_month       numeric not null default 30  check (ft_days_per_month > 0),
  ft_hours_per_day        numeric not null default 8   check (ft_hours_per_day > 0),
  break_minutes           int     not null default 60  check (break_minutes between 0 and 240),
  break_min_shift_minutes int     not null default 360 check (break_min_shift_minutes between 0 and 1440),
  updated_at              timestamptz not null default now()
);

create table if not exists public.app_state (
  id                int primary key default 1 check (id = 1),
  api_url           text,
  vapid_public      text,
  vapid_private_jwk jsonb,
  cron_secret       text not null
                    default (replace(gen_random_uuid()::text, '-', '') || replace(gen_random_uuid()::text, '-', '')),
  last_tick_at      timestamptz,
  last_push_at      timestamptz,
  last_push_result  text,
  created_at        timestamptz not null default now()
);

create table if not exists public.branches (
  id       serial primary key,
  name     text not null,
  lat      double precision not null check (lat between -90 and 90),
  lng      double precision not null check (lng between -180 and 180),
  radius_m int  not null default 150 check (radius_m between 30 and 2000),
  active   boolean not null default true,
  sort     int  not null default 0
);

create table if not exists public.employees (
  id                serial primary key,
  name              text not null check (btrim(name) <> ''),
  nickname          text,
  emp_type          text not null default 'part_time' check (emp_type in ('part_time','full_time')),
  hourly_rate       numeric(10,2) not null default 0 check (hourly_rate >= 0),
  monthly_salary    numeric(12,2) not null default 0 check (monthly_salary >= 0),
  late_rate_per_min numeric(10,2) not null default 0 check (late_rate_per_min >= 0),
  home_branch_id    int references public.branches(id) on delete set null,
  active            boolean not null default true,
  pin_hash          text,
  pin_issued_at     timestamptz,
  created_at        timestamptz not null default now()
);
create unique index if not exists employees_pin_hash_uq on public.employees(pin_hash) where pin_hash is not null;

create table if not exists public.devices (
  id           serial primary key,
  employee_id  int not null references public.employees(id) on delete cascade,
  token_hash   text not null unique,
  user_agent   text,
  created_at   timestamptz not null default now(),
  last_seen_at timestamptz,
  revoked_at   timestamptz
);
create index if not exists devices_employee_idx on public.devices(employee_id);

create table if not exists public.push_subscriptions (
  id          serial primary key,
  device_id   int not null references public.devices(id) on delete cascade,
  employee_id int not null references public.employees(id) on delete cascade,
  endpoint    text not null unique,
  p256dh      text not null,
  auth        text not null,
  created_at  timestamptz not null default now()
);
create index if not exists push_subscriptions_employee_idx on public.push_subscriptions(employee_id);
create index if not exists push_subscriptions_device_idx on public.push_subscriptions(device_id);

create table if not exists public.shifts (
  id          serial primary key,
  employee_id int  not null references public.employees(id) on delete cascade,
  work_date   date not null,
  start_time  time not null,
  end_time    time not null,
  branch_id   int references public.branches(id) on delete set null,
  note        text,
  created_at  timestamptz not null default now(),
  unique (employee_id, work_date),
  check (end_time > start_time)
);
create index if not exists shifts_date_idx on public.shifts(work_date);

create table if not exists public.attendance (
  id          serial primary key,
  employee_id int  not null references public.employees(id) on delete cascade,
  work_date   date not null,
  check_in_at timestamptz not null,
  status      text not null default 'approved' check (status in ('approved','pending','rejected')),
  source      text not null default 'gps' check (source in ('gps','request','admin')),
  branch_id   int references public.branches(id) on delete set null,
  lat         double precision,
  lng         double precision,
  accuracy_m  double precision,
  distance_m  double precision,
  device_id   int references public.devices(id) on delete set null,
  note        text,
  decided_at  timestamptz,
  created_at  timestamptz not null default now(),
  unique (employee_id, work_date)
);
create index if not exists attendance_date_idx on public.attendance(work_date);
create index if not exists attendance_status_idx on public.attendance(status) where status = 'pending';

create table if not exists public.checkin_requests (
  id             serial primary key,
  employee_id    int  not null references public.employees(id) on delete cascade,
  work_date      date not null,
  requested_time time not null,
  reason         text,
  status         text not null default 'pending' check (status in ('pending','approved','rejected')),
  created_at     timestamptz not null default now(),
  decided_at     timestamptz
);
create unique index if not exists checkin_requests_pending_uq
  on public.checkin_requests(employee_id, work_date) where status = 'pending';

-- Push messages. start/end reminders are keyed by (employee, work_date, kind) so each is queued once;
-- 'test' rows have work_date NULL (NULLs never collide in the unique constraint).
create table if not exists public.notifications (
  id          bigserial primary key,
  employee_id int  not null references public.employees(id) on delete cascade,
  work_date   date,
  kind        text not null check (kind in ('start','end','test')),
  title       text not null,
  body        text not null,
  created_at  timestamptz not null default now(),
  sent_at     timestamptz,
  result      text,
  unique (employee_id, work_date, kind),
  check ((kind = 'test') = (work_date is null))
);
create index if not exists notifications_unsent_idx on public.notifications(created_at) where sent_at is null;

create table if not exists public.owners (
  id            serial primary key,
  email         text not null unique check (email = lower(email)),
  password_hash text not null,
  created_at    timestamptz not null default now()
);

create table if not exists public.owner_sessions (
  token_hash  text primary key,
  owner_id    int not null references public.owners(id) on delete cascade,
  created_at  timestamptz not null default now(),
  expires_at  timestamptz not null,
  last_seen_at timestamptz not null default now()
);
create index if not exists owner_sessions_owner_idx on public.owner_sessions(owner_id);

create table if not exists public.auth_attempts (
  id   bigserial primary key,
  kind text not null check (kind in ('pin','owner')),
  key  text not null default '',
  ok   boolean not null,
  at   timestamptz not null default now()
);
create index if not exists auth_attempts_idx on public.auth_attempts(kind, key, at);

-- ---------------------------------------------------------------------
-- 2. Upgrade from the legacy setup.sql: carry over state, then drop all logic
-- ---------------------------------------------------------------------
insert into public.settings (id) values (1) on conflict do nothing;
insert into public.app_state (id) values (1) on conflict do nothing;

do $$
begin
  -- settings: add columns that very old installs lack, move runtime state to app_state
  alter table public.settings add column if not exists break_minutes int not null default 60;
  alter table public.settings add column if not exists break_min_shift_minutes int not null default 360;

  if exists (select 1 from information_schema.columns
              where table_schema = 'public' and table_name = 'settings' and column_name = 'api_url') then
    execute 'update public.app_state a set api_url = s.api_url, last_tick_at = s.last_cron_at,
                    last_push_at = s.last_push_at, last_push_result = s.last_push_result
               from public.settings s where a.id = 1 and s.id = 1';
  end if;
  if exists (select 1 from information_schema.tables where table_schema = 'public' and table_name = 'app_secrets') then
    execute 'update public.app_state a set vapid_public = s.vapid_public, vapid_private_jwk = s.vapid_private_jwk,
                    cron_secret = coalesce(s.cron_secret, a.cron_secret)
               from public.app_secrets s where a.id = 1 and s.id = 1';
  end if;
end $$;

-- views, then every function (and with them the legacy trigger); extension-owned functions are left alone
drop view if exists public.v_day_calc cascade;
do $$
declare r record;
begin
  for r in
    select p.oid::regprocedure::text as sig
      from pg_proc p
      join pg_namespace n on n.oid = p.pronamespace
     where n.nspname = 'public'
       and p.prokind in ('f', 'p')
       and not exists (select 1 from pg_depend d where d.objid = p.oid and d.deptype = 'e')
  loop
    execute 'drop routine if exists ' || r.sig || ' cascade';
  end loop;
  for r in
    select c.relname from pg_class c join pg_namespace n on n.oid = c.relnamespace
     where n.nspname = 'public' and c.relkind in ('v', 'm')
  loop
    execute format('drop view if exists public.%I cascade', r.relname);
  end loop;
end $$;

-- legacy columns/tables that no longer exist (transient data is not carried over)
alter table public.settings   drop column if exists api_url;
alter table public.settings   drop column if exists last_cron_at;
alter table public.settings   drop column if exists last_push_at;
alter table public.settings   drop column if exists last_push_result;
alter table public.settings   drop column if exists project_url;
alter table public.shifts     drop column if exists start_notified_at;
alter table public.attendance drop column if exists end_notified_at;
drop table if exists public.app_secrets;
drop table if exists public.notify_outbox;
drop table if exists public.pin_attempts;
drop table if exists public.owner_login_attempts;
drop table if exists public.admins cascade;

-- ---------------------------------------------------------------------
-- 3. Seed
-- ---------------------------------------------------------------------
insert into public.branches (name, lat, lng, radius_m, sort)
select v.* from (values
  ('สาขา 1',            13.848560::float8,  100.478406::float8,  150, 1),
  ('The Walk ราชพฤกษ์', 13.8202415::float8, 100.4499195::float8, 150, 2)
) as v(name, lat, lng, radius_m, sort)
where not exists (select 1 from public.branches);

-- ---------------------------------------------------------------------
-- 4. Security: RLS on, no policies, nothing for anon/authenticated (Go connects as the owner)
-- ---------------------------------------------------------------------
do $$
declare t text; r text;
begin
  foreach t in array array['schema_migrations','settings','app_state','branches','employees','devices',
                           'push_subscriptions','shifts','attendance','checkin_requests','notifications',
                           'owners','owner_sessions','auth_attempts'] loop
    execute format('alter table public.%I enable row level security', t);
  end loop;
  foreach r in array array['anon', 'authenticated'] loop
    continue when not exists (select 1 from pg_roles where rolname = r);
    execute format('revoke all on all tables in schema public from %I', r);
    execute format('revoke all on all sequences in schema public from %I', r);
    execute format('revoke all on all routines in schema public from %I', r);
    execute format('alter default privileges in schema public revoke all on tables from %I', r);
    execute format('alter default privileges in schema public revoke all on sequences from %I', r);
    execute format('alter default privileges in schema public revoke execute on functions from %I', r);
  end loop;
end $$;
