-- name: LockReceipt :exec
SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0));

-- name: GetReceipt :one
SELECT digest, result
FROM community_posts.idempotency_receipts
WHERE actor_issuer = $1 AND actor_subject = $2 AND school_id = $3 AND key = $4;

-- name: SaveReceipt :exec
INSERT INTO community_posts.idempotency_receipts (
    actor_issuer, actor_subject, school_id, key, digest, result, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InsertAuditLog :exec
INSERT INTO community_posts.audit_logs (
    id, actor_issuer, actor_subject, school_id, object_id, action, result, revision, occurred_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: CallPruneDeliveredOutbox :one
SELECT community_posts.prune_delivered_outbox($1::timestamptz, $2::integer)::bigint;

-- name: PruneExpiredReceipts :execrows
DELETE FROM community_posts.idempotency_receipts AS target
WHERE target.ctid IN (
    SELECT ir.ctid
    FROM community_posts.idempotency_receipts AS ir
    WHERE ir.created_at < $1
    ORDER BY ir.created_at ASC
    LIMIT $2
);

-- name: CheckRuntimeUnsafe :one
SELECT (
    rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls
    OR has_schema_privilege(current_user, 'community_posts', 'CREATE')
    OR has_database_privilege(current_user, current_database(), 'CREATE')
    OR pg_has_role(current_user, 'pg_read_all_data', 'MEMBER')
    OR pg_has_role(current_user, 'pg_write_all_data', 'MEMBER')
    OR has_table_privilege(current_user, 'community_posts.audit_logs', 'UPDATE')
    OR has_table_privilege(current_user, 'community_posts.audit_logs', 'DELETE')
    OR has_table_privilege(current_user, 'community_posts.audit_logs', 'TRUNCATE')
    OR has_table_privilege(current_user, 'community_posts.outbox_events', 'DELETE')
    OR has_table_privilege(current_user, 'community_posts.outbox_events', 'TRUNCATE')
    OR (
        to_regnamespace('community_chat') IS NOT NULL
        AND (
            has_schema_privilege(current_user, 'community_chat', 'CREATE')
            OR (to_regclass('community_chat.audit') IS NOT NULL AND (
                has_table_privilege(current_user, 'community_chat.audit', 'UPDATE')
                OR has_table_privilege(current_user, 'community_chat.audit', 'DELETE')
                OR has_table_privilege(current_user, 'community_chat.audit', 'TRUNCATE')
            ))
            OR (to_regclass('community_chat.outbox_events') IS NOT NULL AND (
                has_table_privilege(current_user, 'community_chat.outbox_events', 'DELETE')
                OR has_table_privilege(current_user, 'community_chat.outbox_events', 'TRUNCATE')
            ))
        )
    )
    OR EXISTS (
        SELECT 1 FROM pg_catalog.pg_namespace
        WHERE nspname NOT IN ('community_posts', 'community_chat', 'public', 'information_schema')
          AND nspname NOT LIKE 'pg_%'
          AND has_schema_privilege(current_user, oid, 'USAGE')
    )
)::boolean AS unsafe
FROM pg_catalog.pg_roles
WHERE rolname = current_user;
