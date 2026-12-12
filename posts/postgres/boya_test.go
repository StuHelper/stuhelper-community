package postgres_test

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestBoyaAttendanceAggregationAndIncrementalRefresh(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	watermark, err := s.BoyaWatermark(ctx, school)
	if err != nil || watermark.ExternalID != "" || !watermark.SyncedAt.IsZero() {
		t.Fatalf("empty watermark = %+v, %v", watermark, err)
	}
	input := sdk.BoyaCourse{ExternalId: "10", CourseName: "合成博雅课", State: sdk.BoyaCourseStatePublished}
	seed := func(input sdk.BoyaCourse, at time.Time) sdk.BoyaCourse {
		t.Helper()
		courses, err := s.UpsertBoyaCourses(ctx, school, at, []sdk.BoyaCourse{input})
		if err != nil || len(courses) != 1 {
			t.Fatalf("upsert = %+v, %v", courses, err)
		}
		return courses[0]
	}
	course := seed(input, at)
	createPost(t, s, sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCourse, Title: "关联博雅", Body: "合成正文",
		LinkedTarget: &sdk.LinkedTarget{Id: course.Id, Kind: sdk.LinkedTargetKindBoyaCourse}})
	post := func(key string, in sdk.CreateBoyaMaterial) sdk.ContentReceipt {
		t.Helper()
		out, err := s.CreateBoyaMaterial(ctx, author, school, course.Id, key, in)
		if err != nil || out.State != sdk.StatePublished {
			t.Fatalf("publish = %+v, %v", out, err)
		}
		return out
	}
	self := sdk.BoyaAttendanceTag{Method: sdk.Self, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn, sdk.CheckOut}}
	post("self", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{self}})
	if host.validatedBoya != 0 {
		t.Fatal("an attendance-only report contacted media validation")
	}
	qr := sdk.BoyaAttendanceTag{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn, sdk.CheckOut}, HasLocation: new(true)}
	rollCall := sdk.BoyaAttendanceTag{Method: sdk.RollCall, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}
	withImage := post("qr-with-image", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{
		{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckOut, sdk.CheckIn}, HasLocation: qr.HasLocation},
		{Method: sdk.RollCall, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn, sdk.CheckIn}},
	},
		CheckOutAttachment: &sdk.BoyaQrAttachment{Image: new("fixture-image")}})
	if host.validatedBoya != 1 {
		t.Fatalf("validated images %d times", host.validatedBoya)
	}
	check := func(want []sdk.BoyaAttendanceTag, reports, images int) {
		t.Helper()
		detail, err := s.GetBoyaCourse(ctx, peer, school, course.Id)
		if err != nil || !reflect.DeepEqual(detail.AttendanceTags, want) || detail.ReportCount != reports ||
			detail.MaterialImageCount != images || detail.PostCount != 1 {
			t.Fatalf("course projection = %+v, %v, want %+v and counts %d/%d", detail, err, want, reports, images)
		}
		page, err := s.ListBoyaCourses(ctx, peer, sdk.ListBoyaCoursesParams{SchoolId: school, Q: new(input.CourseName)})
		if err != nil || len(page.Items) != 1 || !reflect.DeepEqual(page.Items[0], detail) {
			t.Fatalf("list/detail mismatch = %+v, %v", page, err)
		}
	}
	check([]sdk.BoyaAttendanceTag{self, qr, rollCall}, 2, 1)
	page, err := s.ListBoyaMaterials(ctx, peer, course.Id, sdk.ListBoyaMaterialsParams{SchoolId: school})
	if err != nil || len(page.Items) != 2 || page.Items[0].Id != withImage.Id ||
		!reflect.DeepEqual(page.Items[0].AttendanceTags, []sdk.BoyaAttendanceTag{qr, rollCall}) {
		t.Fatalf("mixed material tags = %+v, %v", page, err)
	}

	input.CourseName = "更新合成博雅课"
	input.PostCount, input.MaterialImageCount, input.ReportCount = 91, 92, 93
	refresh := seed(input, at.Add(time.Minute))
	if refresh.Id != course.Id || refresh.PostCount != 1 || refresh.MaterialImageCount != 1 {
		t.Fatalf("refresh changed internal ID or counters: %+v", refresh)
	}
	check([]sdk.BoyaAttendanceTag{self, qr, rollCall}, 2, 1)
	input.State = sdk.BoyaCourseStateRemoved
	if removed := seed(input, at.Add(2*time.Minute)); removed.State != sdk.BoyaCourseStateRemoved || removed.Id != course.Id {
		t.Fatalf("source tombstone = %+v", removed)
	}
	if _, err := s.GetBoyaCourse(ctx, peer, school, course.Id); !errors.Is(err, community.ErrNotFound) {
		t.Fatalf("removed course still visible: %v", err)
	}
	feed, err := s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(feed.Items) != 1 || feed.Items[0].UnavailableReason == nil || feed.Items[0].Body != nil {
		t.Fatalf("post linked to removed course = %+v, %v", feed, err)
	}
	input.State = sdk.BoyaCourseStatePublished
	seed(input, at.Add(3*time.Minute))
	feed, err = s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(feed.Items) != 1 || feed.Items[0].UnavailableReason != nil || feed.Items[0].Body == nil {
		t.Fatalf("post linked to restored course = %+v, %v", feed, err)
	}
	check([]sdk.BoyaAttendanceTag{self, qr, rollCall}, 2, 1)

	if err := s.DeleteBoyaMaterial(ctx, author, school, withImage.Id, "delete-scan", withImage.Revision); err != nil {
		t.Fatal(err)
	}
	check([]sdk.BoyaAttendanceTag{self}, 1, 0)

	unspecified := sdk.BoyaAttendanceTag{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn, sdk.CheckOut}}
	withoutLocation := sdk.BoyaAttendanceTag{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}, HasLocation: new(false)}
	post("qr-unknown-out", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckOut}}}})
	post("qr-no-location", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{withoutLocation}})
	post("qr-unknown-in", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}}})
	check([]sdk.BoyaAttendanceTag{self, unspecified, withoutLocation}, 4, 0)

	latest := at.Add(4 * time.Minute)
	seed(sdk.BoyaCourse{ExternalId: "9", CourseName: "合成较小编号", State: sdk.BoyaCourseStatePublished}, latest)
	watermark, err = s.BoyaWatermark(ctx, school)
	if err != nil || watermark.ExternalID != "10" || !watermark.SyncedAt.Equal(latest) {
		t.Fatalf("watermark = %+v, %v", watermark, err)
	}
}

