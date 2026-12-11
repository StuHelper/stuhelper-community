package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/StuHelper/stuhelper-platform/transport"
)

const Prefix = "/api/v1/community"

type actorKey struct{}
type apiHandler struct{ service *posts.Service }

var _ sdk.ServerInterface = (*apiHandler)(nil)

// New returns the OpenAPI-generated HTTP handler for community posts, comments,
// mutual aid, Boya courses, and Boya attendance materials.
func New(service *posts.Service, auth community.Authorizer) http.Handler {
	router := sdk.HandlerWithOptions(&apiHandler{service: service}, sdk.StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
			writeCommunityProblem(w, r, community.ErrInput)
		},
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if service == nil || auth == nil {
			writeCommunityProblem(w, r, community.ErrUnavailable)
			return
		}
		actor, err := auth.Authenticate(r)
		if err != nil {
			writeCommunityProblem(w, r, err)
			return
		}
		if actor.Issuer == "" || actor.Subject == "" {
			writeCommunityProblem(w, r, community.ErrUnauthenticated)
			return
		}
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey{}, actor)))
	})
}

func actor(r *http.Request) community.Principal {
	p, _ := r.Context().Value(actorKey{}).(community.Principal)
	return p
}

func requestJSON(w http.ResponseWriter, r *http.Request) (io.Reader, bool) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		writeCommunityProblem(w, r, community.ErrInput)
		return nil, false
	}
	return http.MaxBytesReader(w, r.Body, 128<<10), true
}

func parseJSON[T any](w http.ResponseWriter, r *http.Request) (out T, ok bool) {
	body, ok := requestJSON(w, r)
	if !ok {
		return out, false
	}
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		writeCommunityProblem(w, r, community.ErrInput)
		return out, false
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeCommunityProblem(w, r, community.ErrInput)
		return out, false
	}
	return out, true
}

func writeCommunityProblem(w http.ResponseWriter, r *http.Request, err error) {
	status, code := http.StatusServiceUnavailable, "community_unavailable"
	switch {
	case errors.Is(err, community.ErrInput):
		status, code = http.StatusBadRequest, "community_invalid_input"
	case errors.Is(err, community.ErrBlocked):
		status, code = http.StatusBadRequest, "community_content_blocked"
	case errors.Is(err, community.ErrUnauthenticated):
		status, code = http.StatusUnauthorized, "community_unauthenticated"
	case errors.Is(err, community.ErrForbidden):
		status, code = http.StatusForbidden, "community_forbidden"
	case errors.Is(err, community.ErrNotFound):
		status, code = http.StatusNotFound, "community_not_found"
	case errors.Is(err, community.ErrConflict):
		status, code = http.StatusConflict, "community_conflict"
	case errors.Is(err, community.ErrRateLimited):
		status, code = http.StatusTooManyRequests, "community_rate_limited"
	}
	transport.WriteProblem(w, r, transport.ProblemDetails{
		Status: status,
		Code:   code,
	})
}

