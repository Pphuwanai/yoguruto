# Supabase

The database holds **tables only**. The schema is created and upgraded by the Go API itself at startup
(`api/migrations/*.sql`, applied by `api/internal/migrate`, recorded in table `schema_migrations`).
There is no SQL to paste into the SQL editor.

The only manual steps in Supabase (see `docs/DEPLOY.md`):

1. Integrations -> Cron: enable `pg_cron`.
2. Database -> Extensions: enable `pg_net`.

When both are enabled, the API (re)creates the single cron job `yoguruto-tick` at every start
(`api/migrations/R_cron.sql`): every minute a plain HTTP POST to `<api_url>/internal/tick` with header
`X-Cron-Secret`. If you enabled pg_cron / pg_net after the first deploy, restart the Render service once.
