-- name: GetPost :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       zone, channel, title, body, tags, images, media_revision, linked_target, mutual_aid,
       like_count, collect_count, comment_count, coalesce(boya_course_id, '')::text AS boya_course_id
FROM community_posts.posts
WHERE id = $1 AND school_id = $2;

-- name: GetPostForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       zone, channel, title, body, tags, images, media_revision, linked_target, mutual_aid,
       like_count, collect_count, comment_count, coalesce(boya_course_id, '')::text AS boya_course_id
FROM community_posts.posts
WHERE id = $1 AND school_id = $2
FOR UPDATE;

-- name: GetPostByID :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       zone, channel, title, body, tags, images, media_revision, linked_target, mutual_aid,
       like_count, collect_count, comment_count, coalesce(boya_course_id, '')::text AS boya_course_id
FROM community_posts.posts
WHERE id = $1;

-- name: GetPostByIDForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       zone, channel, title, body, tags, images, media_revision, linked_target, mutual_aid,
       like_count, collect_count, comment_count, coalesce(boya_course_id, '')::text AS boya_course_id
FROM community_posts.posts
WHERE id = $1
FOR UPDATE;

-- name: InsertPost :exec
INSERT INTO community_posts.posts (
    id, school_id, author_issuer, author_subject, zone, channel, title, body, tags,
    anonymous, state, revision, images, media_revision, linked_target, mutual_aid,
    boya_course_id, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9,
    $10, $11, $12, $13, $14, $15, $16,
    nullif($17::text, ''), $18, $19
);

-- name: UpdatePost :execrows
UPDATE community_posts.posts
SET title = $3,
    body = $4,
    tags = $5,
    anonymous = $6,
    state = $7,
    revision = $8,
    images = $9,
    media_revision = $10,
    linked_target = $11,
    mutual_aid = $12,
    boya_course_id = nullif($13::text, ''),
    updated_at = $14
WHERE school_id = $1 AND id = $2 AND revision = $15;

-- name: AdjustPostComments :execrows
UPDATE community_posts.posts
SET comment_count = comment_count + $3
WHERE school_id = $1 AND id = $2;

-- name: InsertReaction :execrows
INSERT INTO community_posts.reactions (school_id, post_id, actor_issuer, actor_subject, action)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT DO NOTHING;

-- name: DeleteReaction :execrows
DELETE FROM community_posts.reactions
WHERE school_id = $1 AND post_id = $2 AND actor_issuer = $3 AND actor_subject = $4 AND action = $5;

-- name: AdjustPostLikeCount :one
UPDATE community_posts.posts
SET like_count = like_count + $3
WHERE school_id = $1 AND id = $2
RETURNING like_count;

-- name: AdjustPostCollectCount :one
UPDATE community_posts.posts
SET collect_count = collect_count + $3
WHERE school_id = $1 AND id = $2
RETURNING collect_count;

-- name: GetReactionState :one
SELECT coalesce(bool_or(action = 'like'), false)::boolean AS liked,
       coalesce(bool_or(action = 'collect'), false)::boolean AS collected
FROM community_posts.reactions
WHERE school_id = $1 AND post_id = $2 AND actor_issuer = $3 AND actor_subject = $4;

-- name: ListViewerReactionsByPosts :many
SELECT post_id,
       coalesce(bool_or(action = 'like'), false)::boolean AS liked,
       coalesce(bool_or(action = 'collect'), false)::boolean AS collected
FROM community_posts.reactions
WHERE school_id = $1 AND post_id = ANY($2::text[]) AND actor_issuer = $3 AND actor_subject = $4
GROUP BY post_id;

