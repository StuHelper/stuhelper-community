// Package httpapi mounts HTTP handlers for stuhelper-community with live
// authorization before conditional ETag evaluation and L3 singleflight caching.
package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/chat"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-platform/cache"
	"github.com/StuHelper/stuhelper-platform/transport"
)

var (
	ErrUnauthenticated = community.ErrUnauthenticated
	ErrForbidden       = community.ErrForbidden
)

// SchoolOverview aggregates per-school community counts for conditional read endpoints.
// Fields are populated strictly according to the caller's authorized capabilities.
type SchoolOverview struct {
	SchoolID    string `json:"school_id"`
	TotalPosts  *int64 `json:"total_posts,omitempty"`
	TotalRooms  *int64 `json:"total_rooms,omitempty"`
	RevisionTag string `json:"revision_tag"`
}

// Handler serves community endpoints backed by L3 ReadThroughCache[string, transport.EncodedPayload]
// and RespondConditionalBytes so concurrent cold reads coalesce and 304 responses do zero serialization.
type Handler struct {
	Authorizer community.Authorizer
	Posts      posts.SummaryReader
	Chat       chat.Repository
	CacheTTL   time.Duration
	CacheSize  int
	Now        func() time.Time

	once  sync.Once
	cache *cache.ReadThroughCache[string, transport.EncodedPayload]
}

func (h *Handler) summaryCache() *cache.ReadThroughCache[string, transport.EncodedPayload] {
	h.once.Do(func() {
		ttl := h.CacheTTL
		if ttl <= 0 {
			ttl = 15 * time.Second
		}
		size := h.CacheSize
		if size <= 0 {
			size = 256
		}
		h.cache = cache.New[string, transport.EncodedPayload](size, ttl, h.Now)
	})
	return h.cache
}

// InvalidateSchool drops all capability-scoped cached summaries for schoolID after writes.
func (h *Handler) InvalidateSchool(schoolID string) {
	prefix := schoolID + ":"
	h.summaryCache().InvalidateFunc(func(key string) bool {
		return strings.HasPrefix(key, prefix)
	})
}

type mutateObserver interface {
	SetOnMutate(func(schoolID string))
}

type schoolRevisionReader interface {
	SchoolRevision(ctx context.Context, schoolID string) (string, error)
}

// Register mounts community HTTP routes on mux and binds repository post-commit cache invalidation.
func (h *Handler) Register(mux *http.ServeMux) {
	if obs, ok := h.Posts.(mutateObserver); ok {
		obs.SetOnMutate(h.InvalidateSchool)
	}
	if obs, ok := h.Chat.(mutateObserver); ok {
		obs.SetOnMutate(h.InvalidateSchool)
	}
	mux.HandleFunc("GET /api/v1/community/schools/{school_id}/summary", h.handleSchoolSummary)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	transport.WriteProblem(w, r, transport.ProblemDetails{
		Status: status,
		Code:   code,
		Detail: detail,
	})
}

func classifyAuthError(err error) (int, string, string) {
	if errors.Is(err, ErrForbidden) {
		return http.StatusForbidden, "forbidden", "access denied"
	}
	if errors.Is(err, ErrUnauthenticated) {
		return http.StatusUnauthorized, "unauthenticated", "authentication required"
	}
	return http.StatusServiceUnavailable, "module_unavailable", "authorization check unavailable"
}

func (h *Handler) handleSchoolSummary(w http.ResponseWriter, r *http.Request) {
	schoolID := strings.TrimSpace(r.PathValue("school_id"))
	if schoolID == "" {
		writeError(w, r, http.StatusBadRequest, "invalid_input", "school_id is required")
		return
	}
	if h.Authorizer == nil || h.Posts == nil || h.Chat == nil {
		writeError(w, r, http.StatusServiceUnavailable, "module_unavailable", "community handler is not configured")
		return
	}

	// Live authentication and per-capability school authorization MUST run before any cache or ETag check.
	principal, err := h.Authorizer.Authenticate(r)
	if err != nil {
		status, code, detail := classifyAuthError(err)
		writeError(w, r, status, code, detail)
		return
	}
	if principal.Issuer == "" || principal.Subject == "" {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	postsErr := h.Authorizer.Authorize(r.Context(), principal, "community.posts.read", schoolID)
	if postsErr != nil && !errors.Is(postsErr, ErrForbidden) {
		status, code, detail := classifyAuthError(postsErr)
		writeError(w, r, status, code, detail)
		return
	}
	chatErr := h.Authorizer.Authorize(r.Context(), principal, "community.chat.read", schoolID)
	if chatErr != nil && !errors.Is(chatErr, ErrForbidden) {
		status, code, detail := classifyAuthError(chatErr)
		writeError(w, r, status, code, detail)
		return
	}
	canReadPosts := postsErr == nil
	canReadChat := chatErr == nil
	if !canReadPosts && !canReadChat {
		writeError(w, r, http.StatusForbidden, "forbidden", "access denied")
		return
	}

	scope := "posts+chat"
	if canReadPosts && !canReadChat {
		scope = "posts"
	} else if !canReadPosts && canReadChat {
		scope = "chat"
	}
	cacheKey := schoolID + ":" + scope
	var stampParts []string
	if canReadPosts {
		if sr, ok := h.Posts.(schoolRevisionReader); ok {
			rev, err := sr.SchoolRevision(r.Context(), schoolID)
			if err != nil {
				writeError(w, r, http.StatusServiceUnavailable, "module_unavailable", "failed to load community summary")
				return
			}
			stampParts = append(stampParts, "p="+rev)
		}
	}
	if canReadChat {
		if sr, ok := h.Chat.(schoolRevisionReader); ok {
			rev, err := sr.SchoolRevision(r.Context(), schoolID)
			if err != nil {
				writeError(w, r, http.StatusServiceUnavailable, "module_unavailable", "failed to load community summary")
				return
			}
			stampParts = append(stampParts, "c="+rev)
		}
	}
	if len(stampParts) > 0 {
		cacheKey += ":" + strings.Join(stampParts, ":")
	}

	payload, err := h.summaryCache().Get(r.Context(), cacheKey, func(ctx context.Context) (transport.EncodedPayload, error) {
		overview := SchoolOverview{SchoolID: schoolID}
		var revParts []string
		if canReadPosts {
			pSum, err := h.Posts.SchoolSummary(ctx, schoolID)
			if err != nil {
				return transport.EncodedPayload{}, err
			}
			n := pSum.TotalPosts
			overview.TotalPosts = &n
			revParts = append(revParts, fmt.Sprintf("p%d-%d", pSum.TotalPosts, pSum.LatestRevision))
		}
		if canReadChat {
			cSum, err := h.Chat.SchoolSummary(ctx, schoolID)
			if err != nil {
				return transport.EncodedPayload{}, err
			}
			n := cSum.TotalRooms
			overview.TotalRooms = &n
			revParts = append(revParts, fmt.Sprintf("c%d-%d", cSum.TotalRooms, cSum.LatestRevision))
		}
		rev := scope + ":" + strings.Join(revParts, ":")
		overview.RevisionTag = rev
		return transport.EncodeJSONPayload(rev, overview)
	})
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "module_unavailable", "failed to load community summary")
		return
	}

	transport.RespondConditionalBytes(w, r, "community/summary/"+cacheKey, false, payload)
}
