-- name: CheckClosedOwner :one
SELECT EXISTS(SELECT 1 FROM community_posts.closed_owners WHERE owner_hash=$1)::boolean AS closed;

-- name: ClaimClosure :execrows
INSERT INTO community_posts.closed_owners(owner_hash,closure_hash) VALUES ($1,$2)
ON CONFLICT(owner_hash) DO NOTHING;

-- name: GetClosureHash :one
SELECT closure_hash FROM community_posts.closed_owners WHERE owner_hash=$1;

-- name: ListOwnerEntries :many
SELECT id, school_id, 'community_comment'::text AS kind FROM community_posts.comments AS entry WHERE entry.author_issuer=$1 AND entry.author_subject=$2
UNION ALL SELECT id, school_id, 'community_post'::text FROM community_posts.posts AS entry WHERE entry.author_issuer=$1 AND entry.author_subject=$2
UNION ALL SELECT id, school_id, 'boya_material'::text FROM community_posts.boya_materials AS entry WHERE entry.author_issuer=$1 AND entry.author_subject=$2
ORDER BY kind,school_id,id;

-- name: AnonymizePosts :exec
UPDATE community_posts.posts SET author_issuer='', author_subject=CASE WHEN anonymous THEN '' ELSE $3::text END,
    title=CASE WHEN state='deleted' THEN '' ELSE title END, body=CASE WHEN state='deleted' THEN '' ELSE body END,
    tags=CASE WHEN state='deleted' THEN '{}'::text[] ELSE tags END,
    mutual_aid=CASE WHEN mutual_aid IS NOT NULL THEN mutual_aid - 'contact_hint' ELSE NULL END
WHERE author_issuer=$1 AND author_subject=$2;

-- name: AnonymizeComments :exec
UPDATE community_posts.comments SET author_issuer='', author_subject=CASE WHEN anonymous THEN '' ELSE $3::text END,
    body=CASE WHEN state='deleted' THEN '' ELSE body END
WHERE author_issuer=$1 AND author_subject=$2;

-- name: AnonymizeMaterials :exec
UPDATE community_posts.boya_materials SET author_issuer='', author_subject=CASE WHEN anonymous THEN '' ELSE $3::text END,
    images='{}',check_in_image='',check_out_image='',check_in_qr_payload='',check_out_qr_payload=''
WHERE author_issuer=$1 AND author_subject=$2;

-- name: ListOwnerReactions :many
SELECT school_id,post_id,action FROM community_posts.reactions WHERE actor_issuer=$1 AND actor_subject=$2
ORDER BY school_id,post_id,action;

-- name: ClearOwnerReceipts :exec
DELETE FROM community_posts.idempotency_receipts WHERE actor_issuer=$1 AND actor_subject=$2;