-- name: InsertClosedOwner :execrows
INSERT INTO community_posts.closed_owners (closure_id, owner_issuer, owner_subject, closed_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (closure_id) DO NOTHING;

-- name: ListOwnerPostsForClosure :many
SELECT id, school_id, state, revision, images, media_revision, coalesce(boya_course_id, '')::text AS boya_course_id
FROM community_posts.posts
WHERE author_issuer = $1 AND author_subject = $2
FOR UPDATE;

-- name: AnonymizeOwnerPosts :exec
UPDATE community_posts.posts
SET author_issuer = $3,
    author_subject = $4,
    anonymous = true,
    state = CASE WHEN state = 'pending_review' THEN 'deleted' ELSE state END,
    images = '{}'::text[],
    mutual_aid = CASE WHEN mutual_aid IS NULL THEN NULL ELSE mutual_aid - 'contact_hint' END,
    revision = revision + 1,
    updated_at = $5
WHERE author_issuer = $1 AND author_subject = $2;

-- name: AnonymizeOwnerComments :exec
UPDATE community_posts.comments
SET author_issuer = $3,
    author_subject = $4,
    anonymous = true,
    state = CASE WHEN state = 'pending_review' THEN 'deleted' ELSE state END,
    revision = revision + 1,
    updated_at = $5
WHERE author_issuer = $1 AND author_subject = $2;

-- name: ListOwnerBoyaMaterialsForClosure :many
SELECT id, school_id, boya_course_id, state, revision, images, media_revision
FROM community_posts.boya_materials
WHERE author_issuer = $1 AND author_subject = $2
FOR UPDATE;

-- name: AnonymizeOwnerBoyaMaterials :exec
UPDATE community_posts.boya_materials
SET author_issuer = $3,
    author_subject = $4,
    anonymous = true,
    state = CASE WHEN state = 'pending_review' THEN 'deleted' ELSE state END,
    images = '{}'::text[],
    check_in_image = '',
    check_out_image = '',
    revision = revision + 1,
    updated_at = $5
WHERE author_issuer = $1 AND author_subject = $2;

-- name: AnonymizeOwnerReactions :exec
UPDATE community_posts.reactions
SET actor_issuer = $3,
    actor_subject = $4
WHERE actor_issuer = $1 AND actor_subject = $2;

-- name: DeleteOwnerReceipts :exec
DELETE FROM community_posts.idempotency_receipts
WHERE actor_issuer = $1 AND actor_subject = $2;

-- name: GetComment :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       post_id, body
FROM community_posts.comments
WHERE id = $1 AND school_id = $2;

-- name: GetCommentForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       post_id, body
FROM community_posts.comments
WHERE id = $1 AND school_id = $2
FOR UPDATE;

-- name: GetCommentByID :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       post_id, body
FROM community_posts.comments
WHERE id = $1;

-- name: GetCommentByIDForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       post_id, body
FROM community_posts.comments
WHERE id = $1
FOR UPDATE;

-- name: InsertComment :exec
INSERT INTO community_posts.comments (
    id, school_id, post_id, author_issuer, author_subject, body, anonymous, state, revision, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: UpdateComment :execrows
UPDATE community_posts.comments
SET state = $3, revision = $4, updated_at = $5
WHERE school_id = $1 AND id = $2 AND revision = $6;

-- name: GetBoyaMaterial :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       boya_course_id, title, description, tags, images, media_revision,
       attendance_tags, check_in_qr_payload, check_in_image, check_out_qr_payload, check_out_image
FROM community_posts.boya_materials
WHERE id = $1 AND school_id = $2;

-- name: GetBoyaMaterialForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       boya_course_id, title, description, tags, images, media_revision,
       attendance_tags, check_in_qr_payload, check_in_image, check_out_qr_payload, check_out_image
FROM community_posts.boya_materials
WHERE id = $1 AND school_id = $2
FOR UPDATE;

-- name: GetBoyaMaterialByID :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       boya_course_id, title, description, tags, images, media_revision,
       attendance_tags, check_in_qr_payload, check_in_image, check_out_qr_payload, check_out_image
FROM community_posts.boya_materials
WHERE id = $1;

-- name: GetBoyaMaterialByIDForUpdate :one
SELECT id, school_id, author_issuer, author_subject, state, revision, created_at, updated_at, anonymous,
       boya_course_id, title, description, tags, images, media_revision,
       attendance_tags, check_in_qr_payload, check_in_image, check_out_qr_payload, check_out_image
FROM community_posts.boya_materials
WHERE id = $1
FOR UPDATE;

-- name: InsertBoyaMaterial :exec
INSERT INTO community_posts.boya_materials (
    id, school_id, boya_course_id, author_issuer, author_subject, title, description, tags, images,
    media_revision, anonymous, state, revision, created_at, updated_at,
    attendance_tags, check_in_qr_payload, check_in_image, check_out_qr_payload, check_out_image
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9,
    $10, $11, $12, $13, $14, $15,
    $16, $17, $18, $19, $20
);

-- name: UpdateBoyaMaterial :execrows
UPDATE community_posts.boya_materials
SET state = $3, revision = $4, updated_at = $5, media_revision = $6
WHERE school_id = $1 AND id = $2 AND revision = $7;

-- name: SchoolPostSummary :one
SELECT count(*)::bigint AS total_posts,
       coalesce(max(revision), 0)::bigint AS latest_revision,
       coalesce(bit_xor(hashtextextended(id || ':' || revision::text || ':' || state || ':' || like_count::text || ':' || collect_count::text || ':' || comment_count::text, 0)), 0)::bigint AS digest
FROM community_posts.posts
WHERE school_id = $1 AND state = 'published';

-- name: CommentsPostRevision :one
SELECT count(*)::bigint AS total_comments,
       coalesce(sum(revision), 0)::bigint AS revision_sum,
       coalesce(bit_xor(hashtextextended(id || ':' || revision::text || ':' || state, 0)), 0)::bigint AS digest
FROM community_posts.comments
WHERE school_id = $1 AND post_id = $2;

-- name: BoyaMaterialsCourseRevision :one
SELECT count(*)::bigint AS total_materials,
       coalesce(sum(revision), 0)::bigint AS revision_sum,
       coalesce(bit_xor(hashtextextended(id || ':' || revision::text || ':' || state, 0)), 0)::bigint AS digest
FROM community_posts.boya_materials
WHERE school_id = $1 AND boya_course_id = $2;
