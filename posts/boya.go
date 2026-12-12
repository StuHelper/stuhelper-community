package posts

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

func publishedCourse(tx Tx, school, id string) (sdk.BoyaCourse, error) {
	course, err := tx.Course(school, id, false)
	if err == nil && course.State != sdk.BoyaCourseStatePublished {
		err = community.ErrNotFound
	}
	return course.BoyaCourse, err
}

func (s *Service) DecodeBoyaQRCode(ctx context.Context, actor community.Principal, schoolID string, image []byte, _ string) (sdk.BoyaQrDecodeResult, error) {
	var out sdk.BoyaQrDecodeResult
	if err := s.authorize(ctx, actor, schoolID, community.Write); err != nil {
		return out, err
	}
	lim, err := s.limits(ctx, schoolID)
	if err != nil {
		return out, err
	}
	if len(image) == 0 || len(image) > lim.MaxBoyaQRImageBytes {
		return out, community.ErrInput
	}
	detectedType := http.DetectContentType(image)
	switch detectedType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	default:
		return out, community.ErrInput
	}
	if s.host.QrDecoder == nil {
		return out, community.ErrUnavailable
	}
	payload, matched, err := s.host.QrDecoder.DecodeQRCode(ctx, image, detectedType)
	if err != nil || !matched {
		return out, err
	}
	clean, err := sanitizeBoyaQrPayload(payload)
	if err != nil || strings.ContainsFunc(payload, unicode.IsControl) {
		return out, nil
	}
	return sdk.BoyaQrDecodeResult{Matched: true, QrPayload: &clean}, nil
}

func (s *Service) GetBoyaCourse(ctx context.Context, actor community.Principal, school, id string) (sdk.BoyaCourse, error) {
	var out sdk.BoyaCourse
	if err := s.authorize(ctx, actor, school, community.Read); err != nil {
		return out, err
	}
	if !validID(id) {
		return out, community.ErrInput
	}
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		course, err := tx.PublicCourse(school, id)
		if err != nil {
			return err
		}
		out = courseView(course)
		return nil
	})
	return out, err
}

func (s *Service) ListBoyaCourses(ctx context.Context, actor community.Principal, p sdk.ListBoyaCoursesParams) (sdk.BoyaCoursePage, error) {
	load, _, err := s.prepareBoyaCourses(ctx, actor, p)
	if err != nil {
		return sdk.BoyaCoursePage{}, err
	}
	return load()
}

// ConditionalBoyaCourses validates the complete query before checking an ETag.
// A changed school policy may change the effective page size at the same URL.
func (s *Service) ConditionalBoyaCourses(ctx context.Context, actor community.Principal, p sdk.ListBoyaCoursesParams) (string, func() (any, error), error) {
	load, size, err := s.prepareBoyaCourses(ctx, actor, p)
	if err != nil {
		return "", nil, err
	}
	rev, err := s.repo.BoyaCoursesRevision(ctx, p.SchoolId)
	if err != nil {
		return "", nil, err
	}
	return rev + ":" + strconv.Itoa(size), func() (any, error) { return load() }, nil
}

func (s *Service) prepareBoyaCourses(ctx context.Context, actor community.Principal, p sdk.ListBoyaCoursesParams) (func() (sdk.BoyaCoursePage, error), int, error) {
	if err := s.authorize(ctx, actor, p.SchoolId, community.Read); err != nil {
		return nil, 0, err
	}
	lim, err := s.limits(ctx, p.SchoolId)
	if err != nil {
		return nil, 0, err
	}
	if (p.Q != nil && !validText(*p.Q, 1, 120)) ||
		(p.StartsFrom != nil && p.StartsBefore != nil && !p.StartsFrom.Before(*p.StartsBefore)) {
		return nil, 0, community.ErrInput
	}
	for _, filter := range []*string{p.Category, p.Campus, p.College, p.Semester} {
		if filter != nil && !validText(*filter, 1, 255) {
			return nil, 0, community.ErrInput
		}
	}
	f := CourseFilter{School: p.SchoolId, Q: value(p.Q), Category: value(p.Category), Campus: value(p.Campus), College: value(p.College), Semester: value(p.Semester), StartsFrom: p.StartsFrom, StartsBefore: p.StartsBefore}
	cursor, err := parseCursor(value(p.Cursor), f)
	if err != nil {
		return nil, 0, err
	}
	size, err := pageLimit(p.Limit, lim)
	if err != nil {
		return nil, 0, err
	}
	f.BeforeStart, f.BeforeID, f.Limit = cursor.At, cursor.ID, size+1
	return func() (sdk.BoyaCoursePage, error) {
		out := sdk.BoyaCoursePage{Items: []sdk.BoyaCourse{}}
		err := s.repo.Transaction(ctx, func(tx Tx) error {
			rows, err := tx.ListCourses(f)
			if err != nil {
				return err
			}
			if len(rows) > size {
				rows = rows[:size]
				last := rows[size-1]
				out.NextCursor = cursor.next(last.StartAt, last.Id)
			}
			for _, c := range rows {
				out.Items = append(out.Items, courseView(c))
			}
			return nil
		})
		return out, err
	}, size, nil
}

