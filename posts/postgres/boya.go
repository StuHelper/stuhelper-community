package postgres

import (
	"encoding/json"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/posts/postgres/internal/db"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalSignType(s string) *sdk.BoyaDefaultSignType {
	if s == "" {
		return nil
	}
	v := sdk.BoyaDefaultSignType(s)
	return &v
}

func optionalSelectType(s string) *sdk.BoyaSelectType {
	if s == "" {
		return nil
	}
	v := sdk.BoyaSelectType(s)
	return &v
}

func strOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func boolOrFalse(b *bool) bool {
	if b == nil {
		return false
	}
	return *b
}

func signTypeOrEmpty(s *sdk.BoyaDefaultSignType) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

func selectTypeOrEmpty(s *sdk.BoyaSelectType) string {
	if s == nil {
		return ""
	}
	return string(*s)
}

func courseFromFields(
	id, schoolID, externalID, courseName, categoryName, campusName, collegeName, teacherName, location string,
	startAt, endAt, selectStartAt, selectEndAt, cancelEndAt pgtype.Timestamptz,
	maxCount int32,
	description, semesterName, state string,
	materialImageCount, postCount int32,
	syncedAt pgtype.Timestamptz,
	revision int64,
	defaultSignType, selectType, descriptionHTML string,
	descriptionImages []byte,
	audienceGroup, audienceTerm, audienceCollege string,
	hasHomework bool,
	homeworkRequirement string,
	homeworkStartAt, homeworkEndAt pgtype.Timestamptz,
	categoryFullName, contactName, contactPhone string,
	attendanceReports []byte,
	withReports bool,
) (posts.Course, error) {
	c := posts.Course{
		BoyaCourse: sdk.BoyaCourse{
			Id:                  id,
			SchoolId:            schoolID,
			ExternalId:          externalID,
			CourseName:          courseName,
			CategoryName:        categoryName,
			CampusName:          campusName,
			CollegeName:         collegeName,
			TeacherName:         teacherName,
			Location:            location,
			StartAt:             nullableTSTime(startAt),
			EndAt:               nullableTSTime(endAt),
			SelectStartAt:       nullableTSTime(selectStartAt),
			SelectEndAt:         nullableTSTime(selectEndAt),
			CancelEndAt:         nullableTSTime(cancelEndAt),
			MaxCount:            int(maxCount),
			Description:         description,
			SemesterName:        semesterName,
			State:               sdk.BoyaCourseState(state),
			MaterialImageCount:  int(materialImageCount),
			PostCount:           int(postCount),
			SyncedAt:            syncedAt.Time.UTC(),
			DefaultSignType:     optionalSignType(defaultSignType),
			SelectType:          optionalSelectType(selectType),
			DescriptionHtml:     optionalString(descriptionHTML),
			AudienceGroup:       optionalString(audienceGroup),
			AudienceTerm:        optionalString(audienceTerm),
			AudienceCollege:     optionalString(audienceCollege),
			HasHomework:         new(hasHomework),
			HomeworkRequirement: optionalString(homeworkRequirement),
			HomeworkStartAt:     nullableTSTime(homeworkStartAt),
			HomeworkEndAt:       nullableTSTime(homeworkEndAt),
			CategoryFullName:    optionalString(categoryFullName),
			ContactName:         optionalString(contactName),
			ContactPhone:        optionalString(contactPhone),
			AttendanceTags:      []sdk.BoyaAttendanceTag{},
		},
		Revision: revision,
	}
	var urls []string
	if len(descriptionImages) > 0 {
		if err := json.Unmarshal(descriptionImages, &urls); err != nil {
			return c, dbError(err)
		}
		if len(urls) != 0 {
			c.DescriptionImages = &urls
		}
	}
	if withReports && len(attendanceReports) > 0 {
		if err := json.Unmarshal(attendanceReports, &c.AttendanceReports); err != nil {
			return c, dbError(err)
		}
	}
	return c, nil
}

