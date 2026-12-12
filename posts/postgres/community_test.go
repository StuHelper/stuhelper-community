package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/httpapi"
	"github.com/StuHelper/stuhelper-community/posts"
	pg "github.com/StuHelper/stuhelper-community/posts/postgres"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/StuHelper/stuhelper-platform/account"
	"github.com/jackc/pgx/v5/pgxpool"
)

const school = "sample-school"

var (
	author    = community.Principal{Issuer: "test", Subject: "private-author-key"}
	peer      = community.Principal{Issuer: "test", Subject: "private-peer-key"}
	moderator = community.Principal{Issuer: "test", Subject: "school-admin"}
	outsider  = community.Principal{Issuer: "test", Subject: "other-school-admin"}
)

type ports struct {
	observe          func(string)
	authorCalls      int
	authorOwners     []community.Principal
	targetVisible    bool
	unavailable      bool
	requireSession   bool
	boyaPending      bool
	validatedBoya    int
	missingBoyaImage string
	boyaImageReads   []community.ImageReference
	boyaMediaChanges []community.MediaChange
	notes            []community.ReplyNotice
	reviews          []community.Object
}

func (p *ports) Authenticate(r *http.Request) (community.Principal, error) {
	if p.requireSession && r.Header.Get("Authorization") != "Bearer test" {
		return community.Principal{}, community.ErrUnauthenticated
	}
	return author, nil
}
func (p *ports) Authorize(_ context.Context, actor community.Principal, action, schoolID string) error {
	if p.unavailable {
		return community.ErrUnavailable
	}
	if schoolID != school || actor == outsider || (action == community.Moderate && actor != moderator) {
		return community.ErrForbidden
	}
	return nil
}
func (p *ports) PublicAuthors(_ context.Context, owners []community.Principal) (map[community.Principal]string, error) {
	if p.observe != nil {
		p.observe("authors")
	}
	p.authorCalls++
	p.authorOwners = append(p.authorOwners, owners...)
	names := make(map[community.Principal]string, len(owners))
	for _, o := range owners {
		names[o] = "公开昵称"
	}
	return names, nil
}
func (p *ports) ValidateImages(_ context.Context, object community.Object, _ []string) error {
	if object.Kind == community.BoyaMaterial {
		p.validatedBoya++
	}
	return nil
}
func (p *ports) ReadImages(_ context.Context, _ community.Principal, images []community.ImageReference) (map[community.ImageReference]string, error) {
	if p.observe != nil {
		p.observe("media")
	}
	refs := make(map[community.ImageReference]string, len(images))
	for _, image := range images {
		if image.Kind != community.BoyaMaterial {
			refs[image] = image.VersionID
			continue
		}
		p.boyaImageReads = append(p.boyaImageReads, image)
		if image.VersionID != p.missingBoyaImage {
			refs[image] = "ref-" + image.VersionID
		}
	}
	return refs, nil
}
func (p *ports) SyncImages(_ context.Context, change community.MediaChange) error {
	if change.Current.Kind == community.BoyaMaterial {
		p.boyaMediaChanges = append(p.boyaMediaChanges, change)
	}
	return nil
}
func (p *ports) VisibleTargets(_ context.Context, _ community.Principal, _ string, targets []sdk.LinkedTarget) (map[sdk.LinkedTarget]bool, error) {
	if p.observe != nil {
		p.observe("targets")
	}
	out := map[sdk.LinkedTarget]bool{}
	for _, target := range targets {
		out[target] = p.targetVisible
	}
	return out, nil
}
func (p *ports) Check(_ context.Context, _, kind, title, _ string) (string, error) {
	if title == "禁止样例" {
		return "blocked", nil
	}
	if kind == string(community.BoyaMaterial) && p.boyaPending {
		return "pending", nil
	}
	return "published", nil
}
func (p *ports) Track(_ context.Context, _ string, object community.Object) error {
	p.reviews = append(p.reviews, object)
	return nil
}
func (*ports) Report(_ context.Context, _ community.Principal, _ string, object community.Object, _ sdk.ReportInput) (sdk.ReportReceipt, error) {
	return sdk.ReportReceipt{Id: "report-" + object.ID, Revision: 1}, nil
}
func (p *ports) NotifyReply(_ context.Context, notice community.ReplyNotice) error {
	p.notes = append(p.notes, notice)
	return nil
}