func (s *Service) CreateBoyaMaterial(ctx context.Context, actor community.Principal, school, id, key string, in sdk.CreateBoyaMaterial) (sdk.ContentReceipt, error) {
	var out sdk.ContentReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	lim, err := s.limits(ctx, school)
	if err != nil {
		return out, err
	}
	if !validID(id) || !validText(value(in.Title), 0, lim.MaxPostTitleRunes) || !validText(value(in.Description), 0, lim.MaxBoyaMaterialBody) ||
		!validList(value(in.Tags), lim.MaxBoyaMaterialTags, validTag) {
		return out, community.ErrInput
	}
	attendance, err := normalizeBoyaAttendanceTags(in.AttendanceTags)
	if err != nil {
		return out, err
	}
	var qrStages []sdk.BoyaAttendanceStage
	if index := slices.IndexFunc(attendance, func(tag sdk.BoyaAttendanceTag) bool { return tag.Method == sdk.Qr }); index >= 0 {
		qrStages = attendance[index].Stages
	}
	checkIn, err := parseBoyaAttachment(in.CheckInAttachment, slices.Contains(qrStages, sdk.CheckIn))
	if err != nil {
		return out, err
	}
	checkOut, err := parseBoyaAttachment(in.CheckOutAttachment, slices.Contains(qrStages, sdk.CheckOut))
	if err != nil {
		return out, err
	}
	if checkIn.Image != "" && checkIn.Image == checkOut.Image {
		return out, community.ErrInput
	}
	e := entryFor(actor, school, community.BoyaMaterial, "m")
	e.ParentID, e.Title, e.Body = id, value(in.Title), value(in.Description)
	e.Tags, e.Anonymous = listOrEmpty(value(in.Tags)), value(in.Anonymous)
	e.AttendanceTags = attendance
	e.CheckInAttachment, e.CheckOutAttachment = checkIn, checkOut
	e.Images = make([]string, 0, 2)
	for _, image := range []string{checkIn.Image, checkOut.Image} {
		if image != "" {
			e.Images = append(e.Images, image)
		}
	}
	return mutate(ctx, s, writeKey(actor, school, key), "boya.material.create", id, in, func(tx Tx) (sdk.ContentReceipt, error) {
		return s.seedEntry(ctx, tx, e)
	})
}

func normalizeBoyaAttendanceTags(tags []sdk.BoyaAttendanceTag) ([]sdk.BoyaAttendanceTag, error) {
	if len(tags) < 1 || len(tags) > 4 {
		return nil, community.ErrInput
	}
	normalized := make([]sdk.BoyaAttendanceTag, 0, len(tags))
	seen := make(map[sdk.BoyaAttendanceMethod]bool, len(tags))
	for _, tag := range tags {
		if !tag.Method.Valid() || seen[tag.Method] || (tag.HasLocation != nil && tag.Method != sdk.Qr) ||
			len(tag.Stages) < 1 || len(tag.Stages) > 2 || slices.ContainsFunc(tag.Stages, func(stage sdk.BoyaAttendanceStage) bool { return !stage.Valid() }) {
			return nil, community.ErrInput
		}
		seen[tag.Method] = true
		tag.Stages = orderedAttendanceStages(slices.Contains(tag.Stages, sdk.CheckIn), slices.Contains(tag.Stages, sdk.CheckOut))
		if len(tag.Stages) < 1 {
			return nil, community.ErrInput
		}
		normalized = append(normalized, tag)
	}
	return normalized, nil
}