func TestBoyaCourseSearchAndStartDateKeyset(t *testing.T) {
	s, _, _ := fixture(t)
	ctx := t.Context()
	recent := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	early := recent.Add(-time.Hour)
	rows := []sdk.BoyaCourse{
		{ExternalId: "1", CourseName: "SearchTest", StartAt: &recent},
		{ExternalId: "2", CourseName: "合成教师课程", TeacherName: "SearchTest", StartAt: &recent},
		{ExternalId: "3", CourseName: "合成地点课程", Location: "SearchTest", StartAt: &early},
		{ExternalId: "4", CourseName: "合成学院课程", CollegeName: "SearchTest"},
		{ExternalId: "5", CourseName: "合成类别课程", CategoryName: "SearchTest"},
		{ExternalId: "6", CourseName: "合成学期课程", SemesterName: "SearchTest"},
		{ExternalId: "7", CourseName: "未匹配"},
	}
	for i := range rows {
		rows[i].State = sdk.BoyaCourseStatePublished
	}
	courses, err := s.UpsertBoyaCourses(ctx, school, recent, rows)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]sdk.BoyaCourse(nil), courses[:6]...)
	sort.Slice(want, func(i, j int) bool {
		a, b := want[i], want[j]
		if a.StartAt == nil || b.StartAt == nil {
			if a.StartAt == nil && b.StartAt == nil {
				return a.Id > b.Id
			}
			return a.StartAt != nil
		}
		if a.StartAt.Equal(*b.StartAt) {
			return a.Id > b.Id
		}
		return a.StartAt.After(*b.StartAt)
	})
	var found []string
	query := sdk.ListBoyaCoursesParams{SchoolId: school, Q: new("searchtest"), Limit: new(1)}
	for range len(rows) {
		page, err := s.ListBoyaCourses(ctx, peer, query)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("keyset page = %+v, %v", page, err)
		}
		found = append(found, page.Items[0].Id)
		query.Cursor = page.NextCursor
		if query.Cursor == nil {
			break
		}
	}
	var expected []string
	for _, row := range want {
		expected = append(expected, row.Id)
	}
	if query.Cursor != nil || !reflect.DeepEqual(found, expected) {
		t.Fatalf("keyset ordering = %v, want %v", found, expected)
	}
}

