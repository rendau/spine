create table usr (
    id            bigserial primary key,
    created_at    timestamptz not null default now(),
    modified_at   timestamptz not null default now(),
    active        boolean not null default true,
    is_admin      boolean not null default false,
    name          text not null default '',
    username      text not null unique,
    password_hash text not null
);

create table svc (
    id            bigserial primary key,
    created_at    timestamptz not null default now(),
    modified_at   timestamptz not null default now(),
    alias         text not null unique,
    title         text not null default '',
    description   text not null default '',
    kind          text not null default 'k8s',
    k8s_namespace text not null default '',
    k8s_service   text not null default '',
    upstream_host text not null default '',
    http_port     integer not null default 0,
    grpc_port     integer not null default 0,
    tls_enabled   boolean not null default false,
    enabled       boolean not null default true
);

create index idx_svc_kind_enabled on svc (kind, enabled);

create table snapshot_meta (
    id          smallint primary key default 1 check (id = 1),
    version     bigint not null default 1,
    modified_at timestamptz not null default now()
);

insert into snapshot_meta (id, version) values (1, 1) on conflict (id) do nothing;
