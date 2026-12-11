package community

import (
	"context"
	"net/http"
	"time"

	"github.com/StuHelper/stuhelper-community/sdk"
)

// Principal identifies an authenticated caller supplied by the host runtime.
type Principal struct {
	Issuer  string
	Subject string
}

const (
	Read     = "community.posts.read"
	Write    = "community.posts.write"
	Moderate = "moderation.manage"
)

type Kind string

const (
	Post         Kind = "community_post"
	Comment      Kind = "community_comment"
	BoyaMaterial Kind = "boya_material"
	BoyaCourse   Kind = "boya_course"
)

// Authorizer checks current school admission or current moderation scope.
type Authorizer interface {
	Authenticate(r *http.Request) (Principal, error)
	Authorize(ctx context.Context, principal Principal, action string, schoolID string) error
}

type ProfilePort interface {
	PublicAuthor(context.Context, Principal) (displayName string, err error)
}

// AuthorProfile describes a resolved author for community rendering without failing whole pages
// when an account is closed or has not set a public nickname yet.
type AuthorProfile struct {
	DisplayName string
	Closed      bool
	Missing     bool
}

// BatchProfilePort is an optional host optimization that resolves multiple non-anonymous authors
// in one call and distinguishes closed/missing profiles from transient dependency outages.
type BatchProfilePort interface {
	PublicAuthors(context.Context, []Principal) (map[Principal]AuthorProfile, error)
}

// MediaDeliveryPort streams an authorized community image reference directly with private, no-cache
// ETag semantics and streaming write deadlines, bypassing resource.download guard accounting.
type MediaDeliveryPort interface {
	ServeCommunityMedia(w http.ResponseWriter, r *http.Request, actor Principal, refID string) error
}

// ActorLimiter enforces per-authenticated-actor rate limits (e.g. write, qr_decode, media).
type ActorLimiter interface {
	Allow(actor Principal, action string) bool
}

// Object contains trusted facts for media and moderation. It is never an HTTP DTO.
type Object struct {
	ID, School    string
	Kind          Kind
	Owner         Principal
	Revision      int64
	MediaRevision int64
	State         sdk.State
}

type ReferencePort interface {
	Visible(context.Context, Principal, string, sdk.LinkedTarget) (bool, error)
}

type MediaPort interface {
	ValidateImages(context.Context, Object, []string) error
	ReadImages(context.Context, Principal, Object, []string) ([]string, error)
	SyncImages(context.Context, MediaChange) error
}

type MediaChange struct {
	EventID         string
	Current         Object
	Images          []string
	RetiredRevision int64
	RetiredImages   []string
}

type ModerationPort interface {
	Check(ctx context.Context, school, kind, title, body string) (mode string, err error)
	Track(ctx context.Context, eventID string, object Object) error
	Report(context.Context, Principal, string, Object, sdk.ReportInput) (sdk.ReportReceipt, error)
}

type Decision struct {
	ID, ObjectID, Action string
	Revision             int64
}

type ReplyPresentation struct {
	PostID    string `json:"post_id"`
	CommentID string `json:"comment_id"`
}

type ReplyNotice struct {
	EventID, PostID string
	Revision        int64
	At              time.Time
	Recipient       Principal `json:"-"`
	Presentation    ReplyPresentation
}

type NotificationPort interface {
	NotifyReply(context.Context, ReplyNotice) error
}

const MaxBoyaQRImageBytes = 2 << 20

type QrDecodePort interface {
	DecodeQRCode(ctx context.Context, image []byte, contentType string) (payload string, matched bool, err error)
}

// Limits holds dynamic policy thresholds for community posts and Boya materials.
// Zero values fall back to safe defaults defined in DefaultLimits().
type Limits struct {
	MaxPostTitleRunes                int
	MaxPostBodyRunes                 int
	MaxPostTags                      int
	MaxPostImages                    int
	MaxCommentBodyRunes              int
	MaxBoyaMaterialBody              int
	MaxBoyaMaterialTags              int
	MaxBoyaMaterialsPerUserPerCourse int
	DefaultPageLimit                 int
	MaxPageLimit                     int
	MaxBoyaQRImageBytes              int
}

// DefaultLimits returns baseline seed values used when no dynamic policy override is configured.
func DefaultLimits() Limits {
	return Limits{
		MaxPostTitleRunes:                120,
		MaxPostBodyRunes:                 8000,
		MaxPostTags:                      4,
		MaxPostImages:                    9,
		MaxCommentBodyRunes:              4000,
		MaxBoyaMaterialBody:              8000,
		MaxBoyaMaterialTags:              4,
		MaxBoyaMaterialsPerUserPerCourse: 5,
		DefaultPageLimit:                 20,
		MaxPageLimit:                     100,
		MaxBoyaQRImageBytes:              MaxBoyaQRImageBytes,
	}
}

// PolicyPort resolves dynamic per-school community limits backed by the platform policy center.
type PolicyPort interface {
	Limits(ctx context.Context, schoolID string) (Limits, error)
}

type HostPorts struct {
	Authorizer    Authorizer
	Profiles      ProfilePort
	Media         MediaPort
	MediaDelivery MediaDeliveryPort
	Moderation    ModerationPort
	References    ReferencePort
	Notifications NotificationPort
	QrDecoder     QrDecodePort
	Policies      PolicyPort
	Limiter       ActorLimiter
}

func (p HostPorts) Validate() error {
	if p.Authorizer == nil || p.Profiles == nil || p.Media == nil || p.Moderation == nil || p.References == nil {
		return ErrInvalidConfig
	}
	return nil
}