func TestBoyaCourseRichMetadataRoundTripAndPlainSearch(t *testing.T) {
	s, _, _ := fixture(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	image := "https://boya.invalid/fileupload/img/fixture.png"
	input := sdk.BoyaCourse{
		ExternalId: "220", CourseName: "合成工作坊", State: sdk.BoyaCourseStatePublished,
		DefaultSignType: new(sdk.BoyaDefaultSignTypeRegular), SelectType: new(sdk.BoyaSelectTypeLottery),
		Description:       "<p>备用输入</p>",
		DescriptionHtml:   new(`<p style="background:white">合成摘要 Keyword</p><img src="/fileupload/img/fixture.png"><script>HiddenMarker</script>`),
		DescriptionImages: new([]string{"https://fixture.invalid/extra"}),
		AudienceGroup:     new("本科生、硕士生"), AudienceTerm: new("全年级"), AudienceCollege: new("全院系"),
		HasHomework: new(true), HomeworkRequirement: new("<p><b>交报告</b></p><p>" + strings.Repeat("作", 4000) + "</p>"),
		HomeworkStartAt: &at, HomeworkEndAt: new(at.Add(time.Hour)),
	}
	saved, err := s.UpsertBoyaCourses(ctx, school, at, []sdk.BoyaCourse{input})
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved courses = %v, %v", len(saved), err)
	}
	course, err := s.GetBoyaCourse(ctx, author, school, saved[0].Id)
	if err != nil || !reflect.DeepEqual(course, saved[0]) {
		t.Fatalf("saved / detail mismatch: %+v, %v", course, err)
	}
	if course.Description != "合成摘要 Keyword" ||
		!reflect.DeepEqual(course.DescriptionHtml, new(`<p>合成摘要 Keyword</p><img src="`+image+`">`)) ||
		!reflect.DeepEqual(course.DescriptionImages, new([]string{image})) ||
		!reflect.DeepEqual(course.DefaultSignType, input.DefaultSignType) || !reflect.DeepEqual(course.SelectType, input.SelectType) ||
		!reflect.DeepEqual(course.AudienceGroup, input.AudienceGroup) || !reflect.DeepEqual(course.AudienceTerm, input.AudienceTerm) ||
		!reflect.DeepEqual(course.AudienceCollege, input.AudienceCollege) || !reflect.DeepEqual(course.HasHomework, input.HasHomework) ||
		!reflect.DeepEqual(course.HomeworkStartAt, input.HomeworkStartAt) || !reflect.DeepEqual(course.HomeworkEndAt, input.HomeworkEndAt) ||
		course.HomeworkRequirement == nil || *course.HomeworkRequirement != "交报告\n"+strings.Repeat("作", 3996) {
		t.Fatalf("public metadata = %+v", course)
	}
	list, err := s.ListBoyaCourses(ctx, author, sdk.ListBoyaCoursesParams{SchoolId: school, Q: new("keyword")})
	if err != nil || len(list.Items) != 1 || list.Items[0].Id != course.Id || !reflect.DeepEqual(list.Items[0], course) {
		t.Fatalf("plain summary search = %+v, %v", list, err)
	}
	list, err = s.ListBoyaCourses(ctx, author, sdk.ListBoyaCoursesParams{SchoolId: school, Q: new("HiddenMarker")})
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("discarded markup was searchable: %+v, %v", list, err)
	}
	if replay, err := s.UpsertBoyaCourses(ctx, school, at, []sdk.BoyaCourse{input}); err != nil || !reflect.DeepEqual(replay, saved) {
		t.Fatalf("same snapshot did not replay cleanly: %+v, %v", replay, err)
	}
	input.Description, input.DescriptionHtml = "仅纯文本", nil
	input.DefaultSignType, input.HasHomework, input.HomeworkRequirement = new(sdk.BoyaDefaultSignTypeSelf), nil, nil
	refreshed, err := s.UpsertBoyaCourses(ctx, school, at.Add(time.Minute), []sdk.BoyaCourse{input})
	if err != nil || len(refreshed) != 1 || refreshed[0].Id != course.Id || refreshed[0].Description != "仅纯文本" ||
		refreshed[0].DescriptionHtml != nil || refreshed[0].DescriptionImages != nil || refreshed[0].HomeworkRequirement != nil ||
		!reflect.DeepEqual(refreshed[0].DefaultSignType, input.DefaultSignType) || !reflect.DeepEqual(refreshed[0].HasHomework, new(false)) {
		t.Fatalf("new snapshot left stale rich text or source fields: %+v, %v", refreshed, err)
	}
}

