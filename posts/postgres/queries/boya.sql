-- name: GetBoyaCourse :one
SELECT id, school_id, external_id, course_name, category_name, campus_name, college_name, teacher_name, location,
       start_at, end_at, select_start_at, select_end_at, cancel_end_at, max_count, description, semester_name,
       state, material_image_count, post_count, synced_at, revision,
       default_sign_type, select_type, description_html, description_images, audience_group, audience_term,
       audience_college, has_homework, homework_requirement, homework_start_at, homework_end_at,
       category_full_name, contact_name, contact_phone
FROM community_posts.boya_courses
WHERE school_id = $1 AND id = $2;

-- name: GetBoyaCourseForUpdate :one
SELECT id, school_id, external_id, course_name, category_name, campus_name, college_name, teacher_name, location,
       start_at, end_at, select_start_at, select_end_at, cancel_end_at, max_count, description, semester_name,
       state, material_image_count, post_count, synced_at, revision,
       default_sign_type, select_type, description_html, description_images, audience_group, audience_term,
       audience_college, has_homework, homework_requirement, homework_start_at, homework_end_at,
       category_full_name, contact_name, contact_phone
FROM community_posts.boya_courses
WHERE school_id = $1 AND id = $2
FOR UPDATE;

-- name: GetPublicBoyaCourse :one
SELECT course.id, course.school_id, course.external_id, course.course_name, course.category_name,
       course.campus_name, course.college_name, course.teacher_name, course.location,
       course.start_at, course.end_at, course.select_start_at, course.select_end_at, course.cancel_end_at,
       course.max_count, course.description, course.semester_name, course.state,
       course.material_image_count, course.post_count, course.synced_at, course.revision,
       course.default_sign_type, course.select_type, course.description_html, course.description_images,
       course.audience_group, course.audience_term, course.audience_college, course.has_homework,
       course.homework_requirement, course.homework_start_at, course.homework_end_at,
       course.category_full_name, course.contact_name, course.contact_phone,
       coalesce((
           SELECT jsonb_agg(m.attendance_tags ORDER BY m.created_at ASC, m.id ASC)
           FROM community_posts.boya_materials AS m
           WHERE m.school_id = course.school_id AND m.boya_course_id = course.id AND m.state = 'published'
       ), '[]'::jsonb)::jsonb AS attendance_reports
FROM community_posts.boya_courses AS course
WHERE course.school_id = $1 AND course.id = $2 AND course.state = 'published';

-- name: UpsertBoyaCourse :one
INSERT INTO community_posts.boya_courses AS current (
    id, school_id, external_id, course_name, category_name, campus_name, college_name, teacher_name, location,
    start_at, end_at, select_start_at, select_end_at, cancel_end_at, max_count, description, semester_name,
    state, synced_at, default_sign_type, select_type, description_html, description_images, audience_group,
    audience_term, audience_college, has_homework, homework_requirement, homework_start_at, homework_end_at,
    category_full_name, contact_name, contact_phone
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9,
    $10, $11, $12, $13, $14, $15, $16, $17,
    $18, $19, $20, $21, $22, $23, $24,
    $25, $26, $27, $28, $29, $30,
    $31, $32, $33
)
ON CONFLICT (school_id, external_id) DO UPDATE SET
    course_name = excluded.course_name,
    category_name = excluded.category_name,
    campus_name = excluded.campus_name,
    college_name = excluded.college_name,
    teacher_name = excluded.teacher_name,
    location = excluded.location,
    start_at = excluded.start_at,
    end_at = excluded.end_at,
    select_start_at = excluded.select_start_at,
    select_end_at = excluded.select_end_at,
    cancel_end_at = excluded.cancel_end_at,
    max_count = excluded.max_count,
    description = excluded.description,
    semester_name = excluded.semester_name,
    state = excluded.state,
    synced_at = excluded.synced_at,
    revision = current.revision + 1,
    default_sign_type = excluded.default_sign_type,
    select_type = excluded.select_type,
    description_html = excluded.description_html,
    description_images = excluded.description_images,
    audience_group = excluded.audience_group,
    audience_term = excluded.audience_term,
    audience_college = excluded.audience_college,
    has_homework = excluded.has_homework,
    homework_requirement = excluded.homework_requirement,
    homework_start_at = excluded.homework_start_at,
    homework_end_at = excluded.homework_end_at,
    category_full_name = excluded.category_full_name,
    contact_name = excluded.contact_name,
    contact_phone = excluded.contact_phone
