package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/chat"
	"github.com/StuHelper/stuhelper-community/httpapi"
	"github.com/StuHelper/stuhelper-community/posts"
)

type testAuth struct {
	forbidden     atomic.Bool
	chatForbidden atomic.Bool
}

func (a *testAuth) Authenticate(r *http.Request) (community.Principal, error) {
	if r.Header.Get("X-Test-User") == "" {
		return community.Principal{}, httpapi.ErrUnauthenticated
	}
	return community.Principal{Issuer: "urn:test", Subject: r.Header.Get("X-Test-User")}, nil
}

func (a *testAuth) Authorize(_ context.Context, _ community.Principal, capability, _ string) error {
	if a.forbidden.Load() {
		return httpapi.ErrForbidden
	}
	if capability == "community.chat.read" && a.chatForbidden.Load() {
		return httpapi.ErrForbidden
	}
	return nil
}

type stubPostsRepo struct {
	calls    atomic.Int32
	total    atomic.Int64
	delay    time.Duration
	onMutate func(string)
}

func (s *stubPostsRepo) SetOnMutate(fn func(string)) { s.onMutate = fn }

func (s *stubPostsRepo) Create(_ context.Context, in posts.CreateInput) (posts.Post, error) {
	s.total.Add(1)
	if s.onMutate != nil {
		s.onMutate(in.SchoolID)
	}
	return posts.Post{SchoolID: in.SchoolID, Title: in.Title, Revision: 1}, nil
}
func (s *stubPostsRepo) Get(context.Context, string, string) (posts.Post, error) {
	return posts.Post{}, community.ErrNotImplemented
}
func (s *stubPostsRepo) List(context.Context, posts.ListFilter) ([]posts.Post, error) {
	return nil, community.ErrNotImplemented
}
func (s *stubPostsRepo) SchoolSummary(_ context.Context, schoolID string) (posts.SchoolSummary, error) {
	s.calls.Add(1)
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	v := s.total.Load()
	return posts.SchoolSummary{SchoolID: schoolID, TotalPosts: v, LatestRevision: v}, nil
}

type stubChatRepo struct {
	calls atomic.Int32
}

func (s *stubChatRepo) CreateRoom(context.Context, chat.CreateRoomInput) (chat.Room, error) {
	return chat.Room{}, community.ErrNotImplemented
}
func (s *stubChatRepo) GetRoom(context.Context, string, string) (chat.Room, error) {
	return chat.Room{}, community.ErrNotImplemented
}
func (s *stubChatRepo) ListRooms(context.Context, chat.ListFilter) ([]chat.Room, error) {
	return nil, community.ErrNotImplemented
}
func (s *stubChatRepo) SchoolSummary(_ context.Context, schoolID string) (chat.SchoolSummary, error) {
	s.calls.Add(1)
	return chat.SchoolSummary{SchoolID: schoolID, TotalRooms: 3, LatestRevision: 3}, nil
}