func TestBoyaCourseContactAndFullCategoryFollowPublishedScope(t *testing.T) {
	s, _, _ := fixture(t)
	ctx := t.Context()
	at := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	input := sdk.BoyaCourse{
		ExternalId: "211", CourseName: "合成公开课程", State: sdk.BoyaCourseStatePublished,
		CategoryName: "安全健康", CategoryFullName: new(" 博雅课程-安全健康 "),
		ContactName: new(" 合成负责人 "), ContactPhone: new(" +1 202-555-0147 "),
		HasHomework: new(false), HomeworkRequirement: new("失效的作业要求"),
		HomeworkStartAt: new(at.Add(time.Hour)), HomeworkEndAt: &at,
	}
	saved, err := s.UpsertBoyaCourses(ctx, school, at, []sdk.BoyaCourse{input})
	if err != nil || len(saved) != 1 {
		t.Fatalf("seed = %+v, %v", saved, err)
	}
	id := saved[0].Id
	detail, err := s.GetBoyaCourse(ctx, peer, school, id)
	assert := func(course sdk.BoyaCourse) {
		t.Helper()
		if course.Id != id || course.CategoryName != "安全健康" ||
			!reflect.DeepEqual(course.CategoryFullName, new("博雅课程-安全健康")) ||
			!reflect.DeepEqual(course.ContactName, new("合成负责人")) ||
			!reflect.DeepEqual(course.ContactPhone, new("+1 202-555-0147")) ||
			course.HomeworkRequirement != nil || course.HomeworkStartAt != nil || course.HomeworkEndAt != nil {
			t.Fatalf("course metadata = %+v", course)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	assert(detail)
	list, err := s.ListBoyaCourses(ctx, peer, sdk.ListBoyaCoursesParams{SchoolId: school})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("public list = %+v, %v", list, err)
	}
	assert(list.Items[0])

	if out, err := s.GetBoyaCourse(ctx, outsider, school, id); !errors.Is(err, community.ErrForbidden) || out.ContactName != nil || out.ContactPhone != nil {
		t.Fatalf("out-of-school detail = %+v, %v", out, err)
	}
	if out, err := s.ListBoyaCourses(ctx, community.Principal{}, sdk.ListBoyaCoursesParams{SchoolId: school}); !errors.Is(err, community.ErrUnauthenticated) || len(out.Items) != 0 {
		t.Fatalf("unauthenticated list = %+v, %v", out, err)
	}
	for _, tc := range []struct {
		name string
		set  func(*sdk.BoyaCourse)
	}{
		{"category over cap", func(c *sdk.BoyaCourse) { c.CategoryFullName = new(strings.Repeat("类", 256)) }},
		{"name over cap", func(c *sdk.BoyaCourse) { c.ContactName = new(strings.Repeat("名", 129)) }},
		{"phone over cap", func(c *sdk.BoyaCourse) { c.ContactPhone = new(strings.Repeat("1", 65)) }},
		{"category contains control", func(c *sdk.BoyaCourse) { c.CategoryFullName = new("分类\n课程") }},
		{"name contains control", func(c *sdk.BoyaCourse) { c.ContactName = new("\t合成负责人") }},
		{"phone contains control", func(c *sdk.BoyaCourse) { c.ContactPhone = new("合成\u007f分机") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := input
			tc.set(&invalid)
			if _, err := s.UpsertBoyaCourses(ctx, school, at.Add(time.Minute), []sdk.BoyaCourse{invalid}); !errors.Is(err, community.ErrInput) {
				t.Fatalf("invalid course metadata returned %v", err)
			}
		})
	}
	input.ContactName, input.ContactPhone = new(strings.Repeat("名", 128)), new(strings.Repeat("1", 64))
	input.CategoryFullName = new(strings.Repeat("类", 255))
	revised, err := s.UpsertBoyaCourses(ctx, school, at.Add(time.Minute), []sdk.BoyaCourse{input})
	if err != nil || len(revised) != 1 || revised[0].Id != id ||
		!reflect.DeepEqual(revised[0].CategoryFullName, input.CategoryFullName) ||
		!reflect.DeepEqual(revised[0].ContactName, input.ContactName) || !reflect.DeepEqual(revised[0].ContactPhone, input.ContactPhone) {
		t.Fatalf("new snapshot at exact field limits = %+v, %v", revised, err)
	}
	input.State = sdk.BoyaCourseStateRemoved
	removed, err := s.UpsertBoyaCourses(ctx, school, at.Add(2*time.Minute), []sdk.BoyaCourse{input})
	if err != nil || len(removed) != 1 || removed[0].ContactName != nil || removed[0].ContactPhone != nil {
		t.Fatalf("removed course metadata = %+v, %v", removed, err)
	}
	if out, err := s.GetBoyaCourse(ctx, peer, school, id); !errors.Is(err, community.ErrNotFound) || out.ContactName != nil || out.ContactPhone != nil {
		t.Fatalf("removed course still appeared in detail: %+v, %v", out, err)
	}
	list, err = s.ListBoyaCourses(ctx, peer, sdk.ListBoyaCoursesParams{SchoolId: school})
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("removed course still appeared in list: %+v, %v", list, err)
	}
}

