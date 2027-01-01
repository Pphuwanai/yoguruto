-- Type of day off. weekly = หยุดประจำสัปดาห์, sick = ลาป่วย, vacation = ลาพักร้อน,
-- other = ลาอื่นๆ (the reason goes in note and is required).
alter table public.leaves
  add column if not exists kind text not null default 'weekly'
    constraint leaves_kind_check check (kind in ('weekly', 'sick', 'vacation', 'other'));

do $$
begin
  if not exists (select 1 from pg_constraint where conname = 'leaves_other_note_check') then
    alter table public.leaves add constraint leaves_other_note_check
      check (kind <> 'other' or char_length(btrim(coalesce(note, ''))) > 0);
  end if;
end $$;