WHERE excluded.synced_at > current.synced_at
RETURNING id, school_id, external_id, course_name, category_name, campus_name, college_name, teacher_name, location,
          start_at, end_at, select_start_at, select_end_at, cancel_end_at, max_count, description, semester_name,
          state, material_image_count, post_count, synced_at, revision,
          default_sign_type, select_type, description_html, description_images, audience_group, audience_term,
          audience_college, has_homework, homework_requirement, homework_start_at, homework_end_at,
          category_full_name, contact_name, contact_phone;

-- name: GetBoyaCourseByExternalID :one
SELECT id, school_id, external_id, course_name, category_name, campus_name, college_name, teacher_name, location,
       start_at, end_at, select_start_at, select_end_at, cancel_end_at, max_count, description, semester_name,
       state, material_image_count, post_count, synced_at, revision,
       default_sign_type, select_type, description_html, description_images, audience_group, audience_term,
       audience_college, has_homework, homework_requirement, homework_start_at, homework_end_at,
       category_full_name, contact_name, contact_phone
FROM community_posts.boya_courses
WHERE school_id = $1 AND external_id = $2;

-- name: GetBoyaWatermark :one
SELECT coalesce((
    SELECT bc.external_id FROM community_posts.boya_courses AS bc
    WHERE bc.school_id = $1
    ORDER BY (CASE WHEN bc.external_id ~ '^[0-9]+$' THEN bc.external_id::numeric END) DESC NULLS LAST, bc.external_id DESC
    LIMIT 1
), '')::text AS external_id,
max(synced_at) AS synced_at
FROM community_posts.boya_courses
WHERE school_id = $1;

-- name: AdjustBoyaCourse :execrows
UPDATE community_posts.boya_courses
SET post_count = post_count + $3,
    material_image_count = material_image_count + $4
WHERE school_id = $1 AND id = $2;

-- name: BoyaCoursesSchoolRevision :one
WITH c AS (
    SELECT count(*)::bigint AS total_courses,
           coalesce(sum(bc.revision), 0)::bigint AS revision_sum,
           coalesce(bit_xor(hashtextextended(bc.id || ':' || bc.revision::text || ':' || bc.state || ':' || bc.post_count::text || ':' || bc.material_image_count::text, 0)), 0)::bigint AS digest
    FROM community_posts.boya_courses AS bc
    WHERE bc.school_id = $1 AND bc.state = 'published'
), m AS (
    SELECT count(*)::bigint AS total_materials,
           coalesce(sum(bm.revision), 0)::bigint AS materials_revision_sum,
           coalesce(bit_xor(hashtextextended(bm.id || ':' || bm.revision::text || ':' || bm.state, 0)), 0)::bigint AS materials_digest
    FROM community_posts.boya_materials AS bm
    WHERE bm.school_id = $1 AND bm.state = 'published'
)
SELECT c.total_courses, c.revision_sum, c.digest,
       m.total_materials, m.materials_revision_sum, m.materials_digest
FROM c, m;

-- name: GetPublishedBoyaCourseRevision :one
SELECT bc.revision,
       bc.post_count,
       bc.material_image_count,
       coalesce(m.total_materials, 0)::bigint AS total_materials,
       coalesce(m.materials_revision_sum, 0)::bigint AS materials_revision_sum,
       coalesce(m.materials_digest, 0)::bigint AS materials_digest
FROM community_posts.boya_courses AS bc
LEFT JOIN LATERAL (
    SELECT count(*)::bigint AS total_materials,
           coalesce(sum(bm.revision), 0)::bigint AS materials_revision_sum,
           coalesce(bit_xor(hashtextextended(bm.id || ':' || bm.revision::text || ':' || bm.state, 0)), 0)::bigint AS materials_digest
    FROM community_posts.boya_materials AS bm
    WHERE bm.school_id = bc.school_id AND bm.boya_course_id = bc.id AND bm.state = 'published'
) AS m ON true
WHERE bc.school_id = $1 AND bc.id = $2 AND bc.state = 'published';

-- name: CountActiveBoyaMaterialsByOwner :one
SELECT count(*)::bigint
FROM community_posts.boya_materials
WHERE school_id = $1 AND boya_course_id = $2 AND author_issuer = $3 AND author_subject = $4
  AND state IN ('published', 'pending_review');

-- name: ListPublishedAttendanceReportsByCourseIDs :many
SELECT boya_course_id,
       coalesce(jsonb_agg(attendance_tags ORDER BY created_at ASC, id ASC), '[]'::jsonb)::jsonb AS attendance_reports
FROM community_posts.boya_materials
WHERE school_id = $1 AND boya_course_id = ANY($2::text[]) AND state = 'published'
GROUP BY boya_course_id;
