-- name: CreatePost :one
INSERT INTO community_posts.posts (school_id, author_key, category, title, body)
VALUES ($1, $2, $3, $4, $5)
RETURNING id::text, school_id, author_key, category, title, body, status, revision, created_at, updated_at;

-- name: GetPost :one
SELECT id::text, school_id, author_key, category, title, body, status, revision, created_at, updated_at
FROM community_posts.posts
WHERE id = $1 AND school_id = $2;

-- name: InsertAudit :exec
INSERT INTO community_posts.audit (actor, action, target, school_id, payload)
VALUES ($1, $2, $3, $4, $5);

-- name: SchoolPostSummary :one
SELECT count(*)::bigint AS total_posts, coalesce(max(revision), 0)::bigint AS latest_revision
FROM community_posts.posts
WHERE school_id = $1 AND status = 'published';

-- name: CallPruneDeliveredOutbox :one
SELECT community_posts.prune_delivered_outbox($1::timestamptz, $2::integer)::bigint;
