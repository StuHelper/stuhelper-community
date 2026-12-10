-- +goose Up
CREATE INDEX IF NOT EXISTS community_posts_outbox_delivered_sent_at
 ON community_posts.outbox_events (sent_at, seq)
 WHERE status = 'delivered' AND sent_at IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION community_posts.prune_delivered_outbox(p_before timestamptz, p_limit integer)
RETURNS bigint
LANGUAGE sql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
 WITH due AS (
  SELECT id
  FROM community_posts.outbox_events
  WHERE status = 'delivered'
    AND sent_at IS NOT NULL
    AND sent_at <= p_before
  ORDER BY sent_at, seq
  LIMIT least(greatest(p_limit, 0), 1000)
  FOR UPDATE SKIP LOCKED
 ),
 deleted AS (
  DELETE FROM community_posts.outbox_events e
  USING due
  WHERE e.id = due.id
  RETURNING 1
 )
 SELECT count(*)::bigint FROM deleted;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION community_posts.prune_delivered_outbox(timestamptz, integer) FROM PUBLIC;

-- +goose Down
DROP FUNCTION IF EXISTS community_posts.prune_delivered_outbox(timestamptz, integer);
DROP INDEX IF EXISTS community_posts.community_posts_outbox_delivered_sent_at;
