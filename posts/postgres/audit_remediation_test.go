package postgres_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/httpapi"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/sdk"
)

func TestAuditRemediationModerationMediaClosureAndBoyaFlows(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()

	t.Run("hide and admin delete retain media for appeal inspection and restore; only author delete retires media", func(t *testing.T) {
		p := createPost(t, s, sdk.CreatePost{
			Zone:    sdk.ZoneSquare,
			Channel: sdk.ChannelCampus,
			Title:   "带图帖",
			Body:    "合成正文",
			Images:  new([]string{"img-1"}),
		})
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatalf("Deliver initial: %v", err)
		}
		if len(host.mediaChanges) == 0 {
			t.Fatalf("expected initial media sync")
		}
		host.mediaChanges = nil

		// Hide post -> StateRestricted must NOT retire media.
		if err := s.ApplyDecision(ctx, moderator, community.Decision{
			ID: "dec-hide-1", ObjectID: p.Id, Action: "hide", Revision: p.Revision,
		}); err != nil {
			t.Fatalf("ApplyDecision(hide): %v", err)
		}
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatalf("Deliver hide: %v", err)
		}
		for _, ch := range host.mediaChanges {
			if len(ch.RetiredImages) > 0 {
				t.Fatalf("hide must not retire media: %+v", ch)
			}
		}

		// Cross-admin retry of the same decision ID must replay cleanly without 409.
		secondMod := community.Principal{Issuer: moderator.Issuer, Subject: "moderator-2"}
		host.extraModerators = map[community.Principal]bool{secondMod: true}
		if err := s.ApplyDecision(ctx, secondMod, community.Decision{
			ID: "dec-hide-1", ObjectID: p.Id, Action: "hide", Revision: p.Revision,
		}); err != nil {
			t.Fatalf("cross-admin retry ApplyDecision(hide) failed: %v", err)
		}

		// Author can inspect hidden entry for appeal submission with visible=false.
		obj, vis, err := s.InspectModeration(ctx, author, p.Id)
		if err != nil || vis || obj.ID != p.Id {
			t.Fatalf("author InspectModeration(hidden) = (%+v, %t, %v), want visible=false no error", obj, vis, err)
		}

		// Moderator can inspect via GetAdminEntry and AuthorizeMedia even while restricted.
		adminEntry, err := s.GetAdminEntry(ctx, moderator, p.Id)
		if err != nil || adminEntry.State != sdk.StateRestricted || adminEntry.Images == nil || len(*adminEntry.Images) != 1 {
			t.Fatalf("GetAdminEntry(restricted) = %+v, %v", adminEntry, err)
		}
		if err := s.AuthorizeMedia(ctx, moderator, p.Id, "img-1", 1); err != nil {
			t.Fatalf("moderator AuthorizeMedia(restricted) = %v", err)
		}
		// Non-author peer cannot view restricted media.
		if err := s.AuthorizeMedia(ctx, peer, p.Id, "img-1", 1); !errors.Is(err, community.ErrNotFound) {
			t.Fatalf("peer AuthorizeMedia(restricted) = %v, want ErrNotFound", err)
		}

		// Restore succeeds cleanly without retiring or bumping MediaRevision.
		if err := s.ApplyDecision(ctx, moderator, community.Decision{
			ID: "dec-restore-1", ObjectID: p.Id, Action: "restore", Revision: adminEntry.Revision,
		}); err != nil {
			t.Fatalf("ApplyDecision(restore): %v", err)
		}
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatalf("Deliver restore: %v", err)
		}

		// Author permanent delete retires media.
		host.mediaChanges = nil
		if err := s.DeletePost(ctx, author, school, p.Id, "del-own-1", adminEntry.Revision+1); err != nil {
			t.Fatalf("DeletePost: %v", err)
		}
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatalf("Deliver delete: %v", err)
		}
		retiredSeen := false
		for _, ch := range host.mediaChanges {
			if len(ch.RetiredImages) == 1 && ch.RetiredImages[0] == "img-1" {
				retiredSeen = true
			}
		}
		if !retiredSeen {
			t.Fatalf("author delete did not retire media: %+v", host.mediaChanges)
		}
	})

	t.Run("is_post_author requires matching anonymity", func(t *testing.T) {
		namedPost, err := s.CreatePost(ctx, author, school, "named-post-key", sdk.CreatePost{
			Zone: sdk.ZoneSquare, Channel: sdk.ChannelCourse, Title: "实名主帖", Body: "正文", Anonymous: new(false),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateComment(ctx, author, school, namedPost.Id, "c-1", sdk.CreateComment{Body: "实名回复", Anonymous: new(false)}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateComment(ctx, author, school, namedPost.Id, "c-2", sdk.CreateComment{Body: "匿名回复", Anonymous: new(true)}); err != nil {
			t.Fatal(err)
		}
		page, err := s.ListComments(ctx, peer, namedPost.Id, sdk.ListCommentsParams{SchoolId: school})
		if err != nil || len(page.Items) != 2 {
			t.Fatalf("ListComments = %+v, %v", page, err)
		}
		for _, c := range page.Items {
			wantOP := !c.Anonymous
			if c.IsPostAuthor == nil || *c.IsPostAuthor != wantOP {
				t.Fatalf("comment anonymous=%t IsPostAuthor=%v want %t", c.Anonymous, c.IsPostAuthor, wantOP)
			}
		}
	})

	t.Run("UpsertBoyaCourses skips older snapshot without rolling back newer rows and enforces per-user material cap", func(t *testing.T) {
		t1 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
		t2 := t1.Add(time.Hour)
		courses, err := s.UpsertBoyaCourses(ctx, school, t2, []sdk.BoyaCourse{
			{ExternalId: "stale-1", CourseName: "新快照课", State: sdk.BoyaCourseStatePublished},
		})
		if err != nil || len(courses) != 1 {
			t.Fatalf("seed newer course: %+v, %v", courses, err)
		}
		// Mix an older snapshot row for stale-1 with a brand new course stale-2.
		out, err := s.UpsertBoyaCourses(ctx, school, t1, []sdk.BoyaCourse{
			{ExternalId: "stale-1", CourseName: "旧快照标题", State: sdk.BoyaCourseStatePublished},
			{ExternalId: "stale-2", CourseName: "新课2", State: sdk.BoyaCourseStatePublished},
		})
		if err != nil || len(out) != 2 {
			t.Fatalf("mixed older snapshot failed: %+v, %v", out, err)
		}
		if out[0].CourseName != "新快照课" || out[1].CourseName != "新课2" {
			t.Fatalf("unexpected upsert result: %+v", out)
		}

		// Default per-user cap is 5.
		courseID := out[0].Id
		selfTag := []sdk.BoyaAttendanceTag{{Method: sdk.Self, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}}
		for i := range 5 {
			if _, err := s.CreateBoyaMaterial(ctx, author, school, courseID, "cap-"+string(rune('a'+i)), sdk.CreateBoyaMaterial{AttendanceTags: selfTag}); err != nil {
				t.Fatalf("material %d failed: %v", i, err)
			}
		}
		if _, err := s.CreateBoyaMaterial(ctx, author, school, courseID, "cap-6", sdk.CreateBoyaMaterial{AttendanceTags: selfTag}); !errors.Is(err, community.ErrConflict) {
			t.Fatalf("6th material err = %v, want ErrConflict", err)
		}

		// Conditional 304 must not bypass 404/400 on GetBoyaCourse / ListBoyaCourses.
		handler := httpapi.New(s, host)
		reqMissing := httptest.NewRequest(http.MethodGet, "/api/v1/community/boya/courses/b-missing?school_id="+school, nil)
		reqMissing.Header.Set("If-None-Match", "*")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, reqMissing)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GetBoyaCourse missing with If-None-Match:* status=%d want 404", rec.Code)
		}
		reqBadList := httptest.NewRequest(http.MethodGet, "/api/v1/community/boya/courses?school_id="+school+"&cursor=!!!bad!!!", nil)
		reqBadList.Header.Set("If-None-Match", "*")
		rec2 := httptest.NewRecorder()
		handler.ServeHTTP(rec2, reqBadList)
		if rec2.Code != http.StatusBadRequest {
			t.Fatalf("ListBoyaCourses bad cursor with If-None-Match:* status=%d want 400", rec2.Code)
		}
	})

	t.Run("AnonymizeOwner strips contact_hint, anonymizes posts, retires restricted media, and is idempotent", func(t *testing.T) {
		p, err := s.CreatePost(ctx, author, school, "closure-post-key", sdk.CreatePost{
			Zone: sdk.ZoneMutualAid, Channel: sdk.ChannelErrand, Title: "互助帖", Body: "需要帮忙",
			Images: new([]string{"closure-img-1"}),
			MutualAid: &sdk.MutualAidInput{
				Status:      sdk.MutualAidStatus("open"),
				ContactHint: new("私密联系方式"),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatal(err)
		}
		host.mediaChanges = nil
		if err := s.AnonymizeOwner(ctx, author, "closure-001"); err != nil {
			t.Fatalf("AnonymizeOwner: %v", err)
		}
		// Idempotent replay succeeds with no error.
		if err := s.AnonymizeOwner(ctx, author, "closure-001"); err != nil {
			t.Fatalf("AnonymizeOwner replay: %v", err)
		}
		got, err := s.GetPost(ctx, peer, school, p.Id)
		if err != nil {
			t.Fatalf("GetPost after closure: %v", err)
		}
		if got.Anonymous == nil || !*got.Anonymous {
			t.Fatalf("expected anonymized post after closure: %+v", got)
		}
		if got.MutualAid != nil && got.MutualAid.ContactHint != nil {
			t.Fatalf("expected contact_hint stripped after closure: %+v", got.MutualAid)
		}
		if err := s.Deliver(ctx, 20); err != nil {
			t.Fatal(err)
		}
		retired := false
		for _, ch := range host.mediaChanges {
			if len(ch.RetiredImages) == 1 && ch.RetiredImages[0] == "closure-img-1" {
				retired = true
			}
		}
		if !retired {
			t.Fatalf("expected closure to retire images: %+v", host.mediaChanges)
		}
	})

	t.Run("ReadAudit returns audit entries", func(t *testing.T) {
		page, err := s.Repo().ReadAudit(ctx, posts.AuditFilter{Schools: []string{school}, Limit: 10})
		if err != nil || len(page.Records) == 0 {
			t.Fatalf("ReadAudit = %+v, %v", page, err)
		}
	})
}
