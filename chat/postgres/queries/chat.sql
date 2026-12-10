-- name: CreateRoom :one
INSERT INTO community_chat.rooms (school_id, slug, title)
VALUES ($1, $2, $3)
RETURNING id::text, school_id, slug, title, status, revision, created_at, updated_at;

-- name: GetRoom :one
SELECT id::text, school_id, slug, title, status, revision, created_at, updated_at
FROM community_chat.rooms
WHERE id = $1 AND school_id = $2;

-- name: InsertAudit :exec
INSERT INTO community_chat.audit (actor, action, target, school_id, payload)
VALUES ($1, $2, $3, $4, $5);

-- name: SchoolRoomSummary :one
SELECT count(*)::bigint AS total_rooms, coalesce(max(revision), 0)::bigint AS latest_revision
FROM community_chat.rooms
WHERE school_id = $1 AND status = 'active';

-- name: CallPruneDeliveredOutbox :one
SELECT community_chat.prune_delivered_outbox($1::timestamptz, $2::integer)::bigint;