func fixture(t *testing.T) (*posts.Service, *ports, *pg.Repository) {
	t.Helper()
	dsn := os.Getenv("STUHELPER_COMMUNITY_TEST_DSN")
	if dsn == "" {
		t.Fatal("STUHELPER_COMMUNITY_TEST_DSN is required")
	}
	ctx := t.Context()
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	dbName := "test_community_" + hex.EncodeToString(suffix[:])
	role := dbName + "_runtime"

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE ROLE "+role+" LOGIN"); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanCtx, "DROP DATABASE "+dbName+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
		if _, err := admin.Exec(cleanCtx, "DROP ROLE IF EXISTS "+role); err != nil {
			t.Error(err)
		}
		admin.Close()
	})

	migration, err := pgxpool.New(ctx, dsn+" dbname="+dbName)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := pg.Migrate(ctx, migration); err != nil {
			migration.Close()
			t.Fatal(err)
		}
	}
	if err := pg.GrantRuntime(ctx, migration, role); err != nil {
		migration.Close()
		t.Fatal(err)
	}
	if _, err := migration.Exec(ctx, "CREATE SCHEMA private_module; CREATE TABLE private_module.records (id integer)"); err != nil {
		migration.Close()
		t.Fatal(err)
	}
	migration.Close()

	cfg, err := pgxpool.ParseConfig(dsn + " dbname=" + dbName)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.User = role
	cfg.ConnConfig.Password = ""
	runtimePool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtimePool.Close() })

	for _, query := range []string{
		"SELECT * FROM private_module.records",
		"CREATE TABLE community_posts.outside_migrations (id integer)",
		"DELETE FROM community_posts.audit_logs",
		"DELETE FROM community_posts.outbox_events",
	} {
		if _, err := runtimePool.Exec(ctx, query); err == nil {
			t.Fatalf("runtime role can execute forbidden statement: %s", query)
		}
	}

	q, err := pg.NewOutbox()
	if err != nil {
		t.Fatal(err)
	}
	host := &ports{targetVisible: true}
	repo := &pg.Repository{Pool: runtimePool, Outbox: q}
	if err := repo.CheckRuntime(ctx); err != nil {
		t.Fatalf("CheckRuntime failed on runtime role: %v", err)
	}
	service, err := posts.New(repo, community.HostPorts{
		Authorizer: host, Profiles: host, Media: host, References: host, Moderation: host, Notifications: host,
		BoyaImageOrigins: map[string]string{school: "https://boya.invalid"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, host, repo
}

func createPost(t *testing.T, s *posts.Service, in sdk.CreatePost) sdk.ContentReceipt {
	t.Helper()
	out, err := s.CreatePost(t.Context(), author, school, "post-key", in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLinkedTargetRemovalRedactsFeedAndSearch(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()
	input := sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelResource, Title: "仅用于测试的标题", Body: "sample-old-body",
		LinkedTarget: &sdk.LinkedTarget{Id: "sample-resource", Kind: sdk.LinkedTargetKindResource}}
	receipt := createPost(t, s, input)
	if _, err := s.CreatePost(ctx, author, school, "second-post", input); err != nil {
		t.Fatal(err)
	}
	view, err := s.GetPost(ctx, peer, school, receipt.Id)
	if err != nil || view.Body == nil {
		t.Fatalf("initial linked resource view: %+v, %v", view, err)
	}
	host.targetVisible = false
	view, err = s.GetPost(ctx, peer, school, receipt.Id)
	if err != nil || view.UnavailableReason == nil || view.Body != nil || view.Title != nil || view.LinkedTarget != nil || view.Images != nil {
		t.Fatalf("placeholder leaked current content: %+v, %v", view, err)
	}
	page, err := s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school, Q: new("sample-old-body"), Limit: new(1)})
	if err != nil || len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatalf("search leaked an unavailable body: %+v, %v", page, err)
	}
}

