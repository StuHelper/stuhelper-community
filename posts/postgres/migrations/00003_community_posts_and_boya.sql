-- +goose Up
-- Evolve community_posts from initial skeleton into the full campus community
-- posts, mutual aid, and Boya course / attendance materials schema.
-- Standard platform outbox_events, inbox_receipts, inbox_revisions, and
-- prune_delivered_outbox from migrations 00001 and 00002 remain untouched.

DROP TABLE IF EXISTS community_posts.posts;

CREATE TABLE community_posts.boya_courses (
    id text PRIMARY KEY,
    school_id text NOT NULL,
    external_id text NOT NULL,
    course_name text NOT NULL,
    category_name text NOT NULL,
    campus_name text NOT NULL,
    college_name text NOT NULL,
    teacher_name text NOT NULL,
    location text NOT NULL,
    start_at timestamptz,
    end_at timestamptz,
    select_start_at timestamptz,
    select_end_at timestamptz,
    cancel_end_at timestamptz,
    max_count integer NOT NULL CHECK (max_count >= 0),
    description text NOT NULL,
    semester_name text NOT NULL,
    state text NOT NULL CHECK (state IN ('published', 'restricted', 'removed')),
    material_image_count integer NOT NULL DEFAULT 0 CHECK (material_image_count >= 0),
    post_count integer NOT NULL DEFAULT 0 CHECK (post_count >= 0),
    synced_at timestamptz NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    default_sign_type text NOT NULL DEFAULT '' CHECK (default_sign_type IN ('', 'regular', 'self')),
    select_type text NOT NULL DEFAULT '' CHECK (select_type IN ('', 'direct', 'lottery')),
    description_html text NOT NULL DEFAULT '' CHECK (char_length(description_html) <= 32000),
    description_images jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(description_images) = 'array' AND jsonb_array_length(description_images) <= 20),
    audience_group text NOT NULL DEFAULT '' CHECK (char_length(audience_group) <= 255),
    audience_term text NOT NULL DEFAULT '' CHECK (char_length(audience_term) <= 255),
    audience_college text NOT NULL DEFAULT '' CHECK (char_length(audience_college) <= 500),
    has_homework boolean NOT NULL DEFAULT false,
    homework_requirement text NOT NULL DEFAULT '' CHECK (char_length(homework_requirement) <= 4000),
    homework_start_at timestamptz,
    homework_end_at timestamptz,
    category_full_name text NOT NULL DEFAULT '' CHECK (char_length(category_full_name) <= 255),
    contact_name text NOT NULL DEFAULT '' CHECK (char_length(contact_name) <= 128),
    contact_phone text NOT NULL DEFAULT '' CHECK (char_length(contact_phone) <= 64),
    UNIQUE (school_id, id),
    UNIQUE (school_id, external_id)
);
CREATE INDEX boya_courses_start_page ON community_posts.boya_courses (school_id, start_at DESC NULLS LAST, id DESC) WHERE state = 'published';

