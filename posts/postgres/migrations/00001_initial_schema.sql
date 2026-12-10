-- +goose Up
CREATE SCHEMA IF NOT EXISTS community_posts;
REVOKE ALL ON SCHEMA community_posts FROM PUBLIC;

CREATE TABLE IF NOT EXISTS community_posts.posts (
 id uuid PRIMARY KEY DEFAULT pg_catalog.uuidv7(),
 school_id text NOT NULL,
 author_key text NOT NULL,
 category text NOT NULL DEFAULT 'general',
 title text NOT NULL,
 body text NOT NULL,
 status text NOT NULL DEFAULT 'published' CHECK (status IN ('published', 'hidden', 'deleted')),
 revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS community_posts_school_created ON community_posts.posts (school_id, status, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS community_posts_author ON community_posts.posts (author_key, created_at DESC);

CREATE TABLE IF NOT EXISTS community_posts.audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 actor text NOT NULL,
 action text NOT NULL,
 target text NOT NULL,
 school_id text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS community_posts_audit_school ON community_posts.audit (school_id, created_at DESC);

CREATE TABLE IF NOT EXISTS community_posts.outbox_events (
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
CREATE INDEX IF NOT EXISTS outbox_ready ON community_posts.outbox_events (next_attempt_at, seq)
 WHERE status IN ('pending', 'delivering');
CREATE INDEX IF NOT EXISTS outbox_aggregate_order ON community_posts.outbox_events (aggregate_id, seq)
 WHERE status IN ('pending', 'delivering', 'dead_letter');

CREATE TABLE IF NOT EXISTS community_posts.inbox_receipts (
 event_id uuid PRIMARY KEY,
 aggregate_key text NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE IF NOT EXISTS community_posts.inbox_revisions (
 aggregate_key text PRIMARY KEY,
 revision bigint NOT NULL CHECK (revision > 0)
);

REVOKE ALL ON ALL TABLES IN SCHEMA community_posts FROM PUBLIC;
