-- =====================================================================
--  Yoguruto Check-in : ติดตั้งฐานข้อมูล
--  วิธีใช้: Supabase > SQL Editor > New query > วางทั้งไฟล์ > กด Run
--  รันซ้ำได้ ไม่ลบข้อมูลเดิม (ใช้อัปเกรดจากรุ่น Supabase Auth ได้)
--  ฐานข้อมูลนี้ใช้ผ่าน Go API เท่านั้น (api/) ไม่เปิด REST API ของ Supabase
-- =====================================================================

create extension if not exists pgcrypto with schema extensions;

-- เปิด pg_cron / pg_net (ตัวตั้งเวลา + ตัวเรียก Go API)
do $$ begin
  create extension if not exists pg_cron with schema pg_catalog;  -- @supabase-only
exception when others then raise notice 'pg_cron: %', sqlerrm; end $$;
do $$ begin
  create extension if not exists pg_net;  -- @supabase-only
exception when others then raise notice 'pg_net: %', sqlerrm; end $$;

-- ---------------------------------------------------------------------
-- ตาราง
-- ---------------------------------------------------------------------
create table if not exists public.settings (
  id                    int primary key default 1 check (id = 1),
  shop_name             text    not null default 'Yoguruto',
  grace_minutes         int     not null default 0  check (grace_minutes between 0 and 120),
  notify_before_minutes int     not null default 30 check (notify_before_minutes between 5 and 180),
  standard_minutes      int     not null default 540 check (standard_minutes between 60 and 1440), -- 9 ชม. รวมพัก
  ot_multiplier         numeric not null default 1.5 check (ot_multiplier >= 1),
  ft_days_per_month     numeric not null default 30  check (ft_days_per_month > 0),
  ft_hours_per_day      numeric not null default 8   check (ft_hours_per_day > 0),
  break_minutes         int     not null default 60  check (break_minutes between 0 and 240),          -- พักไม่จ่ายเงิน
  break_min_shift_minutes int   not null default 360 check (break_min_shift_minutes between 0 and 1440), -- หักพักเมื่อกะยาวตั้งแต่
  api_url               text,
  last_cron_at          timestamptz,
  last_push_at          timestamptz,
  last_push_result      text,
  updated_at            timestamptz not null default now()
);
alter table public.settings add column if not exists break_minutes int not null default 60;
alter table public.settings add column if not exists break_min_shift_minutes int not null default 360;
alter table public.settings add column if not exists api_url text;
alter table public.settings drop column if exists project_url;
insert into public.settings (id) values (1) on conflict do nothing;

create table if not exists public.app_secrets (
  id                int primary key default 1 check (id = 1),
  vapid_public      text,
  vapid_private_jwk jsonb,
  cron_secret       text not null default encode(extensions.gen_random_bytes(24), 'hex'),
  created_at        timestamptz not null default now()
);
alter table public.app_secrets add column if not exists cron_secret text not null default encode(extensions.gen_random_bytes(24), 'hex');
insert into public.app_secrets (id) values (1) on conflict do nothing;

create table if not exists public.branches (
  id        serial primary key,
  name      text not null,
  lat       double precision not null check (lat between -90 and 90),
  lng       double precision not null check (lng between -180 and 180),
  radius_m  int  not null default 150 check (radius_m between 30 and 2000),
  active    boolean not null default true,
  sort      int  not null default 0
);
insert into public.branches (name, lat, lng, radius_m, sort)
select v.* from (values
  ('สาขา 1',            13.848560::float8,  100.478406::float8,  150, 1),
  ('The Walk ราชพฤกษ์', 13.8202415::float8, 100.4499195::float8, 150, 2)
) as v(name, lat, lng, radius_m, sort)
where not exists (select 1 from public.branches);