func courseFromModel(r db.CommunityPostsBoyaCourse) (posts.Course, error) {
	return courseFromFields(
		r.ID, r.SchoolID, r.ExternalID, r.CourseName, r.CategoryName, r.CampusName, r.CollegeName, r.TeacherName, r.Location,
		r.StartAt, r.EndAt, r.SelectStartAt, r.SelectEndAt, r.CancelEndAt,
		r.MaxCount, r.Description, r.SemesterName, r.State,
		r.MaterialImageCount, r.PostCount, r.SyncedAt, r.Revision,
		r.DefaultSignType, r.SelectType, r.DescriptionHtml, r.DescriptionImages,
		r.AudienceGroup, r.AudienceTerm, r.AudienceCollege,
		r.HasHomework, r.HomeworkRequirement, r.HomeworkStartAt, r.HomeworkEndAt,
		r.CategoryFullName, r.ContactName, r.ContactPhone,
		nil, false,
	)
}

func (t *transaction) Course(school, id string, lock bool) (posts.Course, error) {
	if lock {
		r, err := t.q.GetBoyaCourseForUpdate(t.ctx, db.GetBoyaCourseForUpdateParams{SchoolID: school, ID: id})
		if err != nil {
			return posts.Course{}, dbError(err)
		}
		return courseFromModel(r)
	}
	r, err := t.q.GetBoyaCourse(t.ctx, db.GetBoyaCourseParams{SchoolID: school, ID: id})
	if err != nil {
		return posts.Course{}, dbError(err)
	}
	return courseFromModel(r)
}

func (t *transaction) PublicCourse(school, id string) (posts.Course, error) {
	r, err := t.q.GetPublicBoyaCourse(t.ctx, db.GetPublicBoyaCourseParams{SchoolID: school, ID: id})
	if err != nil {
		return posts.Course{}, dbError(err)
	}
	return courseFromFields(
		r.ID, r.SchoolID, r.ExternalID, r.CourseName, r.CategoryName, r.CampusName, r.CollegeName, r.TeacherName, r.Location,
		r.StartAt, r.EndAt, r.SelectStartAt, r.SelectEndAt, r.CancelEndAt,
		r.MaxCount, r.Description, r.SemesterName, r.State,
		r.MaterialImageCount, r.PostCount, r.SyncedAt, r.Revision,
		r.DefaultSignType, r.SelectType, r.DescriptionHtml, r.DescriptionImages,
		r.AudienceGroup, r.AudienceTerm, r.AudienceCollege,
		r.HasHomework, r.HomeworkRequirement, r.HomeworkStartAt, r.HomeworkEndAt,
		r.CategoryFullName, r.ContactName, r.ContactPhone,
		r.AttendanceReports, true,
	)
}

func scanCourseRow(rows pgx.Rows) (posts.Course, error) {
	var (
		id, schoolID, externalID, courseName, categoryName, campusName, collegeName, teacherName, location string
		startAt, endAt, selectStartAt, selectEndAt, cancelEndAt                                            pgtype.Timestamptz
		maxCount                                                                                           int32
		description, semesterName, state                                                                   string
		materialImageCount, postCount                                                                      int32
		syncedAt                                                                                           pgtype.Timestamptz
		revision                                                                                           int64
		defaultSignType, selectType, descriptionHTML                                                       string
		descriptionImages                                                                                  []byte
		audienceGroup, audienceTerm, audienceCollege                                                       string
		hasHomework                                                                                        bool
		homeworkRequirement                                                                                string
		homeworkStartAt, homeworkEndAt                                                                     pgtype.Timestamptz
		categoryFullName, contactName, contactPhone                                                        string
	)
	if err := rows.Scan(
		&id, &schoolID, &externalID, &courseName, &categoryName, &campusName, &collegeName, &teacherName, &location,
		&startAt, &endAt, &selectStartAt, &selectEndAt, &cancelEndAt,
		&maxCount, &description, &semesterName, &state,
		&materialImageCount, &postCount, &syncedAt, &revision,
		&defaultSignType, &selectType, &descriptionHTML, &descriptionImages,
		&audienceGroup, &audienceTerm, &audienceCollege,
		&hasHomework, &homeworkRequirement, &homeworkStartAt, &homeworkEndAt,
		&categoryFullName, &contactName, &contactPhone,
	); err != nil {
		return posts.Course{}, dbError(err)
	}
	return courseFromFields(
		id, schoolID, externalID, courseName, categoryName, campusName, collegeName, teacherName, location,
		startAt, endAt, selectStartAt, selectEndAt, cancelEndAt,
		maxCount, description, semesterName, state,
		materialImageCount, postCount, syncedAt, revision,
		defaultSignType, selectType, descriptionHTML, descriptionImages,
		audienceGroup, audienceTerm, audienceCollege,
		hasHomework, homeworkRequirement, homeworkStartAt, homeworkEndAt,
		categoryFullName, contactName, contactPhone,
		nil, false,
	)
}

