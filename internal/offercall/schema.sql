begin;

create table if not exists public.sidequests_offer_call_saves (
    browser_id text primary key check (browser_id ~ '^[0-9a-f]{64}$'),
    uuid uuid not null unique default gen_random_uuid(),
    save jsonb not null
);

alter table public.sidequests_offer_call_saves
    add column if not exists updated_at timestamptz not null default now();

-- Give existing saves a full retention window once, when this column is added.
do $$
begin
    if not exists (
        select 1 from information_schema.columns
        where table_schema = 'public'
          and table_name = 'sidequests_offer_call_saves'
          and column_name = 'last_shared_at'
    ) then
        alter table public.sidequests_offer_call_saves
            add column last_shared_at timestamptz;
        update public.sidequests_offer_call_saves
            set updated_at = now(), last_shared_at = now();
    end if;
end;
$$;

create or replace function public.sidequests_offer_call_set_updated_at()
returns trigger
language plpgsql
set search_path = ''
as $$
begin
    new.updated_at = greatest(old.updated_at, pg_catalog.now());
    return new;
end;
$$;

drop trigger if exists sidequests_offer_call_set_updated_at on public.sidequests_offer_call_saves;
create trigger sidequests_offer_call_set_updated_at
    before update of save on public.sidequests_offer_call_saves
    for each row execute function public.sidequests_offer_call_set_updated_at();

create or replace function public.sidequests_offer_call_set_last_shared_at()
returns trigger
language plpgsql
set search_path = ''
as $$
begin
    new.last_shared_at = greatest(old.last_shared_at, pg_catalog.now());
    return new;
end;
$$;

drop trigger if exists sidequests_offer_call_set_last_shared_at on public.sidequests_offer_call_saves;
create trigger sidequests_offer_call_set_last_shared_at
    before update of last_shared_at on public.sidequests_offer_call_saves
    for each row execute function public.sidequests_offer_call_set_last_shared_at();

create index if not exists sidequests_offer_call_saves_updated_at_idx
    on public.sidequests_offer_call_saves (updated_at);

alter table public.sidequests_offer_call_saves enable row level security;
revoke all on public.sidequests_offer_call_saves from public, anon, authenticated, service_role;
grant select, insert, update, delete on public.sidequests_offer_call_saves to service_role;

commit;
