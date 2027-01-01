-- Days off / leave (วันหยุด / วันลา) the owner records per employee, only to count them
-- (full-time staff usually get 4 days off a month; the owner decides). Never affects pay.
-- A day is either a shift or a leave: saving one removes the other.
create table if not exists public.leaves (
  id          serial primary key,
  employee_id int  not null references public.employees(id) on delete cascade,
  work_date   date not null,
  note        text check (note is null or char_length(note) <= 200),
  created_at  timestamptz not null default now(),
  unique (employee_id, work_date)
);
create index if not exists leaves_date_idx on public.leaves(work_date);

alter table public.leaves enable row level security;
do $$
declare r text;
begin
  foreach r in array array['anon', 'authenticated'] loop
    continue when not exists (select 1 from pg_roles where rolname = r);
    execute format('revoke all on public.leaves from %I', r);
    execute format('revoke all on sequence public.leaves_id_seq from %I', r);
  end loop;
end $$;