func orderedAttendanceStages(checkIn, checkOut bool) []sdk.BoyaAttendanceStage {
	var stages []sdk.BoyaAttendanceStage
	if checkIn {
		stages = append(stages, sdk.CheckIn)
	}
	if checkOut {
		stages = append(stages, sdk.CheckOut)
	}
	return stages
}

func parseBoyaAttachment(in *sdk.BoyaQrAttachment, allowed bool) (BoyaAttachment, error) {
	if in == nil {
		return BoyaAttachment{}, nil
	}
	if !allowed || (in.QrPayload == nil) == (in.Image == nil) {
		return BoyaAttachment{}, community.ErrInput
	}
	if in.Image != nil {
		if !validID(*in.Image) {
			return BoyaAttachment{}, community.ErrInput
		}
		return BoyaAttachment{Image: *in.Image}, nil
	}
	payload, err := sanitizeBoyaQrPayload(*in.QrPayload)
	return BoyaAttachment{QrPayload: payload}, err
}

func sanitizeBoyaQrPayload(raw string) (string, error) {
	payload := strings.TrimSpace(raw)
	if payload == "" || len(payload) > 2048 || !utf8.ValidString(raw) || utf8.RuneCountInString(raw) > 2048 ||
		strings.ContainsFunc(raw, func(r rune) bool { return r <= 0x1f || r == 0x7f }) {
		return "", community.ErrInput
	}
	if scheme, _, found := strings.Cut(payload, ":"); found {
		switch strings.ToLower(scheme) {
		case "javascript", "data", "vbscript":
			return "", community.ErrInput
		}
	}
	return payload, nil
}

func boyaAttachmentView(e Entry, refs map[community.ImageReference]string, attachment BoyaAttachment) (*sdk.BoyaQrAttachment, error) {
	if attachment.QrPayload != "" {
		return &sdk.BoyaQrAttachment{QrPayload: &attachment.QrPayload}, nil
	}
	if attachment.Image == "" {
		return nil, nil
	}
	id, ok := refs[imageRef(e, attachment.Image)]
	if !ok {
		return nil, nil
	}
	if !validID(id) {
		return nil, community.ErrUnavailable
	}
	return &sdk.BoyaQrAttachment{Image: &id}, nil
}

func (s *Service) ListBoyaMaterials(ctx context.Context, actor community.Principal, id string, p sdk.ListBoyaMaterialsParams) (sdk.BoyaMaterialPage, error) {
	if !validID(id) {
		return sdk.BoyaMaterialPage{}, community.ErrInput
	}
	entries, next, err := s.listEntries(ctx, actor, community.BoyaMaterial, PageFilter{School: p.SchoolId, ParentID: id}, p.Cursor, p.Limit)
	if err != nil {
		return sdk.BoyaMaterialPage{}, err
	}
	refs, err := s.pageImages(ctx, actor, entries)
	if err != nil {
		return sdk.BoyaMaterialPage{}, err
	}
	items := make([]sdk.BoyaMaterial, len(entries))
	for i, e := range entries {
		checkIn, err := boyaAttachmentView(e, refs, e.CheckInAttachment)
		if err != nil {
			return sdk.BoyaMaterialPage{}, err
		}
		checkOut, err := boyaAttachmentView(e, refs, e.CheckOutAttachment)
		if err != nil {
			return sdk.BoyaMaterialPage{}, err
		}
		items[i] = sdk.BoyaMaterial{
			Id: e.ID, SchoolId: e.School, BoyaCourseId: e.ParentID,
			Title: &e.Title, Description: &e.Body, Tags: &e.Tags,
			CheckInAttachment: checkIn, CheckOutAttachment: checkOut,
			Anonymous: &e.Anonymous, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt,
			AttendanceTags: e.AttendanceTags,
		}
	}
	err = s.fillAuthors(ctx, actor, entries, func(i int) *sdk.Author { return &items[i].Author })
	return sdk.BoyaMaterialPage{Items: items, NextCursor: next}, err
}