func TestRepeatedReactionsAreAtomic(t *testing.T) {
	s, _, repo := fixture(t)
	ctx := t.Context()
	receipt := createPost(t, s, sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus, Title: "合成标题", Body: "合成正文"})
	for _, reaction := range []posts.Reaction{posts.Like, posts.Collect} {
		var group sync.WaitGroup
		for range 12 {
			group.Go(func() {
				out, err := s.SetReaction(ctx, peer, school, receipt.Id, "same-"+string(reaction), reaction, true)
				if err != nil || out.Count != 1 || !out.Active {
					t.Errorf("concurrent reaction = %+v, %v", out, err)
				}
			})
		}
		group.Wait()
		if _, err := s.SetReaction(ctx, peer, school, receipt.Id, "same-"+string(reaction), reaction, false); !errors.Is(err, community.ErrConflict) {
			t.Fatalf("same key for different arguments: %v", err)
		}
	}
	view, err := s.GetPost(ctx, peer, school, receipt.Id)
	if err != nil || view.LikeCount == nil || *view.LikeCount != 1 || view.CollectCount == nil || *view.CollectCount != 1 {
		t.Fatalf("post counters = %+v, %v", view, err)
	}
	for table, want := range map[string]int{"reactions": 2, "audit_logs": 3, "outbox_events": 3} {
		var count int
		if err := repo.Pool.QueryRow(ctx, "SELECT count(*) FROM community_posts."+table).Scan(&count); err != nil || count != want {
			t.Fatalf("%s rows = %d, %v; want %d", table, count, err, want)
		}
	}
}

func TestAnonymousRepliesDoNotExposeAccountIdentity(t *testing.T) {
	s, host, repo := fixture(t)
	ctx := t.Context()
	receipt := createPost(t, s, sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus, Title: "匿名标题", Body: "匿名正文", Anonymous: new(true)})
	if _, err := s.CreateComment(ctx, peer, school, receipt.Id, "comment-key", sdk.CreateComment{Body: "匿名回复", Anonymous: new(true)}); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school, Q: new("匿名正文")})
	if err != nil || len(page.Items) != 1 || page.Items[0].Author == nil || !page.Items[0].Author.Anonymous {
		t.Fatalf("post projection: %+v, %v", page, err)
	}
	comments, err := s.ListComments(ctx, author, receipt.Id, sdk.ListCommentsParams{SchoolId: school})
	if err != nil || len(comments.Items) != 1 || !comments.Items[0].Author.Anonymous {
		t.Fatalf("comment projection: %+v, %v", comments, err)
	}
	if err := s.Deliver(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if len(host.notes) != 1 || host.notes[0].PostID != receipt.Id {
		t.Fatalf("notification projection: %+v", host.notes)
	}
	raw, err := json.Marshal([]any{page, comments, host.notes[0].Presentation})
	if err != nil || strings.Contains(string(raw), author.Subject) || strings.Contains(string(raw), peer.Subject) || strings.Contains(string(raw), "公开昵称") {
		t.Fatalf("public payload contains an internal identity: %s, %v", raw, err)
	}
	var subject string
	if err := repo.Pool.QueryRow(ctx, "SELECT actor_subject FROM community_posts.audit_logs WHERE object_id=$1", receipt.Id).Scan(&subject); err != nil || subject != author.Subject {
		t.Fatalf("audit identity = %s, %v", subject, err)
	}
}

