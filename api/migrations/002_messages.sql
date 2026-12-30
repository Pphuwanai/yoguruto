-- Messages from employees to the owner ("มีอะไรอยากเล่าไหม"), with an optional reply from the owner.
-- Anonymous messages keep NO link to the sender: employee_id is NULL and created_at holds only the day
-- (midnight Bangkok), so the time cannot be matched against shifts. They cannot be replied to.

create table if not exists public.messages (
  id            bigserial primary key,
  employee_id   int references public.employees(id) on delete set null,  -- NULL: anonymous (or employee deleted)
  anonymous     boolean not null default false,
  body          text not null check (char_length(btrim(body)) between 1 and 2000),
  created_at    timestamptz not null default now(),
  read_at       timestamptz,          -- owner opened it
  reply         text check (reply is null or char_length(btrim(reply)) between 1 and 2000),
  replied_at    timestamptz,
  reply_seen_at timestamptz,          -- employee saw the (latest) reply
  check (not anonymous or (employee_id is null and reply is null))
);
create index if not exists messages_employee_idx on public.messages(employee_id, created_at desc);
create index if not exists messages_unread_idx on public.messages(created_at) where read_at is null;

alter table public.messages enable row level security;
do $$
declare r text;
begin
  foreach r in array array['anon', 'authenticated'] loop
    continue when not exists (select 1 from pg_roles where rolname = r);
    execute format('revoke all on public.messages from %I', r);
    execute format('revoke all on sequence public.messages_id_seq from %I', r);
  end loop;
end $$;

-- Push kind 'message' (owner replied). Like 'test' it has no work date.
do $$
declare c record;
begin
  for c in select conname from pg_constraint
           where conrelid = 'public.notifications'::regclass and contype = 'c' loop
    execute format('alter table public.notifications drop constraint %I', c.conname);
  end loop;
end $$;
alter table public.notifications
  add constraint notifications_kind_check check (kind in ('start','end','test','message')),
  add constraint notifications_work_date_check check ((kind in ('test','message')) = (work_date is null));