// CACHE-L3-ETAG-01: verifies 50 concurrent cold reads coalesce to 1 DB read,
// matching ETag returns 304 with 0 DB reads after live auth, capability-scoped
// authorization hides chat counts when chat.read is denied, revoked auth immediately
// returns 403 even with matching ETag, and Create automatically invalidates the cache
// without racing concurrent readers.
func TestSchoolSummaryL3CoalescingLiveAuthAndConditionalETag(t *testing.T) {
	auth := &testAuth{}
	pRepo := &stubPostsRepo{delay: 30 * time.Millisecond}
	pRepo.total.Store(5)
	cRepo := &stubChatRepo{}

	h := &httpapi.Handler{
		Authorizer: auth,
		Posts:      pRepo,
		Chat:       cRepo,
		CacheTTL:   time.Minute,
	}
	mux := http.NewServeMux()
	h.Register(mux)

	// Concurrent invalidation and first cold read must be race-free under -race.
	var raceWG sync.WaitGroup
	raceWG.Add(1)
	go func() {
		defer raceWG.Done()
		h.InvalidateSchool("other-school")
	}()

	const concurrency = 50
	var wg sync.WaitGroup
	etags := make([]string, concurrency)
	for i := range concurrency {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/v1/community/schools/buaa/summary", nil)
			req.Header.Set("X-Test-User", "u1")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("req %d status=%d body=%s", idx, rec.Code, rec.Body.String())
				return
			}
			etags[idx] = rec.Header().Get("ETag")
		}(i)
	}
	wg.Wait()
	raceWG.Wait()

	if pRepo.calls.Load() != 1 || cRepo.calls.Load() != 1 {
		t.Fatalf("singleflight failed to coalesce 50 concurrent reads: postsCalls=%d chatCalls=%d", pRepo.calls.Load(), cRepo.calls.Load())
	}
	etag := etags[0]
	if etag == "" {
		t.Fatal("missing ETag header on 200 response")
	}

	// Posts-only caller must not see total_rooms and must get a distinct capability-scoped ETag.
	auth.chatForbidden.Store(true)
	reqPostsOnly := httptest.NewRequest("GET", "/api/v1/community/schools/buaa/summary", nil)
	reqPostsOnly.Header.Set("X-Test-User", "u2")
	reqPostsOnly.Header.Set("If-None-Match", etag)
	recPostsOnly := httptest.NewRecorder()
	mux.ServeHTTP(recPostsOnly, reqPostsOnly)
	if recPostsOnly.Code != http.StatusOK {
		t.Fatalf("posts-only caller got %d instead of 200", recPostsOnly.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(recPostsOnly.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if _, leaked := body["total_rooms"]; leaked {
		t.Fatalf("posts-only caller leaked total_rooms: %v", body)
	}
	if cRepo.calls.Load() != 1 {
		t.Fatalf("posts-only caller queried chat repo: chatCalls=%d", cRepo.calls.Load())
	}
	if recPostsOnly.Header().Get("ETag") == etag {
		t.Fatalf("posts-only caller reused full-scope ETag %q", etag)
	}
	auth.chatForbidden.Store(false)

	// Conditional request with matching ETag must hit L3 cache, skip DB, and return 304.
	req304 := httptest.NewRequest("GET", "/api/v1/community/schools/buaa/summary", nil)
	req304.Header.Set("X-Test-User", "u1")
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	mux.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified || rec304.Body.Len() != 0 {
		t.Fatalf("expected 304 with empty body, got %d len=%d", rec304.Code, rec304.Body.Len())
	}
	if pRepo.calls.Load() != 2 {
		t.Fatalf("304 triggered unexpected DB load: calls=%d", pRepo.calls.Load())
	}

	// Revoking user permission must return 403 immediately even with matching ETag.
	auth.forbidden.Store(true)
	req403 := httptest.NewRequest("GET", "/api/v1/community/schools/buaa/summary", nil)
	req403.Header.Set("X-Test-User", "u1")
	req403.Header.Set("If-None-Match", etag)
	rec403 := httptest.NewRecorder()
	mux.ServeHTTP(rec403, req403)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("revoked user got %d instead of 403 with matching ETag", rec403.Code)
	}

	// Restore permission, create a post (which triggers bound post-commit invalidation),
	// and confirm old ETag immediately returns fresh 200 + updated ETag.
	auth.forbidden.Store(false)
	if _, err := pRepo.Create(t.Context(), posts.CreateInput{SchoolID: "buaa", Title: "Fresh post"}); err != nil {
		t.Fatal(err)
	}
	reqNew := httptest.NewRequest("GET", "/api/v1/community/schools/buaa/summary", nil)
	reqNew.Header.Set("X-Test-User", "u1")
	reqNew.Header.Set("If-None-Match", etag)
	recNew := httptest.NewRecorder()
	mux.ServeHTTP(recNew, reqNew)
	if recNew.Code != http.StatusOK || recNew.Header().Get("ETag") == etag {
		t.Fatalf("expected fresh 200 with new ETag after Create, got code=%d etag=%q", recNew.Code, recNew.Header().Get("ETag"))
	}
}
