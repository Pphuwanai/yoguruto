-- A shift on a public holiday (วันหยุดนักขัตฤกษ์): every worked hour is paid x2 for part-time;
-- full-time get one extra hour's pay per regular hour and OT x2 (see internal/payroll).
alter table public.shifts add column if not exists holiday boolean not null default false;