func TestBoyaQrAttachmentsFollowAttendanceStages(t *testing.T) {
	s, host, repo := fixture(t)
	ctx := t.Context()
	courses, err := s.UpsertBoyaCourses(ctx, school, time.Now(), []sdk.BoyaCourse{
		{ExternalId: "7", CourseName: "合成扫码课程", State: sdk.BoyaCourseStatePublished},
	})
	if err != nil || len(courses) != 1 {
		t.Fatalf("seed = %+v, %v", courses, err)
	}
	courseID := courses[0].Id
	submit := func(key string, in sdk.CreateBoyaMaterial) sdk.ContentReceipt {
		t.Helper()
		out, err := s.CreateBoyaMaterial(ctx, author, school, courseID, key, in)
		if err != nil || out.State != sdk.StatePublished {
			t.Fatalf("submit %s = %+v, %v", key, out, err)
		}
		return out
	}
	checkImages := func(want int) {
		t.Helper()
		course, err := s.GetBoyaCourse(ctx, peer, school, courseID)
		if err != nil || course.MaterialImageCount != want {
			t.Fatalf("material image count = %d, %v, want %d", course.MaterialImageCount, err, want)
		}
	}
	rollCallOut := sdk.BoyaAttendanceTag{Method: sdk.RollCall, Stages: []sdk.BoyaAttendanceStage{sdk.CheckOut}}
	base := sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{
		{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}},
		rollCallOut,
	}}
	submit("no-attachment", base)
	code := base
	code.CheckInAttachment = &sdk.BoyaQrAttachment{QrPayload: new("  fixture-code  ")}
	coded := submit("qr-only", code)
	checkImages(0)
	if host.validatedBoya != 0 {
		t.Fatalf("payload-only contribution invoked media validation %d times", host.validatedBoya)
	}

	one := base
	one.CheckInAttachment = &sdk.BoyaQrAttachment{Image: new("single-version")}
	single := submit("one-image", one)
	checkImages(1)
	both := base
	both.AttendanceTags = []sdk.BoyaAttendanceTag{
		{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn, sdk.CheckOut}, HasLocation: new(true)},
		{Method: sdk.RollCall, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}},
	}
	both.CheckInAttachment = &sdk.BoyaQrAttachment{Image: new("in-version")}
	both.CheckOutAttachment = &sdk.BoyaQrAttachment{Image: new("out-version")}
	pair := submit("two-images", both)
	checkImages(3)

	for _, tc := range []struct {
		name  string
		input sdk.CreateBoyaMaterial
	}{
		{"self-check-in", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Self, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}}, CheckInAttachment: code.CheckInAttachment}},
		{"self-check-out", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{rollCallOut}, CheckOutAttachment: both.CheckOutAttachment}},
		{"qr-check-in-and-roll-call-check-out", sdk.CreateBoyaMaterial{AttendanceTags: base.AttendanceTags, CheckOutAttachment: both.CheckOutAttachment}},
		{"same-image", sdk.CreateBoyaMaterial{AttendanceTags: both.AttendanceTags, CheckInAttachment: one.CheckInAttachment, CheckOutAttachment: one.CheckInAttachment}},
		{"both-fields", sdk.CreateBoyaMaterial{AttendanceTags: base.AttendanceTags, CheckInAttachment: &sdk.BoyaQrAttachment{QrPayload: code.CheckInAttachment.QrPayload, Image: one.CheckInAttachment.Image}}},
		{"empty-attachment", sdk.CreateBoyaMaterial{AttendanceTags: base.AttendanceTags, CheckInAttachment: &sdk.BoyaQrAttachment{}}},
		{"missing-attendance", sdk.CreateBoyaMaterial{}},
		{"duplicate-method", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{base.AttendanceTags[0], both.AttendanceTags[0]}}},
		{"missing-stages", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.RollCall}}}},
		{"empty-stages", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{}}}}},
		{"wrong-location-method", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.RollCall, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}, HasLocation: new(false)}}}},
		{"unknown-method", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: "unknown", Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}}}},
		{"unknown-stage", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{"unknown"}}}}},
	} {
		if _, err := s.CreateBoyaMaterial(ctx, author, school, courseID, tc.name, tc.input); !errors.Is(err, community.ErrInput) {
			t.Fatalf("%s = %v, want invalid input", tc.name, err)
		}
	}
	for i, payload := range []string{
		"", "   ", "\tfixture", "fixture\ncode", "fixture\x7f", "fixture\x00code", string([]byte{0xff}),
		"\u00a0JaVaScRiPt:alert(1)", " data:fixture", "vbscript:fixture", strings.Repeat("x", 2049), strings.Repeat("码", 683),
	} {
		bad := base
		bad.CheckInAttachment = &sdk.BoyaQrAttachment{QrPayload: &payload}
		if _, err := s.CreateBoyaMaterial(ctx, author, school, courseID, "invalid-payload", bad); !errors.Is(err, community.ErrInput) {
			t.Fatalf("invalid payload fixture %d: %v", i, err)
		}
	}

	host.missingBoyaImage = "in-version"
	imageCalls := 0
	host.observe = func(port string) {
		if repo.Pool.Stat().AcquiredConns() != 0 {
			t.Errorf("%s read in transaction", port)
		}
		if port == "media" {
			imageCalls++
		}
	}
	visible, err := s.ListBoyaMaterials(ctx, peer, courseID, sdk.ListBoyaMaterialsParams{SchoolId: school})
	if err != nil || len(visible.Items) != 4 {
		t.Fatalf("material list = %+v, %v", visible, err)
	}
	byID := map[string]sdk.BoyaMaterial{}
	for _, item := range visible.Items {
		byID[item.Id] = item
	}
	if got := byID[coded.Id]; !reflect.DeepEqual(got.CheckInAttachment, &sdk.BoyaQrAttachment{QrPayload: new("fixture-code")}) || got.CheckOutAttachment != nil {
		t.Fatalf("payload-only attachment = %+v", got)
	}
	if got := byID[pair.Id]; !reflect.DeepEqual(got.AttendanceTags, both.AttendanceTags) ||
		got.CheckInAttachment != nil || !reflect.DeepEqual(got.CheckOutAttachment, &sdk.BoyaQrAttachment{Image: new("ref-out-version")}) {
		t.Fatalf("checkout reference after check-in image disappears = %+v", got)
	}
	if got := byID[single.Id]; !reflect.DeepEqual(got.CheckInAttachment, &sdk.BoyaQrAttachment{Image: new("ref-single-version")}) || got.CheckOutAttachment != nil {
		t.Fatalf("check-in reference = %+v", got)
	}
	if imageCalls != 1 || len(host.boyaImageReads) != 3 {
		t.Fatalf("media lookups = %v", host.boyaImageReads)
	}
	wantImages := []community.ImageReference{
		{ObjectID: pair.Id, MediaRevision: pair.Revision, Kind: community.BoyaMaterial, VersionID: "in-version"},
		{ObjectID: pair.Id, MediaRevision: pair.Revision, Kind: community.BoyaMaterial, VersionID: "out-version"},
		{ObjectID: single.Id, MediaRevision: single.Revision, Kind: community.BoyaMaterial, VersionID: "single-version"},
	}
	if !reflect.DeepEqual(host.boyaImageReads, wantImages) {
		t.Fatalf("wrong attachment bindings: %v", host.boyaImageReads)
	}
	host.observe = nil

	if err := s.Deliver(ctx, 30); err != nil {
		t.Fatal(err)
	}
	changes := host.boyaMediaChanges
	if len(changes) != 2 || !reflect.DeepEqual(changes[0].Images, []string{"single-version"}) ||
		!reflect.DeepEqual(changes[1].Images, []string{"in-version", "out-version"}) {
		t.Fatalf("media publication events = %+v", changes)
	}
	if err := s.DeleteBoyaMaterial(ctx, author, school, pair.Id, "delete-pair", pair.Revision); err != nil {
		t.Fatal(err)
	}
	checkImages(1)
	if err := s.Deliver(ctx, 30); err != nil {
		t.Fatal(err)
	}
	changes = host.boyaMediaChanges
	if len(changes) != 3 || !reflect.DeepEqual(changes[2].RetiredImages, []string{"in-version", "out-version"}) {
		t.Fatalf("media retirement events = %+v", changes)
	}

	for _, tc := range []struct {
		statement string
		args      []any
	}{
		{`UPDATE community_posts.boya_materials SET attendance_tags=$2::jsonb WHERE id=$1`, []any{coded.Id, `[{"method":"qr","stages":["check_out"]},{"method":"roll_call","stages":["check_in"]}]`}},
		{`UPDATE community_posts.boya_materials SET attendance_tags=$2::jsonb WHERE id=$1`, []any{coded.Id, `[{"method":"qr","stages":["check_in"]},{"method":"qr","stages":["check_out"]}]`}},
		{`UPDATE community_posts.boya_materials SET attendance_tags=$2::jsonb WHERE id=$1`, []any{coded.Id, `[{"method":"qr","stages":["check_in"]},{"method":"roll_call","has_location":false}]`}},
		{`UPDATE community_posts.boya_materials SET check_in_qr_payload='extra-code' WHERE id=$1`, []any{single.Id}},
		{`UPDATE community_posts.boya_materials SET images='{}' WHERE id=$1`, []any{single.Id}},
		{`UPDATE community_posts.boya_materials SET check_in_qr_payload=$2 WHERE id=$1`, []any{coded.Id, strings.Repeat("码", 683)}},
		{`UPDATE community_posts.boya_materials SET check_in_qr_payload=$2 WHERE id=$1`, []any{coded.Id, "JaVaScRiPt:alert(1)"}},
	} {
		_, err := repo.Pool.Exec(ctx, tc.statement, tc.args...)
		var pgError *pgconn.PgError
		if !errors.As(err, &pgError) || pgError.Code != "23514" {
			t.Fatalf("database accepted invalid attachment for %s: %v", tc.statement, err)
		}
	}
}

func TestBoyaSyncDoesNotShareImageOriginsAcrossSchools(t *testing.T) {
	_, _, repo := fixture(t)
	origins := map[string]string{"school-a": "https://images-a.invalid", "school-b": "https://images-b.invalid"}
	syncer, err := posts.NewBoyaSynchronizer(repo, origins)
	if err != nil {
		t.Fatal(err)
	}
	origins["school-a"] = "https://images-b.invalid"
	for scope, want := range map[string]string{"school-a": "https://images-a.invalid/detail.png", "school-b": "https://images-b.invalid/detail.png", "school-c": ""} {
		items, err := syncer.UpsertBoyaCourses(t.Context(), scope, time.Now(), []sdk.BoyaCourse{{ExternalId: "1", CourseName: "Example", State: sdk.BoyaCourseStatePublished, Description: `<img src="/detail.png">`}})
		if err != nil || len(items) != 1 {
			t.Fatalf("%s items=%v err=%v", scope, items, err)
		}
		images := items[0].DescriptionImages
		if want == "" && images != nil || want != "" && !reflect.DeepEqual(images, &[]string{want}) {
			t.Fatalf("school=%s images=%v want=%q", scope, images, want)
		}
	}
}
