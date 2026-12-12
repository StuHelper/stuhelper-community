package posts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

type Service struct {
	*BoyaSynchronizer
	host community.HostPorts
}

func New(repo Repository, host community.HostPorts) (*Service, error) {
	syncer, err := NewBoyaSynchronizer(repo, host.BoyaImageOrigins)
	if err != nil {
		return nil, err
	}
	if err := host.Validate(); err != nil {
		return nil, err
	}
	return &Service{BoyaSynchronizer: syncer, host: host}, nil
}

// Repo returns the underlying persistence repository for summary/cleanup wiring.
func (s *Service) Repo() Repository {
	if s == nil || s.BoyaSynchronizer == nil {
		return nil
	}
	return s.repo
}

func (s *Service) limits(ctx context.Context, school string) (community.Limits, error) {
	base := community.DefaultLimits()
	if s.host.Policies == nil {
		return base, nil
	}
	configured, err := s.host.Policies.Limits(ctx, school)
	if err != nil {
		return community.Limits{}, community.ErrUnavailable
	}
	if configured.MaxPostTitleRunes > 0 {
		base.MaxPostTitleRunes = configured.MaxPostTitleRunes
	}
	if configured.MaxPostBodyRunes > 0 {
		base.MaxPostBodyRunes = configured.MaxPostBodyRunes
	}
	if configured.MaxPostTags > 0 {
		base.MaxPostTags = configured.MaxPostTags
	}
	if configured.MaxPostImages > 0 {
		base.MaxPostImages = configured.MaxPostImages
	}
	if configured.MaxCommentBodyRunes > 0 {
		base.MaxCommentBodyRunes = configured.MaxCommentBodyRunes
	}
	if configured.MaxBoyaMaterialBody > 0 {
		base.MaxBoyaMaterialBody = configured.MaxBoyaMaterialBody
	}
	if configured.MaxBoyaMaterialTags > 0 {
		base.MaxBoyaMaterialTags = configured.MaxBoyaMaterialTags
	}
	if configured.DefaultPageLimit > 0 {
		base.DefaultPageLimit = configured.DefaultPageLimit
	}
	if configured.MaxPageLimit > 0 {
		base.MaxPageLimit = configured.MaxPageLimit
	}
	if configured.MaxBoyaQRImageBytes > 0 {
		base.MaxBoyaQRImageBytes = configured.MaxBoyaQRImageBytes
	}
	return base, nil
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
var keyPattern = regexp.MustCompile(`^[!-~]{1,128}$`)

func validID(s string) bool { return idPattern.MatchString(s) }

func validText(s string, min, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max || utf8.RuneCountInString(strings.TrimSpace(s)) < min {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func value[T any](v *T) (out T) {
	if v != nil {
		out = *v
	}
	return out
}

func listOrEmpty[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

func validList[T comparable](items []T, limit int, check func(T) bool) bool {
	if len(items) > limit {
		return false
	}
	seen := make(map[T]bool, len(items))
	for _, item := range items {
		if !check(item) || seen[item] {
			return false
		}
		seen[item] = true
	}
	return true
}

func token(prefix string) string {
	var seed [16]byte
	_, _ = rand.Read(seed[:])
	return prefix + "-" + hex.EncodeToString(seed[:])
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func (s *Service) authorize(ctx context.Context, actor community.Principal, school, action string) error {
	if actor.Subject == "" || actor.Issuer == "" {
		return community.ErrUnauthenticated
	}
	if !validID(school) {
		return community.ErrInput
	}
	return s.host.Authorizer.Authorize(ctx, actor, action, school)
}

func (s *Service) moderator(ctx context.Context, actor community.Principal, school string) (bool, error) {
	err := s.authorize(ctx, actor, school, community.Moderate)
	if errors.Is(err, community.ErrForbidden) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) canView(ctx context.Context, actor community.Principal, e Entry) (bool, error) {
	switch e.State {
	case sdk.StatePublished:
		return true, nil
	case sdk.StatePendingReview:
		if actor == e.Owner {
			return true, nil
		}
		return s.moderator(ctx, actor, e.School)
	}
	return false, nil
}

func loadBoyaVisibility(tx Tx, e *Entry) error {
	if e.ParentID == "" {
		return nil
	}
	_, err := publishedCourse(tx, e.School, e.ParentID)
	if errors.Is(err, community.ErrNotFound) {
		e.TargetUnavailable = true
		return nil
	}
	return err
}

func (s *Service) targetVisible(ctx context.Context, tx Tx, actor community.Principal, school string, ref sdk.LinkedTarget) (bool, error) {
	if ref.Kind == sdk.LinkedTargetKindBoyaCourse {
		course, err := tx.Course(school, ref.Id, false)
		if errors.Is(err, community.ErrNotFound) {
			return false, nil
		}
		return course.State == sdk.BoyaCourseStatePublished, err
	}
	visible, err := s.host.References.VisibleTargets(ctx, actor, school, []sdk.LinkedTarget{ref})
	return visible[ref], err
}

func (s *Service) targetsVisible(ctx context.Context, tx Tx, actor community.Principal, e Entry) (bool, error) {
	for _, ref := range e.TargetReferences() {
		ok, err := s.targetVisible(ctx, tx, actor, e.School, ref)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func (s *Service) publishedParent(ctx context.Context, tx Tx, actor community.Principal, school, id string, lock bool) (Entry, error) {
	row, err := tx.Entry(community.Post, school, id, lock)
	if err != nil {
		return row, err
	}
	if row.State != sdk.StatePublished {
		return row, community.ErrNotFound
	}
	visible, err := s.targetsVisible(ctx, tx, actor, row)
	if err == nil && !visible {
		err = community.ErrNotFound
	}
	return row, err
}

func (s *Service) mutationState(ctx context.Context, e Entry) (sdk.State, error) {
	text := []string{e.Body}
	text = append(text, e.Tags...)
	if e.Aid != nil {
		text = append(text, value(e.Aid.Campus), value(e.Aid.Location), value(e.Aid.RewardText), value(e.Aid.ContactHint))
	}
	mode, err := s.host.Moderation.Check(ctx, e.School, string(e.Kind), e.Title, strings.Join(text, "\n"))
	if err != nil {
		return "", err
	}
	switch mode {
	case "blocked":
		return "", community.ErrBlocked
	case "pending", "review":
		return sdk.StatePendingReview, nil
	case "published":
		return sdk.StatePublished, nil
	default:
		return "", community.ErrUnavailable
	}
}

func digest(input any) (string, error) {
	b, err := json.Marshal(input)
	if err != nil {
		return "", community.ErrInput
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func mutate[T any](ctx context.Context, s *Service, key ReceiptKey, action, id string, input any, apply func(Tx) (T, error)) (T, error) {
	var out T
	if !keyPattern.MatchString(key.Key) {
		return out, community.ErrInput
	}
	hash, err := digest(struct {
		Action, ID string
		Input      any
	}{action, id, input})
	if err != nil {
		return out, err
	}
	err = s.repo.Transaction(ctx, func(tx Tx) error {
		if err := tx.RequireOpenOwner(key.Actor); err != nil {
			return err
		}
		if err := tx.LockReceipt(key); err != nil {
			return err
		}
		saved, payload, err := tx.Receipt(key)
		switch {
		case err == nil:
			if saved != hash {
				return community.ErrConflict
			}
			if err := json.Unmarshal(payload, &out); err != nil {
				return community.ErrUnavailable
			}
			return nil
		case !errors.Is(err, community.ErrNotFound):
			return err
		}
		out, err = apply(tx)
		if err != nil {
			return err
		}
		response, err := json.Marshal(out)
		if err != nil {
			return community.ErrUnavailable
		}
		return tx.SaveReceipt(key, hash, response, now())
	})
	return out, err
}

func writeKey(actor community.Principal, school, key string) ReceiptKey {
	return ReceiptKey{Actor: actor, School: school, Key: key}
}

func record(tx Tx, actor community.Principal, e Entry, action string, retired Entry, notify bool) error {
	event := Event{
		ID: token("e"), School: e.School, ObjectID: e.ID, Kind: e.Kind, Action: action, Revision: e.Revision, At: now(),
		Track:  e.State == sdk.StatePendingReview && (action == "created" || action == "updated"),
		Notify: notify, Media: len(e.Images) > 0 && (e.State == sdk.StatePublished || e.State == sdk.StatePendingReview),
		RetiredImages: retired.Images, RetiredRevision: retired.MediaRevision,
	}
	if err := tx.Audit(Audit{ID: event.ID, Actor: actor, School: e.School, ObjectID: e.ID, Action: action, Result: "success", Revision: e.Revision, At: event.At}); err != nil {
		return err
	}
	return tx.Enqueue(event)
}

func publicContribution(e Entry) (postCount, imageCount, commentCount int) {
	if e.State != sdk.StatePublished || e.ParentID == "" {
		return
	}
	switch e.Kind {
	case community.Post:
		return 1, 0, 0
	case community.BoyaMaterial:
		return 0, len(e.Images), 0
	case community.Comment:
		return 0, 0, 1
	}
	return
}

func applyCounts(tx Tx, old, current Entry) error {
	oldPosts, oldImages, oldComments := publicContribution(old)
	posts, images, comments := publicContribution(current)
	if current.Kind == community.Comment {
		if comments != oldComments {
			return tx.AdjustComments(current.School, current.ParentID, comments-oldComments)
		}
		return nil
	}
	if old.ParentID == current.ParentID {
		if posts == oldPosts && images == oldImages {
			return nil
		}
		return tx.AdjustCourse(current.School, current.ParentID, posts-oldPosts, images-oldImages)
	}
	if oldPosts != 0 || oldImages != 0 {
		if err := tx.AdjustCourse(old.School, old.ParentID, -oldPosts, -oldImages); err != nil {
			return err
		}
	}
	if posts != 0 || images != 0 {
		return tx.AdjustCourse(current.School, current.ParentID, posts, images)
	}
	return nil
}

func (s *Service) seedEntry(ctx context.Context, tx Tx, base Entry) (sdk.ContentReceipt, error) {
	var out sdk.ContentReceipt
	visible, err := s.targetsVisible(ctx, tx, base.Owner, base)
	if err != nil {
		return out, err
	}
	if !visible {
		return out, community.ErrNotFound
	}
	base.State, err = s.mutationState(ctx, base)
	if err != nil {
		return out, err
	}
	if len(base.Images) > 0 {
		if err := s.host.Media.ValidateImages(ctx, base.Object, base.Images); err != nil {
			return out, err
		}
	}
	if err := tx.InsertEntry(base); err != nil {
		return out, err
	}
	if err := applyCounts(tx, Entry{}, base); err != nil {
		return out, err
	}
	if err := record(tx, base.Owner, base, "created", Entry{}, base.Kind == community.Comment && base.State == sdk.StatePublished); err != nil {
		return out, err
	}
	return base.Receipt(), nil
}

func entryFor(actor community.Principal, school string, kind community.Kind, prefix string) Entry {
	at := now()
	return Entry{
		Object:    community.Object{ID: token(prefix), School: school, Kind: kind, Owner: actor, Revision: 1, MediaRevision: 1},
		CreatedAt: at, UpdatedAt: at,
	}
}
