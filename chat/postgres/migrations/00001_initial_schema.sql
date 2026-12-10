-- +goose Up
CREATE SCHEMA IF NOT EXISTS community_chat;
REVOKE ALL ON SCHEMA community_chat FROM PUBLIC;

CREATE TABLE IF NOT EXISTS community_chat.rooms (
 id uuid PRIMARY KEY DEFAULT pg_catalog.uuidv7(),
 school_id text NOT NULL,
 slug text NOT NULL,
 title text NOT NULL,
 status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'archived')),
 revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE (school_id, slug)
);
CREATE INDEX IF NOT EXISTS community_chat_rooms_school ON community_chat.rooms (school_id, status, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS community_chat.audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 actor text NOT NULL,
 action text NOT NULL,
 target text NOT NULL,
 school_id text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS community_chat_audit_school ON community_chat.audit (school_id, created_at DESC);

CREATE TABLE IF NOT EXISTS community_chat.outbox_events (
 seq bigint GENERATED ALWAYS AS IDENTITY UNIQUE NOT NULL,
 id uuid PRIMARY KEY DEFAULT pg_catalog.uuidv7(),
 topic text NOT NULL,
 aggregate_id text NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0),
 payload jsonb NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivering', 'delivered', 'dead_letter')),
 attempts integer NOT NULL DEFAULT 0,
 first_failed_at timestamptz,
 next_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 lease_owner text,
 lease_until timestamptz,
 sent_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS outbox_ready ON community_chat.outbox_events (next_attempt_at, seq)
 WHERE status IN ('pending', 'delivering');
CREATE INDEX IF NOT EXISTS outbox_aggregate_order ON community_chat.outbox_events (aggregate_id, seq)
 WHERE status IN ('pending', 'delivering', 'dead_letter');

CREATE TABLE IF NOT EXISTS community_chat.inbox_receipts (
 event_id uuid PRIMARY KEY,
 aggregate_key text NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS community_chat.inbox_revisions (
 aggregate_key text PRIMARY KEY,
 revision bigint NOT NULL CHECK (revision > 0)
);

REVOKE ALL ON ALL TABLES IN SCHEMA community_chat FROM PUBLIC;