func TestModerationDecisionRequiresSchoolAndRevision(t *testing.T) {
	s, host, repo := fixture(t)
	host.boyaPending = true
	ctx := t.Context()
	courses, err := s.UpsertBoyaCourses(ctx, school, time.Now().UTC(), []sdk.BoyaCourse{{ExternalId: "synthetic-1", CourseName: "公开合成课程", State: sdk.BoyaCourseStatePublished}})
	if err != nil {
		t.Fatal(err)
	}
	material, err := s.CreateBoyaMaterial(ctx, author, school, courses[0].Id, "material-key", sdk.CreateBoyaMaterial{
		Title: new("资料图"), Anonymous: new(true),
		AttendanceTags:    []sdk.BoyaAttendanceTag{{Method: sdk.Qr, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}},
		CheckInAttachment: &sdk.BoyaQrAttachment{Image: new("sample-image")},
	})
	if err != nil || material.State != sdk.StatePendingReview {
		t.Fatalf("pending material = %+v, %v", material, err)
	}
	visible, err := s.ListBoyaMaterials(ctx, peer, courses[0].Id, sdk.ListBoyaMaterialsParams{SchoolId: school})
	if err != nil || len(visible.Items) != 0 {
		t.Fatalf("pending material leaked: %+v, %v", visible, err)
	}
	if err := s.Deliver(ctx, 30); err != nil || len(host.reviews) != 1 || host.reviews[0].Owner != author {
		t.Fatalf("review queue: %+v, %v", host.reviews, err)
	}
	decision := community.Decision{ID: "moderation-result", ObjectID: material.Id, Revision: material.Revision, Action: "publish"}
	if err := s.ApplyDecision(ctx, outsider, decision); !errors.Is(err, community.ErrForbidden) {
		t.Fatalf("out-of-school moderation = %v", err)
	}
	var denied int
	if err := repo.Pool.QueryRow(ctx, "SELECT count(*) FROM community_posts.audit_logs WHERE object_id=$1 AND result='denied' AND actor_subject=$2", material.Id, outsider.Subject).Scan(&denied); err != nil || denied != 1 {
		t.Fatalf("denied audit = %d, %v", denied, err)
	}
	before, err := s.GetBoyaCourse(ctx, peer, school, courses[0].Id)
	if err != nil || before.MaterialImageCount != 0 || before.ReportCount != 0 {
		t.Fatalf("denied decision changed the published count: %+v, %v", before, err)
	}
	if err := s.ApplyDecision(ctx, moderator, decision); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyDecision(ctx, moderator, decision); err != nil {
		t.Fatal("decision replay:", err)
	}
	course, err := s.GetBoyaCourse(ctx, peer, school, courses[0].Id)
	if err != nil || course.MaterialImageCount != 1 || course.ReportCount != 1 {
		t.Fatalf("course count after review: %+v, %v", course, err)
	}
	if err := s.DeleteBoyaMaterial(ctx, author, school, material.Id, "delete-key", material.Revision); !errors.Is(err, community.ErrConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	hide := community.Decision{ID: "moderation-hide", ObjectID: material.Id, Revision: material.Revision + 1, Action: "hide"}
	if err := s.ApplyDecision(ctx, moderator, hide); err != nil {
		t.Fatal(err)
	}
	hidden, err := s.GetBoyaCourse(ctx, peer, school, courses[0].Id)
	if err != nil || hidden.MaterialImageCount != 0 || hidden.ReportCount != 0 || len(hidden.AttendanceTags) != 0 {
		t.Fatalf("course after restricting the report: %+v, %v", hidden, err)
	}
	host.unavailable = true
	if _, err := s.GetBoyaCourse(ctx, peer, school, courses[0].Id); !errors.Is(err, community.ErrUnavailable) {
		t.Fatalf("read did not fail closed: %v", err)
	}
}

func TestCommunityHTTPReportRoutesAndAdmission(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()
	timestamp := time.Now().UTC()
	input := []sdk.BoyaCourse{{ExternalId: "synthetic-public-course", CourseName: "合成课程", State: sdk.BoyaCourseStatePublished}}
	courses, err := s.UpsertBoyaCourses(ctx, school, timestamp, input)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.UpsertBoyaCourses(ctx, school, timestamp, input)
	if err != nil || len(again) != 1 || again[0].Id != courses[0].Id {
		t.Fatalf("repeat public ingestion = %+v, %v", again, err)
	}

	host.requireSession = true
	handler := httpapi.New(s, host)
	call := func(method, path, key, body, ifNoneMatch string, auth bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if auth {
			req.Header.Set("Authorization", "Bearer test")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s = %d %s (%v), want %d", method, path, res.Code, res.Body, res.Header(), want)
		}
		if want >= 400 {
			if res.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("error response missing no-store: %v", res.Header())
			}
			if res.Header().Get("Content-Type") != "application/problem+json" {
				t.Fatalf("missing Problem JSON response: %v", res.Header())
			}
		} else if method != http.MethodGet {
			if res.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("write response missing no-store: %v", res.Header())
			}
		} else {
			if res.Header().Get("Cache-Control") != "private, no-cache" || res.Header().Get("ETag") == "" {
				t.Fatalf("GET response missing conditional caching headers: %v", res.Header())
			}
		}
		return res
	}
	created := func(raw []byte) sdk.ContentReceipt {
		t.Helper()
		var out sdk.ContentReceipt
		if err := json.Unmarshal(raw, &out); err != nil || out.Id == "" || out.Revision != 1 {
			t.Fatalf("invalid content receipt %s, %v", raw, err)
		}
		return out
	}

	const prefix = "/api/v1/community"
	const scope = "?school_id=" + school
	call(http.MethodGet, prefix+"/posts"+scope, "", "", "", false, http.StatusUnauthorized)
	call(http.MethodGet, prefix+"/boya/courses?school_id=unrelated-school", "", "", "", true, http.StatusForbidden)
	call(http.MethodPost, prefix+"/posts"+scope, "", `{"zone":"square","channel":"campus","title":"测试","body":"正文"}`, "", true, http.StatusBadRequest)
	call(http.MethodPost, prefix+"/posts"+scope, "blocked", `{"zone":"square","channel":"campus","title":"禁止样例","body":"正文"}`, "", true, http.StatusBadRequest)

	post := created(call(http.MethodPost, prefix+"/posts"+scope, "create", `{"zone":"mutual_aid","channel":"boya","title":"测试","body":"正文","mutual_aid":{"status":"open","contact_hint":"合成联络提示"}}`, "", true, http.StatusCreated).Body.Bytes())
	comment := created(call(http.MethodPost, prefix+"/posts/"+post.Id+"/comments"+scope, "comment", `{"body":"合成回覆"}`, "", true, http.StatusCreated).Body.Bytes())
	materialPath := prefix + "/boya/courses/" + courses[0].Id + "/materials" + scope
	for i, invalid := range []string{
		`{"attendance_tags":[{"method":"self","has_location":false}]}`,
		`{"attendance_tags":[{"method":"self","has_location":null}]}`,
		`{"attendance_tags":[{"method":"self","stages":["check_in"]},{"method":"self","stages":["check_out"]}]}`,
		`{"attendance_tags":[{"method":"self","stages":["check_in","check_in"]}]}`,
		`{"attendance_tags":[{"method":"signature"}]}`,
		`{"attendance_tags":[{"method":"self","stages":[]}]}`,
		`{"attendance_tags":[{"method":"invalid","stages":["check_in"]}]}`,
		`{"attendance_tags":[]}`,
	} {
		body := call(http.MethodPost, materialPath, "invalid-"+string(rune('a'+i)), invalid, "", true, http.StatusBadRequest).Body.Bytes()
		if !strings.Contains(string(body), "community_invalid_input") {
			t.Fatalf("missing invalid input code: %s", body)
		}
	}
	material := created(call(http.MethodPost, materialPath, "material", `{"title":"合成图片","attendance_tags":[{"method":"qr","stages":["check_in"]},{"method":"signature","stages":["check_in"]},{"method":"self","stages":["check_in","check_out"]}],"check_in_attachment":{"image":"uploaded-image-1"}}`, "", true, http.StatusCreated).Body.Bytes())
	if material.State != sdk.StatePublished {
		t.Fatalf("default material state = %s", material.State)
	}
	for _, target := range []string{"/posts/" + post.Id, "/comments/" + comment.Id, "/boya/materials/" + material.Id} {
		body := call(http.MethodPost, prefix+target+"/reports"+scope, "report-"+target, `{"reason":"合成举报"}`, "", true, http.StatusCreated).Body.Bytes()
		if !strings.Contains(string(body), `"revision":1`) {
			t.Fatalf("missing report receipt %s", body)
		}
	}

	// Verify conditional ETag / 304 on GetPost and ListBoyaCourses + live auth enforcement before 304.
	getPostRes := call(http.MethodGet, prefix+"/posts/"+post.Id+scope, "", "", "", true, http.StatusOK)
	if !strings.Contains(getPostRes.Body.String(), "合成联络提示") {
		t.Fatalf("published contact hint is missing: %s", getPostRes.Body.String())
	}
	call(http.MethodGet, prefix+"/posts/"+post.Id+scope, "", "", getPostRes.Header().Get("ETag"), true, http.StatusNotModified)

	boyaListRes := call(http.MethodGet, prefix+"/boya/courses"+scope, "", "", "", true, http.StatusOK)
	boyaETag := boyaListRes.Header().Get("ETag")
	call(http.MethodGet, prefix+"/boya/courses"+scope, "", "", boyaETag, true, http.StatusNotModified)
	// Unauthorized request with matching ETag MUST still return 401.
	call(http.MethodGet, prefix+"/boya/courses"+scope, "", "", boyaETag, false, http.StatusUnauthorized)
}