func courseView(c Course) sdk.BoyaCourse {
	type key struct {
		method             sdk.BoyaAttendanceMethod
		hasLocation, known bool
	}
	type group struct {
		key
		checkIn, checkOut bool
	}
	var groups []group
	index := make(map[key]int)
	for _, report := range c.AttendanceReports {
		for _, tag := range report {
			k := key{method: tag.Method}
			if tag.HasLocation != nil {
				k.known, k.hasLocation = true, *tag.HasLocation
			}
			i, exists := index[k]
			if !exists {
				i = len(groups)
				index[k] = i
				groups = append(groups, group{key: k})
			}
			groups[i].checkIn = groups[i].checkIn || slices.Contains(tag.Stages, sdk.CheckIn)
			groups[i].checkOut = groups[i].checkOut || slices.Contains(tag.Stages, sdk.CheckOut)
		}
	}
	c.AttendanceTags = make([]sdk.BoyaAttendanceTag, 0, len(groups))
	c.ReportCount = len(c.AttendanceReports)
	for _, g := range groups {
		tag := sdk.BoyaAttendanceTag{Method: g.method, Stages: orderedAttendanceStages(g.checkIn, g.checkOut)}
		if g.known {
			tag.HasLocation = new(g.hasLocation)
		}
		c.AttendanceTags = append(c.AttendanceTags, tag)
	}
	return c.BoyaCourse
}

// BoyaSynchronizer ingests public snapshots without loading HTTP host ports.
type BoyaSynchronizer struct {
	repo         Repository
	imageOrigins map[string]string
}

func NewBoyaSynchronizer(repo Repository, imageOrigins map[string]string) (*BoyaSynchronizer, error) {
	if repo == nil {
		return nil, community.ErrInvalidConfig
	}
	origins := make(map[string]string, len(imageOrigins))
	for school, origin := range imageOrigins {
		if _, err := boyaImageHost(origin); err != nil || !validID(school) {
			return nil, community.ErrInvalidConfig
		}
		origins[school] = origin
	}
	return &BoyaSynchronizer{repo: repo, imageOrigins: origins}, nil
}

func (s *BoyaSynchronizer) BoyaWatermark(ctx context.Context, school string) (BoyaWatermark, error) {
	var out BoyaWatermark
	if !validID(school) {
		return out, community.ErrInput
	}
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		out, err = tx.BoyaWatermark(school)
		return err
	})
	return out, err
}

func normalizedDate(in *time.Time) *time.Time {
	if in == nil {
		return nil
	}
	return new(in.UTC().Truncate(time.Microsecond))
}

func validateCourse(in sdk.BoyaCourse) bool {
	minName := 1
	if in.State == sdk.BoyaCourseStateRemoved {
		minName = 0
	}
	if !validID(in.ExternalId) || !validText(in.CourseName, minName, 500) || !validText(in.Description, 0, 16000) ||
		!in.State.Valid() || in.MaxCount < 0 || in.MaxCount > 2147483647 {
		return false
	}
	for _, field := range []string{in.CategoryName, in.CampusName, in.CollegeName, in.TeacherName, in.Location, in.SemesterName,
		value(in.AudienceGroup), value(in.AudienceTerm)} {
		if !validText(field, 0, 255) {
			return false
		}
	}
	return validText(value(in.AudienceCollege), 0, 500) &&
		(in.DefaultSignType == nil || in.DefaultSignType.Valid()) &&
		(in.SelectType == nil || in.SelectType.Valid()) &&
		(in.StartAt == nil || in.EndAt == nil || !in.EndAt.Before(*in.StartAt)) &&
		(in.SelectStartAt == nil || in.SelectEndAt == nil || !in.SelectEndAt.Before(*in.SelectStartAt)) &&
		(in.HomeworkStartAt == nil || in.HomeworkEndAt == nil || !in.HomeworkEndAt.Before(*in.HomeworkStartAt))
}

func normalizeBoyaCourseText(row *sdk.BoyaCourse, origin string) error {
	raw := row.Description
	if body := value(row.DescriptionHtml); strings.TrimSpace(body) != "" {
		raw = body
	}
	description, err := NormalizeBoyaDescription(raw, origin)
	if err != nil {
		return community.ErrInput
	}
	row.Description = description.Text
	row.DescriptionHtml = &description.HTML
	row.DescriptionImages = nil
	if len(description.Images) != 0 {
		row.DescriptionImages = &description.Images
	}
	row.HasHomework = new(value(row.HasHomework))
	if *row.HasHomework {
		homework, err := normalizeBoyaHomework(value(row.HomeworkRequirement))
		if err != nil {
			return community.ErrInput
		}
		row.HomeworkRequirement = &homework
	} else {
		row.HomeworkRequirement = nil
		row.HomeworkStartAt, row.HomeworkEndAt = nil, nil
	}
	for _, optional := range []**string{
		&row.DescriptionHtml, &row.AudienceGroup, &row.AudienceTerm, &row.AudienceCollege, &row.HomeworkRequirement,
	} {
		if value(*optional) == "" {
			*optional = nil
		}
	}
	return nil
}

