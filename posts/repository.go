package posts

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

const TopicEntryEvent = "community.posts.event"

// SchoolSummary aggregates published posts count and latest revision for conditional ETag responses.
type SchoolSummary struct {
	SchoolID       string `json:"school_id"`
	TotalPosts     int64  `json:"total_posts"`
	LatestRevision int64  `json:"latest_revision"`
	Digest         int64  `json:"-"`
}

// SummaryReader is the narrow read-only interface required by the lightweight school summary endpoint.
type SummaryReader interface {
	SchoolSummary(ctx context.Context, schoolID string) (SchoolSummary, error)
}

type Entry struct {
	community.Object
	CreatedAt, UpdatedAt                  time.Time
	ParentID                              string
	Zone                                  sdk.Zone
	Channel                               sdk.Channel
	Title, Body                           string
	Tags, Images                          []string
	Anonymous                             bool
	Target                                *sdk.LinkedTarget
	Aid                                   *sdk.MutualAidInput
	LikeCount, CollectCount, CommentCount int
	Liked, Collected                      bool
	AttendanceTags                        []sdk.BoyaAttendanceTag
	CheckInAttachment, CheckOutAttachment BoyaAttachment
}

func (e Entry) Receipt() sdk.ContentReceipt {
	return sdk.ContentReceipt{Id: e.ID, Revision: e.Revision, State: e.State}
}

// TargetReferences includes the structured Boya link even if there is no card.
func (e Entry) TargetReferences() []sdk.LinkedTarget {
	var targets []sdk.LinkedTarget
	if e.Target != nil {
		targets = append(targets, *e.Target)
	}
	if e.Aid != nil && e.Aid.BoyaCourseId != nil {
		boya := sdk.LinkedTarget{Id: *e.Aid.BoyaCourseId, Kind: sdk.LinkedTargetKindBoyaCourse}
		if e.Target == nil || *e.Target != boya {
			targets = append(targets, boya)
		}
	}
	if e.Kind == community.BoyaMaterial {
		targets = append(targets, sdk.LinkedTarget{Id: e.ParentID, Kind: sdk.LinkedTargetKindBoyaCourse})
	}
	return targets
}

func EntryKind(id string) community.Kind {
	prefix, _, _ := strings.Cut(id, "-")
	switch prefix {
	case "p":
		return community.Post
	case "c":
		return community.Comment
	case "m":
		return community.BoyaMaterial
	}
	return ""
}

type PageFilter struct {
	School, ParentID, Q, Tag string
	Zone                     sdk.Zone
	Channel                  sdk.Channel
	Status                   sdk.MutualAidStatus
	Actor                    community.Principal
	Moderator                bool
	Before                   time.Time
	BeforeID                 string
	Limit                    int
}

type CourseFilter struct {
	School, Q, Category, Campus, College, Semester string
	StartsFrom, StartsBefore                       *time.Time
	BeforeStart                                    *time.Time
	BeforeID                                       string
	Limit                                          int
}

type Course struct {
	sdk.BoyaCourse
	Revision          int64
	AttendanceReports [][]sdk.BoyaAttendanceTag
}

type BoyaAttachment struct {
	QrPayload string
	Image     string
}

type BoyaWatermark struct {
	ExternalID string
	SyncedAt   time.Time
}

type Reaction string

const (
	Like    Reaction = "like"
	Collect Reaction = "collect"
)

type ReactionState struct {
	Liked     bool
	Collected bool
}

type RetiredMedia struct {
	ObjectID        string
	School          string
	Kind            community.Kind
	Revision        int64
	RetiredRevision int64
	RetiredImages   []string
}

type ClosureResult struct {
	AlreadyProcessed bool
	Retired          []RetiredMedia
}

type AuditFilter struct {
	Schools  []string
	ObjectID string
	Actor    string
	Action   string
	Result   string
	Since    *time.Time
	Until    *time.Time
	BeforeAt *time.Time
	BeforeID string
	Limit    int
}

type AuditPage struct {
	Records []Audit
	HasMore bool
}

type Audit struct {
	ID                               string
	Actor                            community.Principal
	School, ObjectID, Action, Result string
	Revision                         int64
	At                               time.Time
}

type Event struct {
	ID              string         `json:"id"`
	School          string         `json:"school"`
	ObjectID        string         `json:"object_id"`
	Action          string         `json:"action"`
	Kind            community.Kind `json:"kind"`
	Revision        int64          `json:"revision"`
	At              time.Time      `json:"at"`
	RetiredRevision int64          `json:"retired_revision"`
	RetiredImages   []string       `json:"retired_images"`
	Track           bool           `json:"track"`
	Notify          bool           `json:"notify"`
	Media           bool           `json:"media"`
}

type ReceiptKey struct {
	Actor       community.Principal
	School, Key string
}

type Repository interface {
	SummaryReader
	Transaction(context.Context, func(Tx) error) error
	SchoolRevision(ctx context.Context, schoolID string) (string, error)
	CommentsRevision(ctx context.Context, schoolID, postID string) (string, error)
	BoyaCoursesRevision(ctx context.Context, schoolID string) (string, error)
	PublishedBoyaCourseRevision(ctx context.Context, schoolID, courseID string) (string, error)
	BoyaMaterialsRevision(ctx context.Context, schoolID, courseID string) (string, error)
	RelayOutbox(ctx context.Context, limit int, deliver func(context.Context, Event) error) (int, error)
	PruneDeliveredOutbox(ctx context.Context, before time.Time, limit int) (int64, error)
	PruneExpiredReceipts(ctx context.Context, before time.Time, limit int) (int64, error)
	ReadAudit(ctx context.Context, filter AuditFilter) (AuditPage, error)
}

type Tx interface {
	Entry(community.Kind, string, string, bool) (Entry, error)
	ListEntries(community.Kind, PageFilter) ([]Entry, error)
	InsertEntry(Entry) error
	UpdateEntry(Entry) error
	AdjustComments(school, post string, delta int) error
	SetReaction(Entry, community.Principal, Reaction, bool) (count int, changed bool, err error)
	ReactionState(Entry, community.Principal) (liked, collected bool, err error)
	ViewerReactions(school string, postIDs []string, actor community.Principal) (map[string]ReactionState, error)
	CountActiveBoyaMaterialsByOwner(school, courseID string, owner community.Principal) (int64, error)
	CloseOwner(closureID string, owner, replacement community.Principal, at time.Time) (ClosureResult, error)

	Course(school, id string, lock bool) (Course, error)
	PublicCourse(school, id string) (Course, error)
	ListCourses(CourseFilter) ([]Course, error)
	UpsertCourse(Course) (result Course, changed bool, err error)
	BoyaWatermark(school string) (BoyaWatermark, error)
	AdjustCourse(school, id string, postDelta, imageDelta int) error

	LockReceipt(ReceiptKey) error
	Receipt(ReceiptKey) (digest string, result json.RawMessage, err error)
	SaveReceipt(ReceiptKey, string, json.RawMessage, time.Time) error
	Audit(Audit) error
	Enqueue(Event) error
}