CREATE TABLE community_posts.posts (
    id text PRIMARY KEY,
    school_id text NOT NULL,
    author_issuer text NOT NULL,
    author_subject text NOT NULL,
    zone text NOT NULL,
    channel text NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    tags text[] NOT NULL CHECK (cardinality(tags) <= 4),
    anonymous boolean NOT NULL,
    state text NOT NULL CHECK (state IN ('pending_review', 'published', 'restricted', 'removed', 'deleted')),
    revision bigint NOT NULL CHECK (revision > 0),
    images text[] NOT NULL CHECK (cardinality(images) <= 9),
    media_revision bigint NOT NULL CHECK (media_revision > 0),
    linked_target jsonb,
    mutual_aid jsonb,
    boya_course_id text,
    like_count integer NOT NULL DEFAULT 0 CHECK (like_count >= 0),
    collect_count integer NOT NULL DEFAULT 0 CHECK (collect_count >= 0),
    comment_count integer NOT NULL DEFAULT 0 CHECK (comment_count >= 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    UNIQUE (school_id, id),
    FOREIGN KEY (school_id, boya_course_id) REFERENCES community_posts.boya_courses (school_id, id),
    CHECK (
        (zone = 'square' AND channel IN ('course', 'resource', 'campus', 'market', 'team') AND mutual_aid IS NULL)
        OR (zone = 'mutual_aid' AND channel IN ('errand', 'agency', 'boya') AND mutual_aid IS NOT NULL)
    )
);
CREATE INDEX posts_school_page ON community_posts.posts (school_id, created_at DESC, id DESC) WHERE state IN ('published', 'pending_review');
CREATE INDEX posts_author ON community_posts.posts (author_issuer, author_subject, created_at DESC);

CREATE TABLE community_posts.comments (
    id text PRIMARY KEY,
    school_id text NOT NULL,
    post_id text NOT NULL,
    author_issuer text NOT NULL,
    author_subject text NOT NULL,
    body text NOT NULL,
    anonymous boolean NOT NULL,
    state text NOT NULL CHECK (state IN ('pending_review', 'published', 'restricted', 'removed', 'deleted')),
    revision bigint NOT NULL CHECK (revision > 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    FOREIGN KEY (school_id, post_id) REFERENCES community_posts.posts (school_id, id)
);
CREATE INDEX comments_post_page ON community_posts.comments (school_id, post_id, created_at DESC, id DESC) WHERE state IN ('published', 'pending_review');

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION community_posts.valid_boya_attendance_tags(tags jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog AS $function$
    SELECT CASE WHEN jsonb_typeof(tags) = 'array' THEN (
        SELECT count(*) BETWEEN 1 AND 4
            AND count(DISTINCT tag->>'method') = count(*)
            AND bool_and(
                tag->>'method' IN ('self', 'qr', 'signature', 'roll_call')
                AND (NOT tag ? 'stages' OR tag->'stages' IN ('[]', '["check_in"]', '["check_out"]', '["check_in","check_out"]'))
                AND (NOT tag ? 'has_location' OR (tag->>'method' = 'qr' AND jsonb_typeof(tag->'has_location') = 'boolean'))
            )
        FROM jsonb_array_elements(tags) AS item(tag)
    ) ELSE false END
$function$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION community_posts.valid_boya_attendance_tags(jsonb) FROM PUBLIC;

CREATE TABLE community_posts.boya_materials (
    id text PRIMARY KEY,
    school_id text NOT NULL,
    boya_course_id text NOT NULL,
    author_issuer text NOT NULL,
    author_subject text NOT NULL,
    title text NOT NULL DEFAULT '',
    description text NOT NULL,
    tags text[] NOT NULL CHECK (cardinality(tags) <= 4),
    images text[] NOT NULL CHECK (cardinality(images) <= 2),
    media_revision bigint NOT NULL CHECK (media_revision > 0),
    anonymous boolean NOT NULL,
    state text NOT NULL CHECK (state IN ('pending_review', 'published', 'restricted', 'removed', 'deleted')),
    revision bigint NOT NULL CHECK (revision > 0),
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    attendance_tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    check_in_qr_payload text NOT NULL DEFAULT '',
    check_in_image text NOT NULL DEFAULT '',
    check_out_qr_payload text NOT NULL DEFAULT '',
    check_out_image text NOT NULL DEFAULT '',
    CONSTRAINT boya_materials_attendance_tags_check CHECK (community_posts.valid_boya_attendance_tags(attendance_tags)),
    CONSTRAINT boya_materials_stage_images_check CHECK (
        images = array_remove(ARRAY[check_in_image, check_out_image], '') AND
        (check_in_image = '' OR check_in_image ~ '^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$') AND
        (check_out_image = '' OR check_out_image ~ '^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$') AND
        (check_in_image = '' OR check_in_image <> check_out_image)
    ),
    CONSTRAINT boya_materials_qr_payload_check CHECK (
        char_length(check_in_qr_payload) <= 2048 AND octet_length(check_in_qr_payload) <= 2048 AND
        char_length(check_out_qr_payload) <= 2048 AND octet_length(check_out_qr_payload) <= 2048 AND
        (check_in_qr_payload || check_out_qr_payload) !~ U&'[\0001-\001F\007F]' AND
        check_in_qr_payload = btrim(check_in_qr_payload, U&'\0020\0085\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000') AND
        check_out_qr_payload = btrim(check_out_qr_payload, U&'\0020\0085\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000') AND
        check_in_qr_payload COLLATE "C" !~* '^(javascript|data|vbscript):' AND
        check_out_qr_payload COLLATE "C" !~* '^(javascript|data|vbscript):'
    ),
    CONSTRAINT boya_materials_check_in_attachment_check CHECK (
        (check_in_qr_payload = '' AND check_in_image = '') OR (
            attendance_tags @> '[{"method":"qr","stages":["check_in"]}]' AND
            (check_in_qr_payload = '' OR check_in_image = '')
        )
    ),
    CONSTRAINT boya_materials_check_out_attachment_check CHECK (
        (check_out_qr_payload = '' AND check_out_image = '') OR (
            attendance_tags @> '[{"method":"qr","stages":["check_out"]}]' AND
            (check_out_qr_payload = '' OR check_out_image = '')
        )
    ),
    FOREIGN KEY (school_id, boya_course_id) REFERENCES community_posts.boya_courses (school_id, id)
);
CREATE INDEX boya_materials_course_page ON community_posts.boya_materials (school_id, boya_course_id, created_at DESC, id DESC) WHERE state IN ('published', 'pending_review');
CREATE INDEX boya_materials_published_reports ON community_posts.boya_materials (school_id, boya_course_id, created_at, id) WHERE state = 'published';

CREATE TABLE community_posts.reactions (
    school_id text NOT NULL,
    post_id text NOT NULL,
    actor_issuer text NOT NULL,
    actor_subject text NOT NULL,
    action text NOT NULL CHECK (action IN ('like', 'collect')),
    PRIMARY KEY (school_id, post_id, actor_issuer, actor_subject, action),
    FOREIGN KEY (school_id, post_id) REFERENCES community_posts.posts (school_id, id)
);

CREATE TABLE community_posts.idempotency_receipts (
    actor_issuer text NOT NULL,
    actor_subject text NOT NULL,
    school_id text NOT NULL,
    key text NOT NULL,
    digest text NOT NULL,
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (actor_issuer, actor_subject, school_id, key)
);

CREATE TABLE community_posts.audit_logs (
    id text PRIMARY KEY,
    actor_issuer text NOT NULL,
    actor_subject text NOT NULL,
    school_id text NOT NULL,
    object_id text NOT NULL,
    action text NOT NULL,
    result text NOT NULL CHECK (result IN ('success', 'denied')),
    revision bigint NOT NULL,
    occurred_at timestamptz NOT NULL
);
CREATE INDEX audit_logs_object ON community_posts.audit_logs (school_id, object_id, occurred_at);

REVOKE ALL ON ALL TABLES IN SCHEMA community_posts FROM PUBLIC;