create table if not exists public.employees (
  id                serial primary key,
  name              text not null,
  nickname          text,
  emp_type          text not null default 'part_time' check (emp_type in ('part_time','full_time')),
  hourly_rate       numeric(10,2) not null default 0 check (hourly_rate >= 0),       -- part-time บาท/ชม.
  monthly_salary    numeric(12,2) not null default 0 check (monthly_salary >= 0),    -- ประจำ บาท/เดือน
  late_rate_per_min numeric(10,2) not null default 0 check (late_rate_per_min >= 0), -- ประจำ หักสาย บาท/นาที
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

create table if not exists public.shifts (
  id                serial primary key,
  employee_id       int  not null references public.employees(id) on delete cascade,
  work_date         date not null,
  start_time        time not null,
  end_time          time not null,
  branch_id         int references public.branches(id) on delete set null,
  note              text,
  start_notified_at timestamptz,
  created_at        timestamptz not null default now(),
  unique (employee_id, work_date),
  check (end_time > start_time)
);
create index if not exists shifts_date_idx on public.shifts(work_date);

create table if not exists public.attendance (
  id              serial primary key,
  employee_id     int  not null references public.employees(id) on delete cascade,
  work_date       date not null,
  check_in_at     timestamptz not null,
  status          text not null default 'approved' check (status in ('approved','pending','rejected')),
  source          text not null default 'gps' check (source in ('gps','request','admin')),
  branch_id       int references public.branches(id) on delete set null,
  lat             double precision,
  lng             double precision,
  accuracy_m      double precision,
  distance_m      double precision,
  device_id       int references public.devices(id) on delete set null,
  note            text,
  end_notified_at timestamptz,
  decided_at      timestamptz,
  created_at      timestamptz not null default now(),
  unique (employee_id, work_date)
);
create index if not exists attendance_date_idx on public.attendance(work_date);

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

create table if not exists public.notify_outbox (
  id          bigserial primary key,
  employee_id int  not null references public.employees(id) on delete cascade,
  kind        text not null,
  title       text not null,
  body        text not null,
  created_at  timestamptz not null default now(),
  sent_at     timestamptz,
  result      text
);
create index if not exists notify_outbox_unsent_idx on public.notify_outbox(created_at) where sent_at is null;

create table if not exists public.pin_attempts (
  id bigserial primary key,
  at timestamptz not null default now(),
  ok boolean not null
);

-- เจ้าของร้าน: ล็อกอินด้วยอีเมล+รหัสผ่านผ่าน Go API (ไม่ใช้ Supabase Auth)
create table if not exists public.owners (
  id            serial primary key,
  email         text not null unique check (email = lower(email)),
  password_hash text not null,
  created_at    timestamptz not null default now()
);

create table if not exists public.owner_sessions (
  token_hash   text primary key,
  owner_id     int not null references public.owners(id) on delete cascade,
  created_at   timestamptz not null default now(),
  expires_at   timestamptz not null,
  last_seen_at timestamptz not null default now()
);
create index if not exists owner_sessions_owner_idx on public.owner_sessions(owner_id);

create table if not exists public.owner_login_attempts (
  id    bigserial primary key,
  at    timestamptz not null default now(),
  email text,
  ok    boolean not null
);
create index if not exists owner_login_attempts_idx on public.owner_login_attempts(email, at);

-- ล้างของเดิมที่พึ่ง Supabase Auth (รันซ้ำบนระบบเก่าได้)
do $$
declare t text;
begin
  foreach t in array array['settings','branches','employees','devices','push_subscriptions','shifts',
                           'attendance','checkin_requests','notify_outbox'] loop
    execute format('drop policy if exists admin_all on public.%I', t);
  end loop;
end $$;
drop table if exists public.admins cascade;
drop function if exists public.is_admin() cascade;
drop function if exists public._require_admin() cascade;
drop function if exists public.admin_claim() cascade;
drop function if exists public.admin_set_vapid(text, jsonb) cascade;
drop function if exists public.admin_set_project_url(text) cascade;

-- ---------------------------------------------------------------------
-- ฟังก์ชันช่วย
-- ---------------------------------------------------------------------
create or replace function public.bkk_today() returns date
language sql stable set search_path = public as
$$ select (now() at time zone 'Asia/Bangkok')::date $$;

create or replace function public.local_ts(d date, t time) returns timestamptz
language sql immutable set search_path = public as
$$ select (d + t) at time zone 'Asia/Bangkok' $$;

create or replace function public.haversine_m(lat1 float8, lng1 float8, lat2 float8, lng2 float8)
returns float8 language sql immutable set search_path = public as $$
  select 2 * 6371000 * asin(sqrt(
    power(sin(radians(lat2 - lat1) / 2), 2) +
    cos(radians(lat1)) * cos(radians(lat2)) * power(sin(radians(lng2 - lng1) / 2), 2)
  ))
$$;

-- หาพนักงานจาก token ของเครื่อง (คืน null ถ้าเครื่องถูกยกเลิก)
create or replace function public._device(p_token text)
returns table (device_id int, employee_id int)
language plpgsql security definer set search_path = public, extensions as $$
begin
  if p_token is null or length(p_token) < 32 then return; end if;
  return query
    update public.devices d set last_seen_at = now()
    from public.employees e
    where d.token_hash = encode(digest(p_token, 'sha256'), 'hex')
      and d.revoked_at is null
      and e.id = d.employee_id and e.active
    returning d.id, d.employee_id;
end $$;

-- ---------------------------------------------------------------------
-- ตัวคำนวณรายวัน (ใช้ที่เดียว ทั้งหน้าพนักงาน หน้าเจ้าของ และแจ้งเตือน)
--   เลิกงาน = เวลาสิ้นกะ (ถ้าไม่มีกะ = เช็คอิน + 9 ชม. เพื่อแสดงผล/แจ้งเตือนเท่านั้น)
--   สาย     = นาทีหลังเวลาเข้ากะ ถ้าเกินผ่อนผันนับเต็ม ถ้าไม่เกินนับ 0
--   OT      = ส่วนของกะที่เกิน 9 ชม. รวมพัก (standard_minutes) สายหักจากชั่วโมงปกติก่อน
--   ปกติ    = จากเวลาเริ่มจริง (มาก่อนนับจากเวลากะ) ถึงชั่วโมงที่ 9 ลบพัก 1 ชม.
--             (หักพักเฉพาะกะที่ยาวตั้งแต่ break_min_shift_minutes)
--   ทำงาน   = ปกติ + OT (ชั่วโมงที่ได้เงิน)
-- ---------------------------------------------------------------------
drop view if exists public.v_day_calc;
create view public.v_day_calc with (security_invoker = true) as
select
  a.id            as attendance_id,
  a.employee_id,
  a.work_date,
  a.check_in_at,
  a.status,
  a.source,
  a.branch_id,
  a.end_notified_at,
  s.id            as shift_id,
  s.start_time,
  s.end_time,
  e.emp_type,
  t.start_ts,
  t.end_ts,
  round(coalesce(t.sched_min, 0), 2)              as sched_min,
  br.break_min,
  l.late_raw_min,
  l.late_min,
  round(p.reg_min + w.ot_min, 2)                  as worked_min,
  round(w.ot_min, 2)                              as ot_min,
  round(p.reg_min, 2)                             as reg_min,
  -- เงินรายวัน (ยังไม่ปัดเศษ)
  case when e.emp_type = 'part_time' then p.reg_min / 60.0 * e.hourly_rate else 0 end           as pay_regular,
  case when e.emp_type = 'part_time'
       then w.ot_min / 60.0 * e.hourly_rate * st.ot_multiplier
       else w.ot_min / 60.0 * (e.monthly_salary / st.ft_days_per_month / st.ft_hours_per_day) * st.ot_multiplier
  end                                                                                          as pay_ot,
  case when e.emp_type = 'full_time' then l.late_min * e.late_rate_per_min else 0 end          as late_deduct
from public.attendance a
join public.employees e on e.id = a.employee_id
cross join public.settings st
left join public.shifts s on s.employee_id = a.employee_id and s.work_date = a.work_date
cross join lateral (
  select
    case when s.id is not null then public.local_ts(a.work_date, s.start_time) end                as start_ts,
    case when s.id is not null then public.local_ts(a.work_date, s.end_time)
         else a.check_in_at + make_interval(mins => st.standard_minutes) end                       as end_ts,
    case when s.id is not null
         then extract(epoch from (public.local_ts(a.work_date, s.end_time) - public.local_ts(a.work_date, s.start_time))) / 60.0
    end                                                                                            as sched_min
) t
cross join lateral (
  select case when t.sched_min is not null and t.sched_min >= st.break_min_shift_minutes
              then st.break_minutes else 0 end as break_min
) br
cross join lateral (
  select
    case when t.start_ts is null then 0
         else greatest(0, floor(extract(epoch from (a.check_in_at - t.start_ts)) / 60.0))::int end as late_raw_min
) l0
cross join lateral (
  select l0.late_raw_min,
         case when l0.late_raw_min > st.grace_minutes then l0.late_raw_min else 0 end as late_min
) l
cross join lateral (
  select
    case when t.start_ts is null then 0
         else greatest(0, extract(epoch from (t.end_ts - (t.start_ts + make_interval(mins => l.late_min)))) / 60.0) end as span_min,
    case when t.start_ts is null then 0
         else greatest(0, extract(epoch from (t.end_ts - greatest(t.start_ts + make_interval(mins => l.late_min),
                                                                   t.start_ts + make_interval(mins => st.standard_minutes)))) / 60.0) end as ot_min
) w
cross join lateral (
  select greatest(0, w.span_min - w.ot_min - br.break_min) as reg_min
) p;

-- ---------------------------------------------------------------------
-- Trigger: แก้เวลากะ -> ส่งแจ้งเตือนใหม่ตามเวลาใหม่
-- ---------------------------------------------------------------------
create or replace function public.trg_shift_changed() returns trigger
language plpgsql security definer set search_path = public as $$
begin
  if tg_op = 'UPDATE' and (new.start_time is distinct from old.start_time or new.work_date is distinct from old.work_date) then
    new.start_notified_at := null;
  end if;
  if tg_op = 'INSERT' or new.end_time is distinct from old.end_time or new.work_date is distinct from old.work_date then
    update public.attendance set end_notified_at = null
     where employee_id = new.employee_id and work_date = new.work_date;
  end if;
  return new;
end $$;
drop trigger if exists shifts_changed on public.shifts;
create trigger shifts_changed before insert or update on public.shifts
for each row execute function public.trg_shift_changed();

-- =====================================================================
-- RPC ฝั่งพนักงาน (เรียกด้วย token ของเครื่อง ไม่ต้องล็อกอิน)
-- =====================================================================
create or replace function public.get_vapid_public_key() returns text
language sql stable security definer set search_path = public as
$$ select vapid_public from public.app_secrets where id = 1 $$;

create or replace function public.emp_activate(p_pin text, p_user_agent text default null)
returns json language plpgsql security definer set search_path = public, extensions as $$
declare
  v_emp   public.employees;
  v_token text;
  v_fail  int;
begin
  select count(*) into v_fail from public.pin_attempts where not ok and at > now() - interval '15 minutes';
  if v_fail >= 10 then
    return json_build_object('ok', false, 'error', 'ใส่ PIN ผิดหลายครั้งเกินไป กรุณารอ 15 นาที');
  end if;

  select * into v_emp from public.employees
   where pin_hash = encode(digest(coalesce(trim(p_pin), ''), 'sha256'), 'hex') and active;
  if not found then
    insert into public.pin_attempts (ok) values (false);
    return json_build_object('ok', false, 'error', 'PIN ไม่ถูกต้อง หรือถูกใช้ไปแล้ว');
  end if;

  -- 1 คน ใช้ได้ 1 เครื่อง: ยกเลิกเครื่องเก่า
  update public.devices set revoked_at = now() where employee_id = v_emp.id and revoked_at is null;
  delete from public.push_subscriptions where employee_id = v_emp.id;

  v_token := encode(gen_random_bytes(32), 'hex');
  insert into public.devices (employee_id, token_hash, user_agent)
  values (v_emp.id, encode(digest(v_token, 'sha256'), 'hex'), left(p_user_agent, 300));

  update public.employees set pin_hash = null where id = v_emp.id;  -- PIN ใช้ได้ครั้งเดียว
  insert into public.pin_attempts (ok) values (true);

  return json_build_object('ok', true, 'token', v_token,
    'employee', json_build_object('id', v_emp.id, 'name', v_emp.name, 'nickname', v_emp.nickname));
end $$;

create or replace function public.emp_me(p_token text)
returns json language plpgsql security definer set search_path = public as $$
declare
  v_dev   record;
  v_emp   public.employees;
  v_today date := public.bkk_today();
  v_st    public.settings;
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  select * into v_emp from public.employees where id = v_dev.employee_id;
  select * into v_st from public.settings where id = 1;

  return json_build_object(
    'ok', true,
    'now', now(),
    'today', v_today,
    'employee', json_build_object('id', v_emp.id, 'name', v_emp.name, 'nickname', v_emp.nickname, 'emp_type', v_emp.emp_type),
    'settings', json_build_object('grace_minutes', v_st.grace_minutes, 'notify_before_minutes', v_st.notify_before_minutes,
                                  'standard_minutes', v_st.standard_minutes, 'shop_name', v_st.shop_name),
    'branches', coalesce((select json_agg(json_build_object('id', b.id, 'name', b.name, 'lat', b.lat, 'lng', b.lng, 'radius_m', b.radius_m) order by b.sort, b.id)
                            from public.branches b where b.active), '[]'::json),
    'shift_today', (select json_build_object('work_date', s.work_date, 'start_time', s.start_time, 'end_time', s.end_time,
                                             'branch_name', b.name)
                      from public.shifts s left join public.branches b on b.id = s.branch_id
                     where s.employee_id = v_emp.id and s.work_date = v_today),
    'attendance_today', (select json_build_object('id', c.attendance_id, 'check_in_at', c.check_in_at, 'status', c.status,
                                                  'source', c.source, 'branch_name', b.name, 'late_min', c.late_min,
                                                  'expected_end', c.end_ts, 'has_shift', c.shift_id is not null)
                           from public.v_day_calc c left join public.branches b on b.id = c.branch_id
                          where c.employee_id = v_emp.id and c.work_date = v_today),
    'upcoming', coalesce((select json_agg(json_build_object('work_date', s.work_date, 'start_time', s.start_time,
                                                            'end_time', s.end_time, 'branch_name', b.name) order by s.work_date)
                            from public.shifts s left join public.branches b on b.id = s.branch_id
                           where s.employee_id = v_emp.id and s.work_date between v_today and v_today + 13), '[]'::json),
    'requests', coalesce((select json_agg(r order by r.work_date desc) from (
                            select id, work_date, requested_time, reason, status, created_at
                              from public.checkin_requests
                             where employee_id = v_emp.id and created_at > now() - interval '45 days'
                             order by work_date desc limit 10) r), '[]'::json),
    'push_enabled', exists (select 1 from public.push_subscriptions where device_id = v_dev.device_id)
  );
end $$;

create or replace function public.emp_check_in(p_token text, p_lat float8, p_lng float8, p_accuracy float8 default null)
returns json language plpgsql security definer set search_path = public as $$
declare
  v_dev    record;
  v_today  date := public.bkk_today();
  v_branch record;
  v_shift  public.shifts;
  v_status text;
  v_id     int;
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  if p_lat is null or p_lng is null then
    return json_build_object('ok', false, 'error', 'ไม่พบตำแหน่ง GPS');
  end if;
  if exists (select 1 from public.attendance where employee_id = v_dev.employee_id and work_date = v_today) then
    return json_build_object('ok', false, 'error', 'วันนี้เช็คอินไปแล้ว');
  end if;

  select b.id, b.name, b.radius_m, public.haversine_m(p_lat, p_lng, b.lat, b.lng) as dist
    into v_branch
    from public.branches b where b.active
   order by public.haversine_m(p_lat, p_lng, b.lat, b.lng) - b.radius_m
   limit 1;
  if v_branch.id is null then
    return json_build_object('ok', false, 'error', 'ยังไม่ได้ตั้งค่าสาขา');
  end if;
  if v_branch.dist > v_branch.radius_m then
    return json_build_object('ok', false, 'error', 'out_of_range',
      'branch_name', v_branch.name, 'distance_m', round(v_branch.dist::numeric), 'radius_m', v_branch.radius_m);
  end if;

  select * into v_shift from public.shifts where employee_id = v_dev.employee_id and work_date = v_today;
  v_status := case when v_shift.id is null then 'pending' else 'approved' end;

  insert into public.attendance (employee_id, work_date, check_in_at, status, source, branch_id,
                                 lat, lng, accuracy_m, distance_m, device_id)
  values (v_dev.employee_id, v_today, now(), v_status, 'gps', v_branch.id,
          p_lat, p_lng, p_accuracy, v_branch.dist, v_dev.device_id)
  on conflict (employee_id, work_date) do nothing
  returning id into v_id;
  if v_id is null then
    return json_build_object('ok', false, 'error', 'วันนี้เช็คอินไปแล้ว');
  end if;

  return json_build_object('ok', true, 'status', v_status, 'branch_name', v_branch.name,
                           'distance_m', round(v_branch.dist::numeric));
end $$;

create or replace function public.emp_request_forgot(p_token text, p_date date, p_time time, p_reason text)
returns json language plpgsql security definer set search_path = public as $$
declare
  v_dev   record;
  v_today date := public.bkk_today();
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  if p_date is null or p_time is null then
    return json_build_object('ok', false, 'error', 'กรุณาระบุวันและเวลา');
  end if;
  if p_date > v_today or p_date < v_today - 14 then
    return json_build_object('ok', false, 'error', 'ขอย้อนหลังได้ไม่เกิน 14 วัน และห้ามเป็นวันล่วงหน้า');
  end if;
  if public.local_ts(p_date, p_time) > now() then
    return json_build_object('ok', false, 'error', 'เวลาที่ขอยังมาไม่ถึง');
  end if;
  if exists (select 1 from public.attendance where employee_id = v_dev.employee_id and work_date = p_date and status <> 'rejected') then
    return json_build_object('ok', false, 'error', 'วันนั้นมีการเช็คอินอยู่แล้ว');
  end if;
  if exists (select 1 from public.checkin_requests where employee_id = v_dev.employee_id and work_date = p_date and status = 'pending') then
    return json_build_object('ok', false, 'error', 'มีคำขอของวันนั้นรออนุมัติอยู่แล้ว');
  end if;
  insert into public.checkin_requests (employee_id, work_date, requested_time, reason)
  values (v_dev.employee_id, p_date, p_time, left(nullif(trim(p_reason), ''), 300));
  return json_build_object('ok', true);
end $$;

create or replace function public.emp_save_push(p_token text, p_endpoint text, p_p256dh text, p_auth text)
returns json language plpgsql security definer set search_path = public as $$
declare v_dev record;
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  if p_endpoint is null or p_endpoint !~ '^https://' or p_p256dh is null or p_auth is null then
    return json_build_object('ok', false, 'error', 'ข้อมูลแจ้งเตือนไม่ครบ');
  end if;
  delete from public.push_subscriptions where device_id = v_dev.device_id and endpoint <> p_endpoint;
  insert into public.push_subscriptions (device_id, employee_id, endpoint, p256dh, auth)
  values (v_dev.device_id, v_dev.employee_id, p_endpoint, p_p256dh, p_auth)
  on conflict (endpoint) do update
    set device_id = excluded.device_id, employee_id = excluded.employee_id,
        p256dh = excluded.p256dh, auth = excluded.auth;
  return json_build_object('ok', true);
end $$;

create or replace function public.emp_test_push(p_token text)
returns json language plpgsql security definer set search_path = public as $$
declare v_dev record;
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  if not exists (select 1 from public.push_subscriptions where device_id = v_dev.device_id) then
    return json_build_object('ok', false, 'error', 'ยังไม่ได้เปิดการแจ้งเตือน');
  end if;
  if exists (select 1 from public.notify_outbox where employee_id = v_dev.employee_id and kind = 'test'
              and created_at > now() - interval '1 minute') then
    return json_build_object('ok', false, 'error', 'เพิ่งทดสอบไป รอ 1 นาทีแล้วลองใหม่');
  end if;
  insert into public.notify_outbox (employee_id, kind, title, body)
  values (v_dev.employee_id, 'test', 'ทดสอบแจ้งเตือน', 'ถ้าเห็นข้อความนี้ แปลว่าแจ้งเตือนใช้งานได้แล้ว');
  return json_build_object('ok', true);
end $$;

-- สรุปรายเดือนของตัวเอง (ชั่วโมง/สาย/OT ไม่แสดงเงิน)
create or replace function public.emp_month(p_token text, p_month date default null)
returns json language plpgsql security definer set search_path = public as $$
declare
  v_dev   record;
  v_month date := date_trunc('month', coalesce(p_month, public.bkk_today()))::date;
begin
  select * into v_dev from public._device(p_token);
  if v_dev.employee_id is null then
    return json_build_object('ok', false, 'error', 'device_revoked');
  end if;
  if v_month < (date_trunc('month', public.bkk_today()) - interval '12 months')::date then
    return json_build_object('ok', false, 'error', 'ดูย้อนหลังได้ไม่เกิน 12 เดือน');
  end if;
  return (
    with d as (select * from public._month_detail(v_month, v_dev.employee_id))
    select json_build_object(
      'ok', true,
      'month', v_month,
      'summary', json_build_object(
        'days_worked',  count(*) filter (where d.status = 'approved'),
        'days_absent',  count(*) filter (where d.state = 'absent'),
        'days_pending', count(*) filter (where d.status = 'pending'),
        'worked_min',   coalesce(sum(d.worked_min), 0),
        'reg_min',      coalesce(sum(d.reg_min), 0),
        'ot_min',       coalesce(sum(d.ot_min), 0),
        'late_days',    count(*) filter (where d.status = 'approved' and d.late_min > 0),
        'late_min',     coalesce(sum(d.late_min) filter (where d.status = 'approved'), 0)),
      'days', coalesce(json_agg(json_build_object(
        'work_date', d.work_date, 'start_time', d.start_time, 'end_time', d.end_time,
        'check_in_at', d.check_in_at, 'status', d.status, 'state', d.state, 'branch_name', d.branch_name,
        'break_min', d.break_min, 'late_min', d.late_min, 'worked_min', d.worked_min, 'ot_min', d.ot_min)
        order by d.work_date desc), '[]'::json))
    from d);
end $$;

-- =====================================================================
-- บัญชีเจ้าของร้าน (อีเมล + รหัสผ่าน, เซสชันเก็บ sha256 ของ token)
-- =====================================================================
-- สร้างเจ้าของคนแรก (ทำได้เฉพาะตอนตาราง owners ว่าง) คืน true ถ้าสร้างจริง
create or replace function public.owner_bootstrap(p_email text, p_password text) returns boolean
language plpgsql security definer set search_path = public, extensions as $$
begin
  if coalesce(trim(p_email), '') = '' or length(coalesce(p_password, '')) < 8 then return false; end if;
  lock table public.owners in share row exclusive mode;
  if exists (select 1 from public.owners) then return false; end if;
  insert into public.owners (email, password_hash)
  values (lower(trim(p_email)), crypt(p_password, gen_salt('bf', 10)));
  return true;
end $$;

create or replace function public.owner_login(p_email text, p_password text) returns json
language plpgsql security definer set search_path = public, extensions as $$
declare
  v_email text := lower(trim(coalesce(p_email, '')));
  v_owner public.owners;
  v_ok    boolean;
  v_token text;
begin
  if (select count(*) from public.owner_login_attempts
       where not ok and email = v_email and at > now() - interval '15 minutes') >= 10 then
    return json_build_object('ok', false, 'error', 'rate_limited');
  end if;

  select * into v_owner from public.owners where email = v_email;
  if found then
    v_ok := v_owner.password_hash = crypt(coalesce(p_password, ''), v_owner.password_hash);
  else
    perform crypt(coalesce(p_password, ''), gen_salt('bf', 10));  -- เวลาใกล้เคียงกัน ไม่บอกว่าอีเมลมีจริงหรือไม่
    v_ok := false;
  end if;

  insert into public.owner_login_attempts (email, ok) values (left(v_email, 200), v_ok);
  if not v_ok then
    return json_build_object('ok', false, 'error', 'invalid');
  end if;

  v_token := encode(gen_random_bytes(32), 'hex');
  insert into public.owner_sessions (token_hash, owner_id, expires_at)
  values (encode(digest(v_token, 'sha256'), 'hex'), v_owner.id, now() + interval '30 days');
  return json_build_object('ok', true, 'token', v_token, 'email', v_owner.email);
end $$;

-- ตรวจเซสชัน + ต่ออายุ 30 วัน (คืน null ถ้าไม่มี/หมดอายุ)
create or replace function public.owner_session(p_token text) returns json
language plpgsql security definer set search_path = public, extensions as $$
declare v_res json;
begin
  if p_token is null or length(p_token) < 32 then return null; end if;
  delete from public.owner_sessions where expires_at < now();
  with u as (
    update public.owner_sessions s set last_seen_at = now(), expires_at = now() + interval '30 days'
     where s.token_hash = encode(digest(p_token, 'sha256'), 'hex') and s.expires_at > now()
    returning s.owner_id)
  select json_build_object('owner_id', o.id, 'email', o.email) into v_res
    from u join public.owners o on o.id = u.owner_id;
  return v_res;
end $$;

create or replace function public.owner_logout(p_token text) returns void
language sql security definer set search_path = public, extensions as $$
  delete from public.owner_sessions where token_hash = encode(digest(coalesce(p_token, ''), 'sha256'), 'hex')
$$;

-- เปลี่ยนรหัสผ่าน (ยาวอย่างน้อย 8) ถ้าส่ง p_keep_token จะออกจากระบบเครื่องอื่นทั้งหมด
create or replace function public.owner_set_password(p_owner_id int, p_current text, p_new text, p_keep_token text default null)
returns json language plpgsql security definer set search_path = public, extensions as $$
declare v_owner public.owners;
begin
  select * into v_owner from public.owners where id = p_owner_id for update;
  if not found then return json_build_object('ok', false, 'error', 'ไม่พบบัญชี'); end if;
  if v_owner.password_hash <> crypt(coalesce(p_current, ''), v_owner.password_hash) then
    return json_build_object('ok', false, 'error', 'รหัสผ่านปัจจุบันไม่ถูกต้อง');
  end if;
  if length(coalesce(p_new, '')) < 8 then
    return json_build_object('ok', false, 'error', 'รหัสผ่านใหม่ต้องยาวอย่างน้อย 8 ตัวอักษร');
  end if;
  update public.owners set password_hash = crypt(p_new, gen_salt('bf', 10)) where id = p_owner_id;
  if p_keep_token is not null then
    delete from public.owner_sessions
     where owner_id = p_owner_id and token_hash <> encode(digest(p_keep_token, 'sha256'), 'hex');
  end if;
  return json_build_object('ok', true);
end $$;

-- =====================================================================
-- RPC ฝั่งเจ้าของ (Go API ตรวจสิทธิ์เจ้าของก่อนเรียก; ฐานข้อมูลไม่เปิดให้ role อื่นเรียก)
-- =====================================================================
create or replace function public.admin_status() returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return (select json_build_object(
    'has_vapid', exists (select 1 from public.app_secrets where id = 1 and vapid_public is not null),
    'api_url', s.api_url,
    'last_cron_at', s.last_cron_at,
    'last_push_at', s.last_push_at,
    'last_push_result', s.last_push_result,
    'now', now(),
    'today', public.bkk_today(),
    'pending_attendance', (select count(*) from public.attendance where status = 'pending'),
    'pending_requests', (select count(*) from public.checkin_requests where status = 'pending')
  ) from public.settings s where s.id = 1);
end $$;

create or replace function public.admin_issue_pin(p_employee_id int) returns text
language plpgsql security definer set search_path = public, extensions as $$
declare v_pin text; v_try int := 0;
begin
  if not exists (select 1 from public.employees where id = p_employee_id) then raise exception 'ไม่พบพนักงาน'; end if;
  loop
    v_try := v_try + 1;
    v_pin := lpad(((('x' || encode(gen_random_bytes(4), 'hex'))::bit(32)::bigint) % 1000000)::text, 6, '0');
    exit when not exists (select 1 from public.employees where pin_hash = encode(digest(v_pin, 'sha256'), 'hex'));
    if v_try > 20 then raise exception 'สร้าง PIN ไม่สำเร็จ ลองใหม่'; end if;
  end loop;
  update public.employees set pin_hash = encode(digest(v_pin, 'sha256'), 'hex'), pin_issued_at = now()
   where id = p_employee_id;
  -- ออก PIN ใหม่ = ยกเลิกเครื่องเดิม
  update public.devices set revoked_at = now() where employee_id = p_employee_id and revoked_at is null;
  delete from public.push_subscriptions where employee_id = p_employee_id;
  return v_pin;
end $$;

create or replace function public.admin_revoke_device(p_employee_id int) returns void
language plpgsql security definer set search_path = public as $$
begin
  update public.devices set revoked_at = now() where employee_id = p_employee_id and revoked_at is null;
  delete from public.push_subscriptions where employee_id = p_employee_id;
  update public.employees set pin_hash = null where id = p_employee_id;
end $$;

-- อนุมัติเช็คอินวันที่ไม่มีกะ: กำหนดเวลากะของวันนั้น แล้วนับตามปกติ
create or replace function public.admin_approve_attendance(p_attendance_id int, p_start time, p_end time, p_branch_id int default null)
returns void language plpgsql security definer set search_path = public as $$
declare v_att public.attendance;
begin
  select * into v_att from public.attendance where id = p_attendance_id for update;
  if not found then raise exception 'ไม่พบรายการ'; end if;
  if p_start is null or p_end is null or p_end <= p_start then raise exception 'เวลาเริ่ม-เลิกไม่ถูกต้อง'; end if;
  insert into public.shifts (employee_id, work_date, start_time, end_time, branch_id)
  values (v_att.employee_id, v_att.work_date, p_start, p_end, coalesce(p_branch_id, v_att.branch_id))
  on conflict (employee_id, work_date) do update
    set start_time = excluded.start_time, end_time = excluded.end_time, branch_id = excluded.branch_id;
  update public.attendance set status = 'approved', decided_at = now() where id = p_attendance_id;
end $$;

create or replace function public.admin_reject_attendance(p_attendance_id int) returns void
language plpgsql security definer set search_path = public as $$
begin
  update public.attendance set status = 'rejected', decided_at = now() where id = p_attendance_id;
end $$;

-- อนุมัติ/ปฏิเสธคำขอลืมเช็คอิน (เจ้าของแก้เวลาได้หลังดูกล้อง)
create or replace function public.admin_decide_request(
  p_request_id int, p_approve boolean, p_time time default null,
  p_start time default null, p_end time default null, p_branch_id int default null)
returns void language plpgsql security definer set search_path = public as $$
declare v_req public.checkin_requests; v_has_shift boolean;
begin
  select * into v_req from public.checkin_requests where id = p_request_id for update;
  if not found then raise exception 'ไม่พบคำขอ'; end if;
  if v_req.status <> 'pending' then raise exception 'คำขอนี้ถูกตัดสินไปแล้ว'; end if;

  if not p_approve then
    update public.checkin_requests set status = 'rejected', decided_at = now() where id = p_request_id;
    return;
  end if;

  v_has_shift := exists (select 1 from public.shifts where employee_id = v_req.employee_id and work_date = v_req.work_date);
  if p_start is not null or p_end is not null then
    if p_start is null or p_end is null or p_end <= p_start then raise exception 'เวลากะไม่ถูกต้อง'; end if;
    insert into public.shifts (employee_id, work_date, start_time, end_time, branch_id)
    values (v_req.employee_id, v_req.work_date, p_start, p_end, p_branch_id)
    on conflict (employee_id, work_date) do update
      set start_time = excluded.start_time, end_time = excluded.end_time,
          branch_id = coalesce(excluded.branch_id, public.shifts.branch_id);
  elsif not v_has_shift then
    raise exception 'วันนั้นไม่มีกะ กรุณาระบุเวลาเริ่ม-เลิกงาน';
  end if;

  insert into public.attendance (employee_id, work_date, check_in_at, status, source, branch_id, decided_at, note)
  values (v_req.employee_id, v_req.work_date, public.local_ts(v_req.work_date, coalesce(p_time, v_req.requested_time)),
          'approved', 'request', p_branch_id, now(), v_req.reason)
  on conflict (employee_id, work_date) do update
    set check_in_at = excluded.check_in_at, status = 'approved', source = 'request',
        branch_id = coalesce(excluded.branch_id, public.attendance.branch_id),
        decided_at = now(), note = excluded.note;

  update public.checkin_requests set status = 'approved', decided_at = now() where id = p_request_id;
end $$;

-- รายวัน: ทุกคนที่มีกะหรือเช็คอินในวันนั้น
create or replace function public.admin_day(p_date date)
returns table (
  employee_id int, name text, nickname text, emp_type text,
  shift_id int, start_time time, end_time time, shift_branch text,
  attendance_id int, check_in_at timestamptz, status text, source text, checkin_branch text,
  late_min int, expected_end timestamptz, distance_m float8, accuracy_m float8, state text)
language plpgsql stable security definer set search_path = public as $$
begin
  return query
  select e.id, e.name, e.nickname, e.emp_type,
         s.id, s.start_time, s.end_time, sb.name,
         a.id, a.check_in_at, a.status, a.source, ab.name,
         c.late_min, c.end_ts, a.distance_m, a.accuracy_m,
         case
           when a.id is not null and a.status = 'pending'  then 'pending'
           when a.id is not null and a.status = 'rejected' then 'rejected'
           when a.id is not null and c.late_min > 0        then 'late'
           when a.id is not null                           then 'present'
           when s.id is not null and public.local_ts(p_date, s.end_time) < now()   then 'absent'
           when s.id is not null and public.local_ts(p_date, s.start_time) < now() then 'not_in'
           when s.id is not null                           then 'upcoming'
           else 'off'
         end
    from public.employees e
    left join public.shifts s      on s.employee_id = e.id and s.work_date = p_date
    left join public.branches sb   on sb.id = s.branch_id
    left join public.attendance a  on a.employee_id = e.id and a.work_date = p_date
    left join public.branches ab   on ab.id = a.branch_id
    left join public.v_day_calc c  on c.attendance_id = a.id
   where e.active or a.id is not null or s.id is not null
   order by s.start_time nulls last, e.name;
end $$;

-- รายละเอียดรายวันทั้งเดือน (รวมวันที่ขาด) ใช้ทั้งหน้าเจ้าของ หน้าพนักงาน และไฟล์ CSV
drop function if exists public.admin_month_summary(date);
drop function if exists public.admin_month_detail(date);
drop function if exists public._month_detail(date, int);
create function public._month_detail(p_month date, p_employee_id int default null)
returns table (
  work_date date, employee_id int, name text, nickname text, emp_type text,
  start_time time, end_time time, check_in_at timestamptz, status text, source text, branch_name text,
  sched_min numeric, break_min int, late_min int, worked_min numeric, reg_min numeric, ot_min numeric,
  pay_regular numeric, pay_ot numeric, late_deduct numeric, state text)
language plpgsql stable security definer set search_path = public as $$
declare
  v_from date := date_trunc('month', p_month)::date;
  v_to   date := (date_trunc('month', p_month) + interval '1 month')::date;
begin
  return query
  -- วันที่มีเช็คอิน (นับเงินเฉพาะที่อนุมัติและมีกะ)
  select c.work_date, e.id, e.name, e.nickname, e.emp_type,
         c.start_time, c.end_time, c.check_in_at, c.status, c.source, b.name,
         c.sched_min, c.break_min, c.late_min,
         case when c.status = 'approved' and c.shift_id is not null then c.worked_min else 0 end,
         case when c.status = 'approved' and c.shift_id is not null then c.reg_min else 0 end,
         case when c.status = 'approved' and c.shift_id is not null then c.ot_min else 0 end,
         round(case when c.status = 'approved' and c.shift_id is not null then c.pay_regular else 0 end, 2),
         round(case when c.status = 'approved' and c.shift_id is not null then c.pay_ot else 0 end, 2),
         round(case when c.status = 'approved' and c.shift_id is not null then c.late_deduct else 0 end, 2),
         case c.status
           when 'approved' then case when c.late_min > 0 then 'late' else 'present' end
           when 'rejected' then case when c.shift_id is not null then 'absent' else 'rejected' end
           else c.status end
    from public.v_day_calc c
    join public.employees e on e.id = c.employee_id
    left join public.branches b on b.id = c.branch_id
   where c.work_date >= v_from and c.work_date < v_to
     and (p_employee_id is null or c.employee_id = p_employee_id)
  union all
  -- วันที่มีกะแต่ไม่ได้เช็คอินเลย (หมดกะแล้ว) = ขาด
  select s.work_date, e.id, e.name, e.nickname, e.emp_type,
         s.start_time, s.end_time, null::timestamptz, 'absent'::text, null::text, b.name,
         round(extract(epoch from (s.end_time - s.start_time)) / 60.0, 2), 0, 0, 0::numeric, 0::numeric, 0::numeric,
         0::numeric, 0::numeric, 0::numeric, 'absent'::text
    from public.shifts s
    join public.employees e on e.id = s.employee_id
    left join public.branches b on b.id = s.branch_id
   where s.work_date >= v_from and s.work_date < v_to
     and (p_employee_id is null or s.employee_id = p_employee_id)
     and public.local_ts(s.work_date, s.end_time) < now()
     and not exists (select 1 from public.attendance a where a.employee_id = s.employee_id and a.work_date = s.work_date)
   order by 1, 3;
end $$;

create function public.admin_month_detail(p_month date)
returns table (
  work_date date, employee_id int, name text, nickname text, emp_type text,
  start_time time, end_time time, check_in_at timestamptz, status text, source text, branch_name text,
  sched_min numeric, break_min int, late_min int, worked_min numeric, reg_min numeric, ot_min numeric,
  pay_regular numeric, pay_ot numeric, late_deduct numeric, state text)
language plpgsql stable security definer set search_path = public as $$
begin
  return query select * from public._month_detail(p_month, null);
end $$;

-- สรุปรายเดือนต่อคน
create function public.admin_month_summary(p_month date)
returns table (
  employee_id int, name text, nickname text, emp_type text,
  hourly_rate numeric, monthly_salary numeric, late_rate_per_min numeric,
  days_worked int, days_absent int, days_pending int,
  worked_min numeric, reg_min numeric, ot_min numeric,
  late_days int, late_min int,
  pay_regular numeric, pay_ot numeric, late_deduct numeric, net_pay numeric)
language plpgsql stable security definer set search_path = public as $$
begin
  return query
  with d as (select * from public._month_detail(p_month, null)),
  agg as (
    select d.employee_id,
           count(*) filter (where d.status = 'approved')::int                    as days_worked,
           count(*) filter (where d.state = 'absent')::int                       as days_absent,
           count(*) filter (where d.status = 'pending')::int                     as days_pending,
           coalesce(sum(d.worked_min), 0)                                        as worked_min,
           coalesce(sum(d.reg_min), 0)                                           as reg_min,
           coalesce(sum(d.ot_min), 0)                                            as ot_min,
           count(*) filter (where d.status = 'approved' and d.late_min > 0)::int as late_days,
           coalesce(sum(d.late_min) filter (where d.status = 'approved'), 0)::int as late_min,
           coalesce(sum(d.pay_regular), 0)                                       as pay_regular,
           coalesce(sum(d.pay_ot), 0)                                            as pay_ot,
           coalesce(sum(d.late_deduct), 0)                                       as late_deduct
      from d group by d.employee_id)
  select e.id, e.name, e.nickname, e.emp_type, e.hourly_rate, e.monthly_salary, e.late_rate_per_min,
         coalesce(agg.days_worked, 0), coalesce(agg.days_absent, 0), coalesce(agg.days_pending, 0),
         coalesce(agg.worked_min, 0), coalesce(agg.reg_min, 0), coalesce(agg.ot_min, 0),
         coalesce(agg.late_days, 0), coalesce(agg.late_min, 0),
         case when e.emp_type = 'full_time' then e.monthly_salary else coalesce(agg.pay_regular, 0) end,
         coalesce(agg.pay_ot, 0),
         coalesce(agg.late_deduct, 0),
         round(case when e.emp_type = 'full_time'
                    then e.monthly_salary + coalesce(agg.pay_ot, 0) - coalesce(agg.late_deduct, 0)
                    else coalesce(agg.pay_regular, 0) + coalesce(agg.pay_ot, 0) end, 2)
    from public.employees e
    left join agg on agg.employee_id = e.id
   where e.active or agg.employee_id is not null
   order by e.emp_type desc, e.name;
end $$;

-- ---------------------------------------------------------------------
-- จัดการข้อมูล (หน้าเจ้าของเรียกผ่าน RPC ทั้งหมด)
-- ---------------------------------------------------------------------
create or replace function public.admin_list_employees() returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return coalesce((
    select json_agg(json_build_object(
      'id', e.id, 'name', e.name, 'nickname', e.nickname, 'emp_type', e.emp_type,
      'hourly_rate', e.hourly_rate, 'monthly_salary', e.monthly_salary, 'late_rate_per_min', e.late_rate_per_min,
      'home_branch_id', e.home_branch_id, 'active', e.active,
      'pin_pending', e.pin_hash is not null, 'pin_issued_at', e.pin_issued_at,
      'device', (select json_build_object('created_at', d.created_at, 'last_seen_at', d.last_seen_at, 'user_agent', d.user_agent)
                   from public.devices d where d.employee_id = e.id and d.revoked_at is null
                  order by d.id desc limit 1),
      'push', exists (select 1 from public.push_subscriptions p where p.employee_id = e.id)
    ) order by e.active desc, e.name)
    from public.employees e), '[]'::json);
end $$;

create or replace function public.admin_save_employee(p jsonb) returns int
language plpgsql security definer set search_path = public as $$
declare v_id int;
begin
  if coalesce(trim(p ->> 'name'), '') = '' then raise exception 'กรุณาใส่ชื่อ'; end if;
  if coalesce(p ->> 'emp_type', 'part_time') not in ('part_time', 'full_time') then raise exception 'ประเภทพนักงานไม่ถูกต้อง'; end if;
  if (p ->> 'id') is null then
    insert into public.employees (name, nickname, emp_type, hourly_rate, monthly_salary, late_rate_per_min, home_branch_id, active)
    values (trim(p ->> 'name'), nullif(trim(p ->> 'nickname'), ''), coalesce(p ->> 'emp_type', 'part_time'),
            coalesce((p ->> 'hourly_rate')::numeric, 0), coalesce((p ->> 'monthly_salary')::numeric, 0),
            coalesce((p ->> 'late_rate_per_min')::numeric, 0), (p ->> 'home_branch_id')::int,
            coalesce((p ->> 'active')::boolean, true))
    returning id into v_id;
  else
    update public.employees set
      name = trim(p ->> 'name'), nickname = nullif(trim(p ->> 'nickname'), ''),
      emp_type = coalesce(p ->> 'emp_type', emp_type),
      hourly_rate = coalesce((p ->> 'hourly_rate')::numeric, hourly_rate),
      monthly_salary = coalesce((p ->> 'monthly_salary')::numeric, monthly_salary),
      late_rate_per_min = coalesce((p ->> 'late_rate_per_min')::numeric, late_rate_per_min),
      home_branch_id = (p ->> 'home_branch_id')::int,
      active = coalesce((p ->> 'active')::boolean, active)
    where id = (p ->> 'id')::int
    returning id into v_id;
    if v_id is null then raise exception 'ไม่พบพนักงาน'; end if;
    if not coalesce((p ->> 'active')::boolean, true) then
      update public.devices set revoked_at = now() where employee_id = v_id and revoked_at is null;
      delete from public.push_subscriptions where employee_id = v_id;
      update public.employees set pin_hash = null where id = v_id;
    end if;
  end if;
  return v_id;
end $$;

create or replace function public.admin_list_branches() returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return coalesce((select json_agg(b order by b.sort, b.id) from public.branches b), '[]'::json);
end $$;

create or replace function public.admin_save_branch(p jsonb) returns int
language plpgsql security definer set search_path = public as $$
declare v_id int;
begin
  if coalesce(trim(p ->> 'name'), '') = '' then raise exception 'กรุณาใส่ชื่อสาขา'; end if;
  if (p ->> 'lat') is null or (p ->> 'lng') is null then raise exception 'กรุณาใส่พิกัด'; end if;
  if (p ->> 'id') is null then
    insert into public.branches (name, lat, lng, radius_m, active, sort)
    values (trim(p ->> 'name'), (p ->> 'lat')::float8, (p ->> 'lng')::float8, coalesce((p ->> 'radius_m')::int, 150),
            coalesce((p ->> 'active')::boolean, true), coalesce((select max(sort) + 1 from public.branches), 1))
    returning id into v_id;
  else
    update public.branches set name = trim(p ->> 'name'), lat = (p ->> 'lat')::float8, lng = (p ->> 'lng')::float8,
           radius_m = coalesce((p ->> 'radius_m')::int, radius_m), active = coalesce((p ->> 'active')::boolean, active)
     where id = (p ->> 'id')::int returning id into v_id;
    if v_id is null then raise exception 'ไม่พบสาขา'; end if;
  end if;
  return v_id;
end $$;

create or replace function public.admin_get_settings() returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return (select json_build_object(
    'shop_name', shop_name, 'grace_minutes', grace_minutes, 'notify_before_minutes', notify_before_minutes,
    'standard_minutes', standard_minutes, 'ot_multiplier', ot_multiplier, 'ft_days_per_month', ft_days_per_month,
    'ft_hours_per_day', ft_hours_per_day, 'break_minutes', break_minutes, 'break_min_shift_minutes', break_min_shift_minutes)
    from public.settings where id = 1);
end $$;

create or replace function public.admin_save_settings(p jsonb) returns void
language plpgsql security definer set search_path = public as $$
begin
  update public.settings set
    shop_name               = coalesce(nullif(trim(p ->> 'shop_name'), ''), shop_name),
    grace_minutes           = coalesce((p ->> 'grace_minutes')::int, grace_minutes),
    notify_before_minutes   = coalesce((p ->> 'notify_before_minutes')::int, notify_before_minutes),
    standard_minutes        = coalesce((p ->> 'standard_minutes')::int, standard_minutes),
    ot_multiplier           = coalesce((p ->> 'ot_multiplier')::numeric, ot_multiplier),
    ft_days_per_month       = coalesce((p ->> 'ft_days_per_month')::numeric, ft_days_per_month),
    ft_hours_per_day        = coalesce((p ->> 'ft_hours_per_day')::numeric, ft_hours_per_day),
    break_minutes           = coalesce((p ->> 'break_minutes')::int, break_minutes),
    break_min_shift_minutes = coalesce((p ->> 'break_min_shift_minutes')::int, break_min_shift_minutes),
    updated_at = now()
  where id = 1;
end $$;

create or replace function public.admin_shifts(p_from date, p_to date) returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return coalesce((
    select json_agg(json_build_object(
      'id', s.id, 'employee_id', s.employee_id, 'work_date', s.work_date,
      'start_time', to_char(s.start_time, 'HH24:MI'), 'end_time', to_char(s.end_time, 'HH24:MI'),
      'branch_id', s.branch_id, 'note', s.note,
      'attendance', (select a.status from public.attendance a where a.employee_id = s.employee_id and a.work_date = s.work_date))
      order by s.work_date, s.start_time)
    from public.shifts s where s.work_date between p_from and p_to), '[]'::json);
end $$;

create or replace function public.admin_save_shift(p_employee_id int, p_date date, p_start time, p_end time, p_branch_id int default null)
returns void language plpgsql security definer set search_path = public as $$
begin
  if p_start is null or p_end is null or p_end <= p_start then raise exception 'เวลาเลิกต้องหลังเวลาเข้า (กะข้ามเที่ยงคืนยังไม่รองรับ)'; end if;
  insert into public.shifts (employee_id, work_date, start_time, end_time, branch_id)
  values (p_employee_id, p_date, p_start, p_end, p_branch_id)
  on conflict (employee_id, work_date) do update
    set start_time = excluded.start_time, end_time = excluded.end_time, branch_id = excluded.branch_id;
end $$;

create or replace function public.admin_delete_shift(p_employee_id int, p_date date) returns void
language plpgsql security definer set search_path = public as $$
begin
  delete from public.shifts where employee_id = p_employee_id and work_date = p_date;
end $$;

-- คัดลอกกะทั้งสัปดาห์ (ไม่ทับกะที่มีอยู่แล้ว)
create or replace function public.admin_copy_week(p_src_monday date, p_dst_monday date) returns int
language plpgsql security definer set search_path = public as $$
declare v_n int;
begin
  insert into public.shifts (employee_id, work_date, start_time, end_time, branch_id)
  select s.employee_id, s.work_date + (p_dst_monday - p_src_monday), s.start_time, s.end_time, s.branch_id
    from public.shifts s join public.employees e on e.id = s.employee_id and e.active
   where s.work_date between p_src_monday and p_src_monday + 6
  on conflict (employee_id, work_date) do nothing;
  get diagnostics v_n = row_count;
  return v_n;
end $$;

create or replace function public.admin_pending() returns json
language plpgsql stable security definer set search_path = public as $$
begin
  return json_build_object(
    'attendance', coalesce((
      select json_agg(json_build_object(
        'id', a.id, 'employee_id', a.employee_id, 'name', e.name, 'nickname', e.nickname, 'work_date', a.work_date,
        'check_in_at', a.check_in_at, 'branch_id', a.branch_id, 'branch_name', b.name, 'distance_m', round(a.distance_m::numeric),
        'shift_start', to_char(s.start_time, 'HH24:MI'), 'shift_end', to_char(s.end_time, 'HH24:MI')) order by a.work_date, a.check_in_at)
      from public.attendance a join public.employees e on e.id = a.employee_id
      left join public.branches b on b.id = a.branch_id
      left join public.shifts s on s.employee_id = a.employee_id and s.work_date = a.work_date
      where a.status = 'pending'), '[]'::json),
    'requests', coalesce((
      select json_agg(json_build_object(
        'id', r.id, 'employee_id', r.employee_id, 'name', e.name, 'nickname', e.nickname, 'work_date', r.work_date,
        'requested_time', to_char(r.requested_time, 'HH24:MI'), 'reason', r.reason, 'created_at', r.created_at,
        'shift_start', to_char(s.start_time, 'HH24:MI'), 'shift_end', to_char(s.end_time, 'HH24:MI'),
        'branch_id', coalesce(s.branch_id, e.home_branch_id)) order by r.work_date, r.created_at)
      from public.checkin_requests r join public.employees e on e.id = r.employee_id
      left join public.shifts s on s.employee_id = r.employee_id and s.work_date = r.work_date
      where r.status = 'pending'), '[]'::json));
end $$;

-- แก้ / เพิ่ม / ลบ เวลาเข้างาน โดยเจ้าของ
create or replace function public.admin_set_checkin(p_employee_id int, p_date date, p_time time) returns void
language plpgsql security definer set search_path = public as $$
begin
  if p_time is null then raise exception 'กรุณาใส่เวลา'; end if;
  insert into public.attendance (employee_id, work_date, check_in_at, status, source, decided_at)
  values (p_employee_id, p_date, public.local_ts(p_date, p_time),
          case when exists (select 1 from public.shifts where employee_id = p_employee_id and work_date = p_date)
               then 'approved' else 'pending' end, 'admin', now())
  on conflict (employee_id, work_date) do update
    set check_in_at = excluded.check_in_at, source = 'admin', decided_at = now(),
        status = case when public.attendance.status = 'rejected' then excluded.status else public.attendance.status end;
end $$;

create or replace function public.admin_delete_attendance(p_attendance_id int) returns void
language plpgsql security definer set search_path = public as $$
begin
  delete from public.attendance where id = p_attendance_id;
end $$;

-- =====================================================================
-- ตัวตั้งเวลา (pg_cron ทุก 1 นาที) -> POST {api_url}/internal/tick ที่ Go API
-- =====================================================================
create or replace function public.cron_tick() returns int
language plpgsql security definer set search_path = public as $$
declare
  v_st    public.settings;
  v_today date := public.bkk_today();
  v_n     int := 0;
  v_k     int;
  v_secret text;
begin
  select * into v_st from public.settings where id = 1;
  select cron_secret into v_secret from public.app_secrets where id = 1;

  -- 1) ก่อนเข้างาน X นาที (ยังไม่เช็คอิน)
  with due as (
    select s.id, s.employee_id, s.start_time, s.end_time, b.name as branch_name
      from public.shifts s
      join public.employees e on e.id = s.employee_id and e.active
      left join public.branches b on b.id = s.branch_id
     where s.start_notified_at is null
       and s.work_date between v_today - 1 and v_today + 1
       and now() >= public.local_ts(s.work_date, s.start_time) - make_interval(mins => v_st.notify_before_minutes)
       and now() <  public.local_ts(s.work_date, s.start_time)
       and not exists (select 1 from public.attendance a where a.employee_id = s.employee_id and a.work_date = s.work_date)
     for update of s skip locked
  ), mark as (
    update public.shifts set start_notified_at = now() where id in (select id from due)
  )
  insert into public.notify_outbox (employee_id, kind, title, body)
  select employee_id, 'start',
         format('อีก %s นาทีเข้างาน', v_st.notify_before_minutes),
         format('กะวันนี้ %s–%s น.%s อย่าลืมเช็คอินนะ', to_char(start_time, 'HH24:MI'), to_char(end_time, 'HH24:MI'),
                coalesce(' ที่ ' || branch_name, ''))
    from due;
  get diagnostics v_k = row_count; v_n := v_n + v_k;

  -- 2) ก่อนเลิกงาน X นาที (เช็คอินแล้ว)
  with due as (
    select c.attendance_id, c.employee_id, c.end_ts
      from public.v_day_calc c
      join public.employees e on e.id = c.employee_id and e.active
     where c.end_notified_at is null
       and c.status in ('approved', 'pending')
       and c.work_date between v_today - 1 and v_today
       and now() >= c.end_ts - make_interval(mins => v_st.notify_before_minutes)
       and now() <  c.end_ts
  ), mark as (
    update public.attendance set end_notified_at = now() where id in (select attendance_id from due)
  )
  insert into public.notify_outbox (employee_id, kind, title, body)
  select employee_id, 'end',
         format('อีก %s นาทีเลิกงาน', v_st.notify_before_minutes),
         format('เลิกงานเวลา %s น.', to_char(end_ts at time zone 'Asia/Bangkok', 'HH24:MI'))
    from due;
  get diagnostics v_k = row_count; v_n := v_n + v_k;

  update public.settings set last_cron_at = now() where id = 1;

  -- 3) เรียก Go API ทุกนาที (ไม่ว่ามีข้อความหรือไม่) เพื่อให้เซิร์ฟเวอร์ฟรีไม่หลับ
  --    และให้ Go ส่ง Web Push ที่ค้างอยู่
  if v_st.api_url is not null and v_secret is not null then
    perform net.http_post(
      url := v_st.api_url || '/internal/tick',
      body := '{}'::jsonb,
      headers := jsonb_build_object('Content-Type', 'application/json', 'X-Cron-Secret', v_secret),
      timeout_milliseconds := 30000);
  end if;

  -- เก็บกวาด
  delete from public.pin_attempts where at < now() - interval '2 days';
  delete from public.owner_login_attempts where at < now() - interval '2 days';
  delete from public.owner_sessions where expires_at < now();
  delete from public.notify_outbox where created_at < now() - interval '60 days';
  return v_n;