func TestPostSearchBoundsHiddenRowsAndContinues(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()
	input := sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus, Title: "Visible", Body: "search-sample"}
	visible := createPost(t, s, input)
	input.Channel = sdk.ChannelResource
	input.LinkedTarget = &sdk.LinkedTarget{Id: "sample-resource", Kind: sdk.LinkedTargetKindResource}
	for _, key := range []string{"second-post", "third-post"} {
		if _, err := s.CreatePost(ctx, author, school, key, input); err != nil {
			t.Fatal(err)
		}
	}
	host.targetVisible = false
	params := sdk.ListPostsParams{SchoolId: school, Q: new("search-sample"), Limit: new(1)}
	first, err := s.ListPosts(ctx, peer, params)
	if err != nil || len(first.Items) != 0 || first.NextCursor == nil {
		t.Fatalf("expected bounded scan with continuation: %+v, %v", first, err)
	}
	params.Cursor = first.NextCursor
	last, err := s.ListPosts(ctx, peer, params)
	if err != nil || len(last.Items) != 1 || last.Items[0].Id != visible.Id || last.NextCursor != nil {
		t.Fatalf("lost visible result: %+v, %v", last, err)
	}
}

func TestClosurePreservesDiscussionAndRetiresPrivateMaterial(t *testing.T) {
	s, _, repo := fixture(t)
	ctx := t.Context()
	const closure = "22222222-2222-4222-8222-222222222222"
	input := sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus, Title: "Discussion", Body: "Original", Images: &[]string{"img-1"}}
	post := createPost(t, s, input)
	if _, err := s.CreateComment(ctx, author, school, post.Id, "private-reply", sdk.CreateComment{Body: "Reply", Anonymous: new(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateComment(ctx, author, school, post.Id, "named-reply", sdk.CreateComment{Body: "Reply"}); err != nil {
		t.Fatal(err)
	}
	sale, err := s.CreatePost(ctx, author, school, "sale-key", sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelMarket, Title: "Sale", Body: "Private contact"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.CloseOwner(ctx, author, closure); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetPost(ctx, peer, school, post.Id)
	if err != nil || got.Body == nil || *got.Body != "Original" || got.Images == nil || len(*got.Images) != 0 || got.Author == nil || got.Author.DisplayName != account.ClosedNickname(closure) || got.Revision != post.Revision+1 {
		t.Fatalf("retained post: %+v %v", got, err)
	}
	comments, err := s.ListComments(ctx, peer, post.Id, sdk.ListCommentsParams{SchoolId: school})
	if err != nil || len(comments.Items) != 2 {
		t.Fatal(comments, err)
	}
	for _, item := range comments.Items {
		if item.Author.Anonymous == (item.Author.DisplayName == got.Author.DisplayName) {
			t.Fatal("incorrect attribution", item.Author)
		}
	}
	if _, err = s.GetPost(ctx, peer, school, sale.Id); !errors.Is(err, community.ErrNotFound) {
		t.Fatal("market post", err)
	}
	if _, err = s.CreatePost(ctx, author, school, "new-key", input); !errors.Is(err, community.ErrForbidden) {
		t.Fatal("new post", err)
	}
	var n int
	if err = repo.Pool.QueryRow(ctx, "SELECT count(*) FROM community_posts.idempotency_receipts WHERE actor_subject=$1", author.Subject).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestListAuthorsBatchOnlyVisibleSignedOwners(t *testing.T) {
	s, host, _ := fixture(t)
	input := sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus, Title: "Campus", Body: "Body"}
	post := createPost(t, s, input)
	for _, key := range []string{"post-a", "post-b"} {
		if _, err := s.CreatePost(t.Context(), author, school, key, input); err != nil {
			t.Fatal(err)
		}
	}
	input.Anonymous = new(true)
	if _, err := s.CreatePost(t.Context(), peer, school, "anon-post", input); err != nil {
		t.Fatal(err)
	}
	host.authorCalls = 0
	host.authorOwners = nil
	page, err := s.ListPosts(t.Context(), peer, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(page.Items) != 4 {
		t.Fatalf("list: %v, %d", err, len(page.Items))
	}
	if host.authorCalls != 1 || len(host.authorOwners) != 1 || host.authorOwners[0] != author {
		t.Fatalf("profile calls %d, owners %d", host.authorCalls, len(host.authorOwners))
	}
	for _, item := range page.Items {
		if item.Author == nil || !item.Author.Anonymous && item.Author.DisplayName != "公开昵称" {
			t.Fatal("author missing")
		}
	}
	for _, key := range []string{"reply-a", "reply-b"} {
		if _, err := s.CreateComment(t.Context(), peer, school, post.Id, key, sdk.CreateComment{Body: "Reply"}); err != nil {
			t.Fatal(err)
		}
	}
	host.authorCalls = 0
	host.authorOwners = nil
	comments, err := s.ListComments(t.Context(), author, post.Id, sdk.ListCommentsParams{SchoolId: school})
	if err != nil || len(comments.Items) != 2 || host.authorCalls != 1 || len(host.authorOwners) != 1 || host.authorOwners[0] != peer || comments.Items[0].Author.DisplayName != "公开昵称" {
		t.Fatalf("comments: %v, calls %d", err, host.authorCalls)
	}
}

func TestCommunityPageReadsBatchOutsideTransaction(t *testing.T) {
	s, host, repo := fixture(t)
	ctx := t.Context()
	input := sdk.CreatePost{Zone: sdk.ZoneSquare, Channel: sdk.ChannelResource, Title: "course", Body: "content",
		Images: &[]string{"image-a", "image-b"}, LinkedTarget: &sdk.LinkedTarget{Id: "shared-resource", Kind: sdk.LinkedTargetKindResource}}
	post := createPost(t, s, input)
	input.Anonymous = new(true)
	if _, err := s.CreatePost(ctx, peer, school, "second", input); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateComment(ctx, peer, school, post.Id, "reply", sdk.CreateComment{Body: "visible"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetReaction(ctx, peer, school, post.Id, "like", posts.Like, true); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	host.observe = func(port string) {
		calls[port]++
		if repo.Pool.Stat().AcquiredConns() != 0 {
			t.Errorf("%s read while holding community connection", port)
		}
	}
	page, err := s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(page.Items) != 2 || calls["targets"] != 1 || calls["media"] != 1 || calls["authors"] != 1 {
		t.Fatalf("calls=%v page=%+v err=%v", calls, page, err)
	}
	anon := page.Items[0].Author
	if anon == nil || !anon.IsViewer || !anon.Anonymous || anon.DisplayId == nil || anon.DisplayName != *anon.DisplayId || !*page.Items[1].Liked || *page.Items[1].Collected {
		t.Fatalf("anonymous or reaction mismatch: %+v", page.Items)
	}
	other, err := s.ListPosts(ctx, author, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(other.Items) != 2 || *other.Items[1].Liked || *other.Items[1].Collected {
		t.Fatalf("another viewer inherited reactions: %+v, %v", other, err)
	}
	clear(calls)
	if _, err := s.GetPost(ctx, peer, school, post.Id); err != nil || calls["targets"] != 1 || calls["media"] != 1 {
		t.Fatalf("detail=%v err=%v", calls, err)
	}
	clear(calls)
	if _, err := s.ListComments(ctx, peer, post.Id, sdk.ListCommentsParams{SchoolId: school}); err != nil || calls["targets"] != 1 || calls["authors"] != 1 {
		t.Fatalf("comments=%v err=%v", calls, err)
	}
	clear(calls)
	host.targetVisible = false
	page, err = s.ListPosts(ctx, peer, sdk.ListPostsParams{SchoolId: school})
	if err != nil || len(page.Items) != 2 || calls["targets"] != 1 || len(calls) != 1 || page.Items[0].Author != nil || page.Items[1].Images != nil {
		t.Fatalf("redaction calls=%v page=%+v err=%v", calls, page, err)
	}
	if _, err := s.ListComments(ctx, peer, post.Id, sdk.ListCommentsParams{SchoolId: school}); !errors.Is(err, community.ErrNotFound) || len(calls) != 1 {
		t.Fatalf("denied comments=%v err=%v", calls, err)
	}
}

func TestCommunityConditionalGETRechecksAllRoutes(t *testing.T) {
	s, host, _ := fixture(t)
	ctx := t.Context()
	post := createPost(t, s, sdk.CreatePost{Title: "read", Body: "before", Zone: sdk.ZoneSquare, Channel: sdk.ChannelCampus})
	rows, err := s.UpsertBoyaCourses(ctx, school, time.Now(), []sdk.BoyaCourse{{ExternalId: "sample-1", CourseName: "new", State: sdk.BoyaCourseStatePublished}})
	if err != nil {
		t.Fatal(err)
	}
	course := rows[0].Id
	host.requireSession = true
	h := httpapi.New(s, host)
	request := func(path, tag string, authenticated bool, want int) string {
		t.Helper()
		route, query, _ := strings.Cut(path, "?")
		r := httptest.NewRequest(http.MethodGet, httpapi.Prefix+route+"?school_id="+school+"&"+query, nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if authenticated {
			r.Header.Set("Authorization", "Bearer test")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s status=%d want=%d %s", path, w.Code, want, w.Body.String())
		}
		etag := w.Header().Get("ETag")
		if want >= 400 {
			var problem struct {
				Code, Title, Type string
				Status            int
			}
			if etag != "" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/problem+json" || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code == "" || problem.Title == "" || problem.Type == "" || problem.Status != want {
				t.Fatalf("problem %s %v %s", path, w.Header(), w.Body.String())
			}
		} else if w.Header().Get("Cache-Control") != "private, no-cache" || !strings.HasPrefix(etag, "\"") || (want == 304 && (w.Body.Len() != 0 || tag != etag)) || (want == 200 && (w.Body.Len() == 0 || tag == etag)) {
			t.Fatalf("%s conditional %v %s", path, w.Header(), w.Body.String())
		}
		return etag
	}
	tags := map[string]string{}
	for _, path := range []string{"/posts", "/posts/" + post.Id, "/posts/" + post.Id + "/comments", "/boya/courses", "/boya/courses/" + course, "/boya/courses/" + course + "/materials"} {
		tags[path] = request(path, "", true, 200)
		request(path, tags[path], true, 304)
		request(path, tags[path], false, 401)
	}
	if _, err = s.CreateComment(ctx, peer, school, post.Id, "reply", sdk.CreateComment{Body: "Changed"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateBoyaMaterial(ctx, peer, school, course, "attendance", sdk.CreateBoyaMaterial{AttendanceTags: []sdk.BoyaAttendanceTag{{Method: sdk.Self, Stages: []sdk.BoyaAttendanceStage{sdk.CheckIn}}}}); err != nil {
		t.Fatal(err)
	}
	for path, tag := range tags {
		request(path, tag, true, 200)
	}
	request("/boya/courses?limit=0", "*", true, 400)
	request("/boya/courses/missing", "*", true, 404)
}

func TestCommunityNotificationAndMediaTargetsOutsideTransaction(t *testing.T) {
	s, host, repo := fixture(t)
	ctx := t.Context()
	post := createPost(t, s, sdk.CreatePost{Title: "headline", Body: "text", Zone: sdk.ZoneSquare, Channel: sdk.ChannelResource,
		Images: &[]string{"photo"}, LinkedTarget: &sdk.LinkedTarget{Id: "resource", Kind: sdk.LinkedTargetKindResource}})
	reply, err := s.CreateComment(ctx, peer, school, post.Id, "reply", sdk.CreateComment{Body: "Comment"})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	host.observe = func(port string) {
		if port == "targets" {
			calls++
			if repo.Pool.Stat().AcquiredConns() != 0 {
				t.Errorf("community connection held during lookup")
			}
		}
	}
	refs := []posts.NotificationReference{{Kind: community.Post, ID: post.Id}, {Kind: community.Comment, ID: reply.Id}}
	out, err := s.NotificationTitles(ctx, peer, refs)
	if err != nil || len(out) != 2 || out[reply.Id].Title != "headline" || calls != 1 {
		t.Errorf("out=%v calls=%v err=%v", out, calls, err)
	}
	if err := s.AuthorizeMedia(ctx, peer, post.Id, "photo", 1); err != nil {
		t.Fatal(err)
	}
	if _, visible, err := s.InspectModeration(ctx, peer, post.Id); err != nil || !visible {
		t.Fatal(visible, err)
	}
	host.targetVisible = false
	out, err = s.NotificationTitles(ctx, peer, refs)
	if err != nil || len(out) != 0 {
		t.Fatalf("hidden target leaked %v: %v", out, err)
	}
	if err := s.AuthorizeMedia(ctx, peer, post.Id, "photo", 1); !errors.Is(err, community.ErrNotFound) {
		t.Fatal(err)
	}
	if _, visible, err := s.InspectModeration(ctx, peer, post.Id); !errors.Is(err, community.ErrNotFound) || visible {
		t.Fatal(visible, err)
	}
}
