-- users and key_epochs are the tables go/epochs reads and writes.
create table if not exists users (
    user_id          text primary key,
    data_public_key  text,
    wrapped_data_key text,
    created_at       timestamptz not null default now()
);

create table if not exists key_epochs (
    id         bigserial primary key,
    user_id    text not null references users (user_id) on delete cascade,
    eph_public text not null,
    created_at timestamptz not null default now()
);

-- Chat titles and sender names are stored as they are, as in the service (README, "When text is readable").
create table if not exists chats (
    chat_id    text primary key,
    network    text not null,
    title      text not null,
    kind       text not null,
    updated_at timestamptz not null default now()
);

-- body is sealed with go/seal under MessageAAD(chat_id, event_id); epoch_id names the key it was sealed with.
create table if not exists messages (
    chat_id     text not null references chats (chat_id) on delete cascade,
    event_id    text not null,
    sender_name text not null,
    sent_at     timestamptz not null,
    edited_at   timestamptz,
    epoch_id    bigint not null references key_epochs (id),
    body        text not null,
    primary key (chat_id, event_id)
);
create index if not exists messages_by_time on messages (sent_at desc);

create table if not exists settings (
    key   text primary key,
    value text not null
);

-- The owner's passkeys: the dashboard signs in with them.
create table if not exists passkeys (
    id           text primary key,
    name         text not null,
    credential   jsonb not null,
    created_at   timestamptz not null default now(),
    last_used_at timestamptz
);