func (t *transaction) ListCourses(f posts.CourseFilter) ([]posts.Course, error) {
	builder := psql.Select(
		"course.id", "course.school_id", "course.external_id", "course.course_name", "course.category_name",
		"course.campus_name", "course.college_name", "course.teacher_name", "course.location",
		"course.start_at", "course.end_at", "course.select_start_at", "course.select_end_at", "course.cancel_end_at",
		"course.max_count", "course.description", "course.semester_name", "course.state",
		"course.material_image_count", "course.post_count", "course.synced_at", "course.revision",
		"course.default_sign_type", "course.select_type", "course.description_html", "course.description_images",
		"course.audience_group", "course.audience_term", "course.audience_college", "course.has_homework",
		"course.homework_requirement", "course.homework_start_at", "course.homework_end_at",
		"course.category_full_name", "course.contact_name", "course.contact_phone",
	).From("community_posts.boya_courses AS course").
		Where(sq.Eq{"course.school_id": f.School, "course.state": "published"})

	for _, item := range []struct{ column, value string }{
		{"course.category_name", f.Category},
		{"course.campus_name", f.Campus},
		{"course.college_name", f.College},
		{"course.semester_name", f.Semester},
	} {
		if item.value != "" {
			builder = builder.Where(sq.Eq{item.column: item.value})
		}
	}
	if f.Q != "" {
		builder = builder.Where(sq.Or{
			sq.Expr("strpos(lower(course.course_name), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.teacher_name), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.location), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.college_name), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.category_name), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.semester_name), lower(?)) > 0", f.Q),
			sq.Expr("strpos(lower(course.description), lower(?)) > 0", f.Q),
		})
	}
	if f.StartsFrom != nil {
		builder = builder.Where(sq.GtOrEq{"course.start_at": f.StartsFrom.UTC()})
	}
	if f.StartsBefore != nil {
		builder = builder.Where(sq.Lt{"course.start_at": f.StartsBefore.UTC()})
	}
	if f.BeforeID != "" {
		if f.BeforeStart == nil {
			builder = builder.Where(sq.Expr("course.start_at IS NULL AND course.id < ?", f.BeforeID))
		} else {
			builder = builder.Where(sq.Expr("((course.start_at, course.id) < (?, ?) OR course.start_at IS NULL)", f.BeforeStart.UTC(), f.BeforeID))
		}
	}
	builder = builder.OrderBy("course.start_at DESC NULLS LAST, course.id DESC").Limit(uint64(f.Limit))

	query, args, err := builder.ToSql()
	if err != nil {
		return nil, dbError(err)
	}
	rows, err := t.tx.Query(t.ctx, query, args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()

	items := []posts.Course{}
	ids := make([]string, 0, f.Limit)
	for rows.Next() {
		item, err := scanCourseRow(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
		ids = append(ids, item.Id)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError(err)
	}
	rows.Close()
	if len(ids) == 0 {
		return items, nil
	}
	reportRows, err := t.q.ListPublishedAttendanceReportsByCourseIDs(t.ctx, db.ListPublishedAttendanceReportsByCourseIDsParams{
		SchoolID: f.School,
		Column2:  ids,
	})
	if err != nil {
		return nil, dbError(err)
	}
	byCourse := make(map[string][][]sdk.BoyaAttendanceTag, len(reportRows))
	for _, rr := range reportRows {
		var reports [][]sdk.BoyaAttendanceTag
		if err := json.Unmarshal(rr.AttendanceReports, &reports); err != nil {
			return nil, dbError(err)
		}
		byCourse[rr.BoyaCourseID] = reports
	}
	for i := range items {
		if reports, ok := byCourse[items[i].Id]; ok {
			items[i].AttendanceReports = reports
		}
	}
	return items, nil
}

func encodeBoyaImages(images []string) ([]byte, error) {
	if images == nil {
		images = []string{}
	}
	return json.Marshal(images)
}

func (t *transaction) UpsertCourse(c posts.Course) (posts.Course, bool, error) {
	var urls []string
	if c.DescriptionImages != nil {
		urls = *c.DescriptionImages
	}
	images, err := encodeBoyaImages(urls)
	if err != nil {
		return posts.Course{}, false, dbError(err)
	}
	row, err := t.q.UpsertBoyaCourse(t.ctx, db.UpsertBoyaCourseParams{
		ID:                  c.Id,
		SchoolID:            c.SchoolId,
		ExternalID:          c.ExternalId,
		CourseName:          c.CourseName,
		CategoryName:        c.CategoryName,
		CampusName:          c.CampusName,
		CollegeName:         c.CollegeName,
		TeacherName:         c.TeacherName,
		Location:            c.Location,
		StartAt:             nullableTSParam(c.StartAt),
		EndAt:               nullableTSParam(c.EndAt),
		SelectStartAt:       nullableTSParam(c.SelectStartAt),
		SelectEndAt:         nullableTSParam(c.SelectEndAt),
		CancelEndAt:         nullableTSParam(c.CancelEndAt),
		MaxCount:            int32(c.MaxCount),
		Description:         c.Description,
		SemesterName:        c.SemesterName,
		State:               string(c.State),
		SyncedAt:            tsParam(c.SyncedAt),
		DefaultSignType:     signTypeOrEmpty(c.DefaultSignType),
		SelectType:          selectTypeOrEmpty(c.SelectType),
		DescriptionHtml:     strOrEmpty(c.DescriptionHtml),
		DescriptionImages:   images,
		AudienceGroup:       strOrEmpty(c.AudienceGroup),
		AudienceTerm:        strOrEmpty(c.AudienceTerm),
		AudienceCollege:     strOrEmpty(c.AudienceCollege),
		HasHomework:         boolOrFalse(c.HasHomework),
		HomeworkRequirement: strOrEmpty(c.HomeworkRequirement),
		HomeworkStartAt:     nullableTSParam(c.HomeworkStartAt),
		HomeworkEndAt:       nullableTSParam(c.HomeworkEndAt),
		CategoryFullName:    strOrEmpty(c.CategoryFullName),
		ContactName:         strOrEmpty(c.ContactName),
		ContactPhone:        strOrEmpty(c.ContactPhone),
	})
	if err != nil {
		if dbErr := dbError(err); dbErr == community.ErrNotFound {
			existing, getErr := t.q.GetBoyaCourseByExternalID(t.ctx, db.GetBoyaCourseByExternalIDParams{
				SchoolID:   c.SchoolId,
				ExternalID: c.ExternalId,
			})
			if getErr != nil {
				return posts.Course{}, false, dbError(getErr)
			}
			saved, convErr := courseFromModel(existing)
			return saved, false, convErr
		}
		return posts.Course{}, false, dbError(err)
	}
	t.markMutated(c.SchoolId)
	saved, err := courseFromModel(row)
	return saved, err == nil, err
}

func (t *transaction) BoyaWatermark(school string) (posts.BoyaWatermark, error) {
	row, err := t.q.GetBoyaWatermark(t.ctx, school)
	if err != nil {
		return posts.BoyaWatermark{}, dbError(err)
	}
	out := posts.BoyaWatermark{ExternalID: row.ExternalID}
	switch v := row.SyncedAt.(type) {
	case time.Time:
		out.SyncedAt = v.UTC()
	case *time.Time:
		if v != nil {
			out.SyncedAt = v.UTC()
		}
	case pgtype.Timestamptz:
		if v.Valid {
			out.SyncedAt = v.Time.UTC()
		}
	}
	return out, nil
}

func (t *transaction) AdjustCourse(school, id string, postDelta, imageDelta int) error {
	n, err := t.q.AdjustBoyaCourse(t.ctx, db.AdjustBoyaCourseParams{
		SchoolID:           school,
		ID:                 id,
		PostCount:          int32(postDelta),
		MaterialImageCount: int32(imageDelta),
	})
	if err := requireOne(n, err); err != nil {
		return err
	}
	t.markMutated(school)
	return nil
}