func normalizeBoyaPublicFields(row *sdk.BoyaCourse) error {
	if row.State != sdk.BoyaCourseStatePublished {
		row.ContactName, row.ContactPhone = nil, nil
	}
	for _, field := range []struct {
		target **string
		limit  int
	}{
		{&row.CategoryFullName, 255},
		{&row.ContactName, 128},
		{&row.ContactPhone, 64},
	} {
		raw := value(*field.target)
		text := strings.TrimSpace(raw)
		if strings.ContainsFunc(raw, unicode.IsControl) || !validText(text, 0, field.limit) {
			return community.ErrInput
		}
		if text == "" {
			*field.target = nil
		} else {
			*field.target = &text
		}
	}
	return nil
}

// UpsertBoyaCourses is a trusted, non-HTTP ingestion port for public snapshots.
// Matching source snapshots return the existing courses. A stale or inconsistent
// snapshot cannot overwrite newer metadata or roll back live contribution counters.
func (s *BoyaSynchronizer) UpsertBoyaCourses(ctx context.Context, school string, snapshotAt time.Time, input []sdk.BoyaCourse) ([]sdk.BoyaCourse, error) {
	if !validID(school) || snapshotAt.IsZero() || len(input) > 500 {
		return nil, community.ErrInput
	}
	snapshotAt = snapshotAt.UTC().Truncate(time.Microsecond)
	rows := make([]sdk.BoyaCourse, len(input))
	copy(rows, input)
	sort.Slice(rows, func(i, j int) bool { return rows[i].ExternalId < rows[j].ExternalId })
	for i := range rows {
		row := &rows[i]
		if err := normalizeBoyaCourseText(row, s.imageOrigins[school]); err != nil {
			return nil, err
		}
		if err := normalizeBoyaPublicFields(row); err != nil {
			return nil, err
		}
		if !validateCourse(*row) || (row.SchoolId != "" && row.SchoolId != school) ||
			(i > 0 && rows[i-1].ExternalId == row.ExternalId) {
			return nil, community.ErrInput
		}
		row.Id, row.SchoolId, row.SyncedAt = token("b"), school, snapshotAt
		row.StartAt, row.EndAt = normalizedDate(row.StartAt), normalizedDate(row.EndAt)
		row.SelectStartAt, row.SelectEndAt = normalizedDate(row.SelectStartAt), normalizedDate(row.SelectEndAt)
		row.CancelEndAt = normalizedDate(row.CancelEndAt)
		row.HomeworkStartAt, row.HomeworkEndAt = normalizedDate(row.HomeworkStartAt), normalizedDate(row.HomeworkEndAt)
		row.MaterialImageCount, row.PostCount, row.ReportCount = 0, 0, 0
		row.AttendanceTags = []sdk.BoyaAttendanceTag{}
	}
	items := make([]sdk.BoyaCourse, 0, len(rows))
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		for _, row := range rows {
			saved, changed, err := tx.UpsertCourse(Course{BoyaCourse: row})
			if err != nil {
				return err
			}
			if !changed {
				row.Id, row.PostCount, row.MaterialImageCount = saved.Id, saved.PostCount, saved.MaterialImageCount
				expected, err := digest(row)
				if err != nil {
					return err
				}
				actual, err := digest(saved.BoyaCourse)
				if err != nil {
					return err
				}
				if expected != actual {
					return community.ErrConflict
				}
			} else {
				e := Entry{Object: community.Object{ID: saved.Id, School: school, Kind: community.BoyaCourse, Revision: saved.Revision}}
				if err := record(tx, community.Principal{Issuer: "community", Subject: "boya-sync"}, e, "boya.course.synced", Entry{}, false); err != nil {
					return err
				}
			}
			items = append(items, saved.BoyaCourse)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
