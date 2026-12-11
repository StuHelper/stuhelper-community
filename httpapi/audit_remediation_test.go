package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/chat"
	"github.com/StuHelper/stuhelper-community/httpapi"
	"github.com/StuHelper/stuhelper-community/posts"
)

type stubRealCommunityAuth struct {
	authErr      error
	postsAuthErr error
	chatAuthErr  error
}

func (a stubRealCommunityAuth) Authenticate(*http.Request) (community.Principal, error) {
	if a.authErr != nil {
		return community.Principal{}, a.authErr
	}
	return community.Principal{Issuer: "urn:stuhelper:test", Subject: "u-1"}, nil
}

func (a stubRealCommunityAuth) Authorize(_ context.Context, _ community.Principal, action, _ string) error {
	if action == "community.posts.read" {
		return a.postsAuthErr
	}
	if action == "community.chat.read" {
		return a.chatAuthErr
	}
	return nil
}

type stubPostsSummary struct{}

func (stubPostsSummary) SchoolSummary(context.Context, string) (posts.SchoolSummary, error) {
	return posts.SchoolSummary{SchoolID: "s1", TotalPosts: 2, LatestRevision: 3}, nil
}

type auditStubChatRepo struct{}

func (auditStubChatRepo) CreateRoom(context.Context, chat.CreateRoomInput) (chat.Room, error) {
	return chat.Room{}, nil
}
func (auditStubChatRepo) GetRoom(context.Context, string, string) (chat.Room, error) {
	return chat.Room{}, nil
}
func (auditStubChatRepo) ListRooms(context.Context, chat.ListFilter) ([]chat.Room, error) {
	return nil, nil
}
func (auditStubChatRepo) SchoolSummary(context.Context, string) (chat.SchoolSummary, error) {
	return chat.SchoolSummary{SchoolID: "s1", TotalRooms: 1, LatestRevision: 2}, nil
}

func TestSummaryHandlerMapsRootCommunityErrorsCorrectly(t *testing.T) {
	t.Run("community.ErrForbidden returns 403 not 503", func(t *testing.T) {
		mux := http.NewServeMux()
		h := &httpapi.Handler{
			Authorizer: stubRealCommunityAuth{
				postsAuthErr: community.ErrForbidden,
				chatAuthErr:  community.ErrForbidden,
			},
			Posts: stubPostsSummary{},
			Chat:  auditStubChatRepo{},
		}
		h.Register(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/community/schools/s1/summary", nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d want 403 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("partial capability with community.ErrForbidden succeeds", func(t *testing.T) {
		mux := http.NewServeMux()
		h := &httpapi.Handler{
			Authorizer: stubRealCommunityAuth{
				postsAuthErr: nil,
				chatAuthErr:  community.ErrForbidden,
			},
			Posts: stubPostsSummary{},
			Chat:  auditStubChatRepo{},
		}
		h.Register(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/community/schools/s1/summary", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("Authenticate dependency outage returns 503 not 401", func(t *testing.T) {
		mux := http.NewServeMux()
		h := &httpapi.Handler{
			Authorizer: stubRealCommunityAuth{authErr: community.ErrUnavailable},
			Posts:      stubPostsSummary{},
			Chat:       auditStubChatRepo{},
		}
		h.Register(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/community/schools/s1/summary", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status=%d want 503 body=%s", rec.Code, rec.Body.String())
		}
	})
}