func sendJSON[T any](w http.ResponseWriter, r *http.Request, status int, out T, err error) {
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

func actorScope(r *http.Request, act community.Principal) string {
	return r.URL.Path + "\x00" + act.Issuer + "\x00" + act.Subject + "\x00" + r.URL.RawQuery
}

func (h *apiHandler) ListPosts(w http.ResponseWriter, r *http.Request, p sdk.ListPostsParams) {
	act := actor(r)
	payload, err := h.service.ListPostsEncoded(r.Context(), act, p)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	transport.RespondConditionalBytes(w, r, actorScope(r, act), false, payload)
}

func (h *apiHandler) CreatePost(w http.ResponseWriter, r *http.Request, p sdk.CreatePostParams) {
	in, ok := parseJSON[sdk.CreatePost](w, r)
	if !ok {
		return
	}
	out, err := h.service.CreatePost(r.Context(), actor(r), p.SchoolId, p.IdempotencyKey, in)
	sendJSON(w, r, http.StatusCreated, out, err)
}

func (h *apiHandler) GetPost(w http.ResponseWriter, r *http.Request, id string, p sdk.GetPostParams) {
	act := actor(r)
	payload, err := h.service.GetPostEncoded(r.Context(), act, p.SchoolId, id)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	transport.RespondConditionalBytes(w, r, actorScope(r, act), false, payload)
}

func (h *apiHandler) UpdatePost(w http.ResponseWriter, r *http.Request, id string, p sdk.UpdatePostParams) {
	in, ok := parseJSON[sdk.UpdatePost](w, r)
	if !ok {
		return
	}
	out, err := h.service.UpdatePost(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, in)
	sendJSON(w, r, http.StatusOK, out, err)
}

func (h *apiHandler) DeletePost(w http.ResponseWriter, r *http.Request, id string, p sdk.DeletePostParams) {
	sendJSON(w, r, http.StatusNoContent, struct{}{}, h.service.DeletePost(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, p.Revision))
}

func (h *apiHandler) ListComments(w http.ResponseWriter, r *http.Request, id string, p sdk.ListCommentsParams) {
	act := actor(r)
	payload, err := h.service.ListCommentsEncoded(r.Context(), act, id, p)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	transport.RespondConditionalBytes(w, r, actorScope(r, act), false, payload)
}

func (h *apiHandler) CreateComment(w http.ResponseWriter, r *http.Request, id string, p sdk.CreateCommentParams) {
	in, ok := parseJSON[sdk.CreateComment](w, r)
	if !ok {
		return
	}
	out, err := h.service.CreateComment(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, in)
	sendJSON(w, r, http.StatusCreated, out, err)
}

func (h *apiHandler) DeleteComment(w http.ResponseWriter, r *http.Request, id string, p sdk.DeleteCommentParams) {
	sendJSON(w, r, http.StatusNoContent, struct{}{}, h.service.DeleteComment(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, p.Revision))
}

func (h *apiHandler) reaction(w http.ResponseWriter, r *http.Request, school, id, key string, kind posts.Reaction, active bool) {
	out, err := h.service.SetReaction(r.Context(), actor(r), school, id, key, kind, active)
	sendJSON(w, r, http.StatusOK, out, err)
}

func (h *apiHandler) PutPostLike(w http.ResponseWriter, r *http.Request, id string, p sdk.PutPostLikeParams) {
	h.reaction(w, r, p.SchoolId, id, p.IdempotencyKey, posts.Like, true)
}

func (h *apiHandler) DeletePostLike(w http.ResponseWriter, r *http.Request, id string, p sdk.DeletePostLikeParams) {
	h.reaction(w, r, p.SchoolId, id, p.IdempotencyKey, posts.Like, false)
}

func (h *apiHandler) PutPostCollect(w http.ResponseWriter, r *http.Request, id string, p sdk.PutPostCollectParams) {
	h.reaction(w, r, p.SchoolId, id, p.IdempotencyKey, posts.Collect, true)
}

func (h *apiHandler) DeletePostCollect(w http.ResponseWriter, r *http.Request, id string, p sdk.DeletePostCollectParams) {
	h.reaction(w, r, p.SchoolId, id, p.IdempotencyKey, posts.Collect, false)
}

func (h *apiHandler) report(w http.ResponseWriter, r *http.Request, school, id, key string, kind community.Kind) {
	in, ok := parseJSON[sdk.ReportInput](w, r)
	if !ok {
		return
	}
	out, err := h.service.Report(r.Context(), actor(r), school, id, key, kind, in)
	sendJSON(w, r, http.StatusCreated, out, err)
}

func (h *apiHandler) ReportPost(w http.ResponseWriter, r *http.Request, id string, p sdk.ReportPostParams) {
	h.report(w, r, p.SchoolId, id, p.IdempotencyKey, community.Post)
}

func (h *apiHandler) ReportComment(w http.ResponseWriter, r *http.Request, id string, p sdk.ReportCommentParams) {
	h.report(w, r, p.SchoolId, id, p.IdempotencyKey, community.Comment)
}

func (h *apiHandler) ReportBoyaMaterial(w http.ResponseWriter, r *http.Request, id string, p sdk.ReportBoyaMaterialParams) {
	h.report(w, r, p.SchoolId, id, p.IdempotencyKey, community.BoyaMaterial)
}

func (h *apiHandler) DecodeBoyaQrCode(w http.ResponseWriter, r *http.Request, p sdk.DecodeBoyaQrCodeParams) {
	act := actor(r)
	if err := h.service.AuthorizeWrite(r.Context(), act, p.SchoolId); err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	if err := h.service.AllowActor(act, "qr_decode"); err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	switch kind {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "application/octet-stream":
	default:
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	maxBytes, err := h.service.MaxBoyaQRImageBytes(r.Context(), p.SchoolId)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	image, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(maxBytes)+1))
	if err != nil || len(image) == 0 || len(image) > maxBytes {
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	out, err := h.service.DecodeBoyaQRCode(r.Context(), act, p.SchoolId, image, kind)
	sendJSON(w, r, http.StatusOK, out, err)
}

func (h *apiHandler) ListBoyaCourses(w http.ResponseWriter, r *http.Request, p sdk.ListBoyaCoursesParams) {
	act := actor(r)
	if err := h.service.AuthorizeRead(r.Context(), act, p.SchoolId); err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	if err := h.service.ValidateBoyaCoursesParams(r.Context(), p); err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	rev, err := h.service.BoyaCoursesRevision(r.Context(), p.SchoolId)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	scope := r.URL.Path + "\x00" + p.SchoolId + "\x00" + r.URL.RawQuery
	if err := transport.RespondConditionalRevision(w, r, scope, rev, false, func() (any, error) {
		return h.service.ListBoyaCourses(r.Context(), act, p)
	}); err != nil {
		writeCommunityProblem(w, r, err)
	}
}

func (h *apiHandler) GetBoyaCourse(w http.ResponseWriter, r *http.Request, id string, p sdk.GetBoyaCourseParams) {
	act := actor(r)
	if err := h.service.AuthorizeRead(r.Context(), act, p.SchoolId); err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	rev, err := h.service.PublishedBoyaCourseRevision(r.Context(), p.SchoolId, id)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	scope := r.URL.Path + "\x00" + p.SchoolId + "\x00" + id
	if err := transport.RespondConditionalRevision(w, r, scope, rev, false, func() (any, error) {
		return h.service.GetBoyaCourse(r.Context(), act, p.SchoolId, id)
	}); err != nil {
		writeCommunityProblem(w, r, err)
	}
}

func (h *apiHandler) ListBoyaMaterials(w http.ResponseWriter, r *http.Request, id string, p sdk.ListBoyaMaterialsParams) {
	act := actor(r)
	payload, err := h.service.ListBoyaMaterialsEncoded(r.Context(), act, id, p)
	if err != nil {
		writeCommunityProblem(w, r, err)
		return
	}
	transport.RespondConditionalBytes(w, r, actorScope(r, act), false, payload)
}

func (h *apiHandler) CreateBoyaMaterial(w http.ResponseWriter, r *http.Request, id string, p sdk.CreateBoyaMaterialParams) {
	source, ok := requestJSON(w, r)
	if !ok {
		return
	}
	type strictAttendanceTag struct {
		Method      sdk.BoyaAttendanceMethod `json:"method"`
		Stages      json.RawMessage          `json:"stages"`
		HasLocation json.RawMessage          `json:"has_location"`
	}
	var body struct {
		Anonymous          *bool                 `json:"anonymous"`
		AttendanceTags     []strictAttendanceTag `json:"attendance_tags"`
		CheckInAttachment  json.RawMessage       `json:"check_in_attachment"`
		CheckOutAttachment json.RawMessage       `json:"check_out_attachment"`
		Description        *string               `json:"description"`
		Tags               *[]string             `json:"tags"`
		Title              *string               `json:"title"`
	}
	dec := json.NewDecoder(source)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	in := sdk.CreateBoyaMaterial{
		Anonymous:      body.Anonymous,
		Description:    body.Description,
		Tags:           body.Tags,
		Title:          body.Title,
		AttendanceTags: make([]sdk.BoyaAttendanceTag, 0, len(body.AttendanceTags)),
	}
	for _, decoded := range body.AttendanceTags {
		tag := sdk.BoyaAttendanceTag{Method: decoded.Method}
		stagesRaw := bytes.TrimSpace(decoded.Stages)
		if len(stagesRaw) > 0 {
			if stagesRaw[0] != '[' || json.Unmarshal(stagesRaw, &tag.Stages) != nil ||
				(len(tag.Stages) == 2 && tag.Stages[0] == tag.Stages[1]) {
				writeCommunityProblem(w, r, community.ErrInput)
				return
			}
		}
		locRaw := bytes.TrimSpace(decoded.HasLocation)
		if len(locRaw) > 0 {
			switch string(locRaw) {
			case "true":
				tag.HasLocation = new(true)
			case "false":
				tag.HasLocation = new(false)
			default:
				writeCommunityProblem(w, r, community.ErrInput)
				return
			}
		}
		in.AttendanceTags = append(in.AttendanceTags, tag)
	}
	checkIn, validIn := decodeBoyaAttachment(body.CheckInAttachment)
	checkOut, validOut := decodeBoyaAttachment(body.CheckOutAttachment)
	if !validIn || !validOut {
		writeCommunityProblem(w, r, community.ErrInput)
		return
	}
	in.CheckInAttachment, in.CheckOutAttachment = checkIn, checkOut
	out, err := h.service.CreateBoyaMaterial(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, in)
	sendJSON(w, r, http.StatusCreated, out, err)
}

func decodeBoyaAttachment(raw json.RawMessage) (*sdk.BoyaQrAttachment, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, true
	}
	if trimmed[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(trimmed, &fields) != nil || len(fields) != 1 {
		return nil, false
	}
	for key, field := range fields {
		fTrim := bytes.TrimSpace(field)
		if len(fTrim) == 0 || fTrim[0] != '"' || !utf8.Valid(fTrim) {
			return nil, false
		}
		var text string
		if json.Unmarshal(fTrim, &text) != nil {
			return nil, false
		}
		// Reject lone UTF-16 surrogates (e.g. \ud800) that encoding/json silently replaces with U+FFFD.
		if strings.ContainsRune(text, utf8.RuneError) && !bytes.Contains(fTrim, []byte("\ufffd")) {
			return nil, false
		}
		switch key {
		case "qr_payload":
			return &sdk.BoyaQrAttachment{QrPayload: &text}, true
		case "image":
			return &sdk.BoyaQrAttachment{Image: &text}, true
		}
	}
	return nil, false
}

func (h *apiHandler) DeleteBoyaMaterial(w http.ResponseWriter, r *http.Request, id string, p sdk.DeleteBoyaMaterialParams) {
	sendJSON(w, r, http.StatusNoContent, struct{}{}, h.service.DeleteBoyaMaterial(r.Context(), actor(r), p.SchoolId, id, p.IdempotencyKey, p.Revision))
}

func (h *apiHandler) GetAdminEntry(w http.ResponseWriter, r *http.Request, id string) {
	out, err := h.service.GetAdminEntry(r.Context(), actor(r), id)
	sendJSON(w, r, http.StatusOK, out, err)
}

func (h *apiHandler) GetCommunityMedia(w http.ResponseWriter, r *http.Request, refId string) {
	if err := h.service.ServeCommunityMedia(w, r, actor(r), refId); err != nil {
		writeCommunityProblem(w, r, err)
	}
}
