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
SELECT count(*)::bigint AS total_rooms,
       coalesce(max(revision), 0)::bigint AS latest_revision,
       coalesce(bit_xor(hashtextextended(id::text || ':' || revision::text || ':' || status, 0)), 0)::bigint AS digest
FROM community_chat.rooms
WHERE school_id = $1 AND status = 'active';

-- name: CheckChatRuntimeUnsafe :one
SELECT (
    rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls
    OR has_schema_privilege(current_user, 'community_chat', 'CREATE')
    OR has_database_privilege(current_user, current_database(), 'CREATE')
    OR pg_has_role(current_user, 'pg_read_all_data', 'MEMBER')
    OR pg_has_role(current_user, 'pg_write_all_data', 'MEMBER')
    OR has_table_privilege(current_user, 'community_chat.audit', 'UPDATE')
    OR has_table_privilege(current_user, 'community_chat.audit', 'DELETE')
    OR has_table_privilege(current_user, 'community_chat.audit', 'TRUNCATE')
    OR has_table_privilege(current_user, 'community_chat.outbox_events', 'DELETE')
    OR has_table_privilege(current_user, 'community_chat.outbox_events', 'TRUNCATE')
)::boolean AS unsafe
FROM pg_catalog.pg_roles
WHERE rolname = current_user;

-- name: CallPruneDeliveredOutbox :one
SELECT community_chat.prune_delivered_outbox($1::timestamptz, $2::integer)::bigint;