end $$;

-- Go API เรียก: รับข้อความที่ต้องส่ง (ทำเครื่องหมายว่ากำลังส่ง กันส่งซ้ำ)
create or replace function public.push_claim_batch() returns json
language plpgsql security definer set search_path = public as $$
declare v_msgs json;
begin
  with c as (
    update public.notify_outbox o set sent_at = now(), result = 'sending'
     where o.id in (select id from public.notify_outbox
                     where sent_at is null and created_at > now() - interval '2 hours'
                     order by id limit 200 for update skip locked)
    returning o.*
  )
  select coalesce(json_agg(json_build_object(
           'outbox_id', c.id, 'kind', c.kind, 'title', c.title, 'body', c.body,
           'subs', coalesce((select json_agg(json_build_object('endpoint', p.endpoint, 'p256dh', p.p256dh, 'auth', p.auth))
                               from public.push_subscriptions p where p.employee_id = c.employee_id), '[]'::json))), '[]'::json)
    into v_msgs from c;
  return json_build_object(
    'vapid_public', (select vapid_public from public.app_secrets where id = 1),
    'vapid_private_jwk', (select vapid_private_jwk from public.app_secrets where id = 1),
    'messages', v_msgs);
end $$;

-- Go API รายงานผล: [{outbox_id, result, gone_endpoints: [...]}]
create or replace function public.push_report(p_results jsonb, p_summary text default null) returns void
language plpgsql security definer set search_path = public as $$
declare r jsonb;
begin
  for r in select * from jsonb_array_elements(coalesce(p_results, '[]'::jsonb)) loop
    update public.notify_outbox set result = left(r ->> 'result', 300) where id = (r ->> 'outbox_id')::bigint;
    delete from public.push_subscriptions
     where endpoint in (select jsonb_array_elements_text(coalesce(r -> 'gone_endpoints', '[]'::jsonb)));
  end loop;
  update public.settings set last_push_at = now(), last_push_result = left(p_summary, 300) where id = 1;
