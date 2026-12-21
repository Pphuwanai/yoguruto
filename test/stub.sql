-- จำลองสภาพแวดล้อม Supabase (roles, pg_cron, pg_net) สำหรับทดสอบในเครื่อง; ไม่มี schema auth เพราะไม่ได้ใช้แล้ว
create schema if not exists extensions;
create extension if not exists pgcrypto with schema extensions;

do $$ begin
  create role anon nologin;          exception when duplicate_object then null; end $$;
do $$ begin
  create role authenticated nologin; exception when duplicate_object then null; end $$;
do $$ begin
  create role service_role nologin bypassrls; exception when duplicate_object then null; end $$;
do $$ begin
  create role authenticator login noinherit password 'test'; exception when duplicate_object then null; end $$;
grant anon, authenticated, service_role to authenticator;

grant usage on schema public, extensions to anon, authenticated, service_role;
-- Supabase ให้สิทธิ์ default กับทุกตาราง/ฟังก์ชันใหม่ใน public
alter default privileges in schema public grant all on tables to anon, authenticated, service_role;
alter default privileges in schema public grant all on sequences to anon, authenticated, service_role;
alter default privileges in schema public grant execute on functions to anon, authenticated, service_role;

-- stub pg_cron / pg_net
create schema if not exists cron;
create table if not exists cron.jobs (name text primary key, schedule text, command text);
create or replace function cron.schedule(n text, s text, c text) returns bigint language sql as $$
  insert into cron.jobs values (n, s, c) on conflict (name) do update set schedule = excluded.schedule, command = excluded.command;
  select 1::bigint $$;
create schema if not exists net;
create table if not exists net.calls (id bigserial primary key, url text, body jsonb, headers jsonb, at timestamptz default now());
create or replace function net.http_post(url text, body jsonb default '{}', params jsonb default '{}',
  headers jsonb default '{}', timeout_milliseconds int default 5000) returns bigint language sql security definer as $$
  insert into net.calls (url, body, headers) values (url, body, headers) returning id $$;
