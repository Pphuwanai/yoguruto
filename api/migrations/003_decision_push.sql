-- Push kind 'decision': the owner approved or rejected a check-in or a
-- forgot-check-in request. Like 'test' and 'message' it has no work date
-- (the date is in the text), so several may exist per day.
do $$
declare c record;
begin
  for c in select conname from pg_constraint
           where conrelid = 'public.notifications'::regclass and contype = 'c' loop
    execute format('alter table public.notifications drop constraint %I', c.conname);
  end loop;
end $$;
alter table public.notifications
  add constraint notifications_kind_check check (kind in ('start','end','test','message','decision')),
  add constraint notifications_work_date_check check ((kind in ('test','message','decision')) = (work_date is null));