end $$;

-- =====================================================================
-- สิทธิ์: ฐานข้อมูลนี้ใช้ผ่าน Go API (เชื่อมต่อเป็น postgres = เจ้าของตาราง) เท่านั้น
--   REST API ของ Supabase (anon / authenticated) ต้องเข้าอะไรไม่ได้เลย
-- =====================================================================
alter table public.settings             enable row level security;
alter table public.app_secrets          enable row level security;
alter table public.branches             enable row level security;
alter table public.employees            enable row level security;
alter table public.devices              enable row level security;
alter table public.push_subscriptions   enable row level security;
alter table public.shifts               enable row level security;
alter table public.attendance           enable row level security;
alter table public.checkin_requests     enable row level security;
alter table public.notify_outbox        enable row level security;
alter table public.pin_attempts         enable row level security;
alter table public.owners               enable row level security;
alter table public.owner_sessions       enable row level security;
alter table public.owner_login_attempts enable row level security;
-- ไม่มี policy = role อื่นอ่าน/เขียนไม่ได้ (เจ้าของตารางข้าม RLS ได้)

do $$
declare r text; f text;
begin
  -- ตารางใหม่ในอนาคตก็ไม่ให้สิทธิ์อัตโนมัติ
  foreach r in array array['anon', 'authenticated'] loop
    continue when not exists (select 1 from pg_roles where rolname = r);
    execute format('revoke all on all tables in schema public from %I', r);
    execute format('revoke all on all sequences in schema public from %I', r);
    execute format('alter default privileges in schema public revoke all on tables from %I', r);
    execute format('alter default privileges in schema public revoke all on sequences from %I', r);
    execute format('alter default privileges in schema public revoke execute on functions from %I', r);
  end loop;
  -- ฟังก์ชันทุกตัว: ปิดสิทธิ์ execute ของ public / anon / authenticated
  for f in
    select p.oid::regprocedure::text from pg_proc p join pg_namespace n on n.oid = p.pronamespace
     where n.nspname = 'public'
  loop
    execute format('revoke all on function %s from public', f);
    foreach r in array array['anon', 'authenticated'] loop
      continue when not exists (select 1 from pg_roles where rolname = r);
      execute format('revoke all on function %s from %I', f, r);
    end loop;
  end loop;
end $$;

-- =====================================================================
-- ตั้งเวลาให้ทำงานทุก 1 นาที
-- =====================================================================
do $$
begin
  if exists (select 1 from pg_namespace where nspname = 'cron') then
    perform cron.schedule('yoguruto-tick', '* * * * *', 'select public.cron_tick()');
    raise notice 'ตั้งเวลา cron เรียบร้อย';
  else
    raise notice 'ยังไม่ได้เปิด pg_cron: ไปที่ Integrations > Cron เปิดใช้งาน แล้วรันไฟล์นี้อีกครั้ง';
  end if;
end $$;

select 'ติดตั้งเสร็จแล้ว ✅' as result;
