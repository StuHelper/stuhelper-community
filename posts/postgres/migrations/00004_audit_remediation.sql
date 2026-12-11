-- +goose Up
-- Remove legacy unused audit table superseded by community_posts.audit_logs.
DROP TABLE IF EXISTS community_posts.audit;

-- Track account closures processed by community_posts for idempotent anonymization.
CREATE TABLE IF NOT EXISTS community_posts.closed_owners (
    closure_id text PRIMARY KEY,
    owner_issuer text NOT NULL,
    owner_subject text NOT NULL,
    closed_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS closed_owners_owner ON community_posts.closed_owners (owner_issuer, owner_subject);
REVOKE ALL ON TABLE community_posts.closed_owners FROM PUBLIC;

-- Tighten valid_boya_attendance_tags to require non-empty stages.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION community_posts.valid_boya_attendance_tags(tags jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog AS $function$
    SELECT CASE WHEN jsonb_typeof(tags) = 'array' THEN (
        SELECT count(*) BETWEEN 1 AND 4
            AND count(DISTINCT tag->>'method') = count(*)
            AND bool_and(
                tag->>'method' IN ('self', 'qr', 'signature', 'roll_call')
                AND tag ? 'stages'
                AND tag->'stages' IN ('["check_in"]'::jsonb, '["check_out"]'::jsonb, '["check_in","check_out"]'::jsonb)
                AND (NOT tag ? 'has_location' OR (tag->>'method' = 'qr' AND jsonb_typeof(tag->'has_location') = 'boolean'))
            )
        FROM jsonb_array_elements(tags) AS item(tag)
    ) ELSE false END
$function$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION community_posts.valid_boya_attendance_tags(jsonb) FROM PUBLIC;

-- Supporting indexes for per-owner material caps, receipt pruning, and audit queries.
CREATE INDEX IF NOT EXISTS boya_materials_owner_course
    ON community_posts.boya_materials (school_id, boya_course_id, author_issuer, author_subject)
    WHERE state IN ('published', 'pending_review');
CREATE INDEX IF NOT EXISTS idempotency_receipts_created_at
    ON community_posts.idempotency_receipts (created_at);
CREATE INDEX IF NOT EXISTS audit_logs_occurred_at
    ON community_posts.audit_logs (occurred_at DESC, id DESC);

-- +goose Down
DROP INDEX IF EXISTS community_posts.audit_logs_occurred_at;
DROP INDEX IF EXISTS community_posts.idempotency_receipts_created_at;
DROP INDEX IF EXISTS community_posts.boya_materials_owner_course;
DROP TABLE IF EXISTS community_posts.closed_owners;
