-- Repeatable (runs on every start, in its own transaction): keeps the ONE pg_cron job in place.
-- Every minute: plain HTTP POST to <app_state.api_url>/internal/tick with header X-Cron-Secret.
-- Skipped when pg_cron / pg_net are not enabled yet (enable them in Supabase; the next start creates the job).
do $$
declare cmd text;
begin
  if not exists (select 1 from pg_namespace where nspname = 'cron') then
    raise notice 'pg_cron is not enabled: cron job not created';
    return;
  end if;
  if not exists (select 1 from pg_namespace where nspname = 'net') then
    raise notice 'pg_net is not enabled: cron job not created';
    return;
  end if;
  cmd := $cmd$select net.http_post(
  url := a.api_url || '/internal/tick',
  body := '{}'::jsonb,
  headers := jsonb_build_object('Content-Type', 'application/json', 'X-Cron-Secret', a.cron_secret),
  timeout_milliseconds := 30000)
from public.app_state a where a.id = 1 and a.api_url is not null$cmd$;
  execute format('select cron.schedule(%L, %L, %L)', 'yoguruto-tick', '* * * * *', cmd);
end $$;
