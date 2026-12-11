package posts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/StuHelper/stuhelper-platform/transport"
)

const (
	anonymousDisplayName = "匿名用户"
	fallbackDisplayName  = "校园用户"
)

type pageCursor struct {
	At     *time.Time `json:"t"`
	ID     string     `json:"i"`
	Filter string     `json:"f"`
}

func parseCursor(encoded string, filter any) (pageCursor, error) {
	scope, err := digest(filter)
	c := pageCursor{Filter: scope}
	if err != nil || encoded == "" {
		return c, err
	}
	if len(encoded) > 512 {
		return c, community.ErrInput
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Filter != scope || !validID(c.ID) {
		return c, community.ErrInput
	}
	return c, nil
}

func (c pageCursor) next(at *time.Time, id string) *string {
	c.At, c.ID = at, id
	raw, _ := json.Marshal(c)
	return new(base64.RawURLEncoding.EncodeToString(raw))
}

func pageLimit(in *int, lim community.Limits) (int, error) {
	if in == nil {
		return lim.DefaultPageLimit, nil
	}
	if *in < 1 || *in > lim.MaxPageLimit {
		return 0, community.ErrInput
	}
	return *in, nil
}

// resolveAuthors batches and deduplicates author profile lookups outside database transactions.
// Closed or missing profiles degrade safely to fallback metadata while transient outages still return errors.
func (s *Service) resolveAuthors(ctx context.Context, entries []Entry) (map[community.Principal]community.AuthorProfile, error) {
	out := make(map[community.Principal]community.AuthorProfile)
	seen := make(map[community.Principal]struct{})
	owners := make([]community.Principal, 0, len(entries))
	for _, e := range entries {
		if e.Anonymous {
			continue
		}
		if _, ok := seen[e.Owner]; ok {
			continue
		}
		seen[e.Owner] = struct{}{}
		owners = append(owners, e.Owner)
	}
	if len(owners) == 0 {
		return out, nil
	}
	if batch, ok := s.host.Profiles.(community.BatchProfilePort); ok {
		resolved, err := batch.PublicAuthors(ctx, owners)
		if err != nil {
			return nil, err
		}
		for _, owner := range owners {
			prof, exists := resolved[owner]
			if !exists {
				prof = community.AuthorProfile{Missing: true}
			}
			out[owner] = prof
		}
		return out, nil
	}
	for _, owner := range owners {
		name, err := s.host.Profiles.PublicAuthor(ctx, owner)
		if err != nil {
			if errors.Is(err, community.ErrNotFound) {
				out[owner] = community.AuthorProfile{Missing: true}
				continue
			}
			return nil, err
		}
		if !validText(name, 1, 128) {
			out[owner] = community.AuthorProfile{Missing: true}
			continue
		}
		out[owner] = community.AuthorProfile{DisplayName: name}
	}
	return out, nil
}

func buildAuthorView(actor community.Principal, e Entry, resolved map[community.Principal]community.AuthorProfile) sdk.Author {
	out := sdk.Author{Anonymous: e.Anonymous, IsViewer: actor == e.Owner}
	if e.Anonymous {
		out.DisplayId = new("anonymous-" + e.ID)
		out.DisplayName = anonymousDisplayName
		return out
	}
	prof := resolved[e.Owner]
	if prof.Closed {
		return sdk.Author{
			Anonymous:   true,
			IsViewer:    false,
			DisplayId:   new("anonymous-" + e.ID),
			DisplayName: anonymousDisplayName,
		}
	}
	if prof.Missing || !validText(prof.DisplayName, 1, 128) {
		out.DisplayName = fallbackDisplayName
		return out
	}
	out.DisplayName = prof.DisplayName
	return out
}

func (s *Service) authorView(ctx context.Context, actor community.Principal, e Entry) (sdk.Author, error) {
	resolved, err := s.resolveAuthors(ctx, []Entry{e})
	if err != nil {
		return sdk.Author{}, err
	}
	return buildAuthorView(actor, e, resolved), nil
}

func (s *Service) imageView(ctx context.Context, actor community.Principal, e Entry) ([]string, error) {
	if len(e.Images) == 0 {
		return []string{}, nil
	}
	images, err := s.host.Media.ReadImages(ctx, actor, e.Object, e.Images)
	return listOrEmpty(images), err
}

func (s *Service) resolveExternalTargetVisibility(ctx context.Context, actor community.Principal, school string, entries []Entry) (map[sdk.LinkedTarget]bool, error) {
	out := make(map[sdk.LinkedTarget]bool)
	for _, e := range entries {
		for _, ref := range e.TargetReferences() {
			if ref.Kind == sdk.LinkedTargetKindBoyaCourse {
				continue
			}
			if _, ok := out[ref]; ok {
				continue
			}
			visible, err := s.host.References.Visible(ctx, actor, school, ref)
			if err != nil {
				return nil, err
			}
			out[ref] = visible
		}
	}
	return out, nil
}

func (s *Service) projectPost(
	ctx context.Context,
	actor community.Principal,
	e Entry,
	localVisible bool,
	extVisible map[sdk.LinkedTarget]bool,
	authors map[community.Principal]community.AuthorProfile,
	reaction ReactionState,
) (sdk.Post, error) {
	out := sdk.Post{Id: e.ID, SchoolId: e.School, Zone: e.Zone, Channel: e.Channel, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt}
	visible := localVisible
	if visible {
		for _, ref := range e.TargetReferences() {
			if ref.Kind == sdk.LinkedTargetKindBoyaCourse {
				continue
			}
			if !extVisible[ref] {
				visible = false
				break
			}
		}
	}
	if !visible {
		out.UnavailableReason = new(sdk.LinkedTargetUnavailable)
		return out, nil
	}
	author := buildAuthorView(actor, e, authors)
	images, err := s.imageView(ctx, actor, e)
	if err != nil {
		return out, err
	}
	out.Title, out.Body, out.Tags, out.Images = &e.Title, &e.Body, &e.Tags, &images
	out.Author, out.Anonymous, out.LinkedTarget = &author, &e.Anonymous, e.Target
	out.LikeCount, out.CollectCount, out.CommentCount = &e.LikeCount, &e.CollectCount, &e.CommentCount
	out.Liked, out.Collected = &reaction.Liked, &reaction.Collected
	if e.Aid != nil {
		aid := sdk.MutualAid(*e.Aid)
		if e.State != sdk.StatePublished {
			aid.ContactHint = nil
		}
		out.MutualAid = &aid
	}
	return out, nil
}

func (s *Service) GetPost(ctx context.Context, actor community.Principal, school, id string) (sdk.Post, error) {
	var out sdk.Post
	if err := s.authorize(ctx, actor, school, community.Read); err != nil {
		return out, err
	}
	if !validID(id) {
		return out, community.ErrInput
	}
	var e Entry
	var localVisible bool
	var reaction ReactionState
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(community.Post, school, id, false)
		if err != nil {
			return err
		}
		localVisible, err = s.localTargetsVisible(tx, school, e.TargetReferences())
		if err != nil {
			return err
		}
		liked, collected, err := tx.ReactionState(e, actor)
		if err != nil {
			return err
		}
		reaction = ReactionState{Liked: liked, Collected: collected}
		return nil
	})
	if err != nil {
		return out, err
	}
	visible, err := s.canView(ctx, actor, e)
	if err != nil {
		return out, err
	}
	if !visible {
		return out, community.ErrNotFound
	}
	extVisible, err := s.resolveExternalTargetVisibility(ctx, actor, school, []Entry{e})
	if err != nil {
		return out, err
	}
	authors, err := s.resolveAuthors(ctx, []Entry{e})
	if err != nil {
		return out, err
	}
	return s.projectPost(ctx, actor, e, localVisible, extVisible, authors, reaction)
}

func (s *Service) ListPosts(ctx context.Context, actor community.Principal, p sdk.ListPostsParams) (sdk.PostPage, error) {
	out := sdk.PostPage{Items: []sdk.Post{}}
	if err := s.authorize(ctx, actor, p.SchoolId, community.Read); err != nil {
		return out, err
	}
	f := PageFilter{School: p.SchoolId, Zone: value(p.Zone), Channel: value(p.Channel), Status: value(p.Status), Tag: value(p.Tag), Q: value(p.Q)}
	if (p.Zone != nil && !f.Zone.Valid()) || (p.Channel != nil && !f.Channel.Valid()) ||
		(p.Zone != nil && p.Channel != nil && !validPair(f.Zone, f.Channel)) || (p.Status != nil && !f.Status.Valid()) ||
		(p.Tag != nil && !validTag(*p.Tag)) || (p.Q != nil && !validText(f.Q, 1, 120)) {
		return out, community.ErrInput
	}
	lim, err := s.limits(ctx, f.School)
	if err != nil {
		return out, err
	}
	scopedCursor, err := parseCursor(value(p.Cursor), struct {
		Kind   community.Kind
		Filter PageFilter
	}{community.Post, f})
	if err != nil {
		return out, err
	}
	size, err := pageLimit(p.Limit, lim)
	if err != nil {
		return out, err
	}
	f.Before, f.BeforeID, f.Limit = value(scopedCursor.At), scopedCursor.ID, size+1
	f.Actor = actor
	f.Moderator, err = s.moderator(ctx, actor, f.School)
	if err != nil {
		return out, err
	}
	contentFilter := f.Q != "" || f.Tag != "" || f.Status != ""
	var lastVisible Entry
	for {
		var entries []Entry
		localVis := make([]bool, 0)
		var reactions map[string]ReactionState
		if err := s.repo.Transaction(ctx, func(tx Tx) error {
			var err error
			entries, err = tx.ListEntries(community.Post, f)
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				return nil
			}
			postIDs := make([]string, len(entries))
			localVis = make([]bool, len(entries))
			for i, e := range entries {
				postIDs[i] = e.ID
				ok, err := s.localTargetsVisible(tx, f.School, e.TargetReferences())
				if err != nil {
					return err
				}
				localVis[i] = ok
			}
			reactions, err = tx.ViewerReactions(f.School, postIDs, actor)
			return err
		}); err != nil {
			return out, err
		}
		if len(entries) == 0 {
			return out, nil
		}
		extVis, err := s.resolveExternalTargetVisibility(ctx, actor, f.School, entries)
		if err != nil {
			return out, err
		}
		authors, err := s.resolveAuthors(ctx, entries)
		if err != nil {
			return out, err
		}
		for i, e := range entries {
			item, err := s.projectPost(ctx, actor, e, localVis[i], extVis, authors, reactions[e.ID])
			if err != nil {
				return out, err
			}
			if contentFilter && item.UnavailableReason != nil {
				continue
			}
			if len(out.Items) == size {
				out.NextCursor = scopedCursor.next(&lastVisible.CreatedAt, lastVisible.ID)
				return out, nil
			}
			out.Items = append(out.Items, item)
			lastVisible = e
		}
		if len(entries) < f.Limit {
			return out, nil
		}
		after := entries[len(entries)-1]
		f.Before, f.BeforeID = after.CreatedAt, after.ID
	}
}

func (s *Service) ListComments(ctx context.Context, actor community.Principal, id string, p sdk.ListCommentsParams) (sdk.CommentPage, error) {
	out := sdk.CommentPage{Items: []sdk.Comment{}}
	if err := s.authorize(ctx, actor, p.SchoolId, community.Read); err != nil {
		return out, err
	}
	if !validID(id) {
		return out, community.ErrInput
	}
	lim, err := s.limits(ctx, p.SchoolId)
	if err != nil {
		return out, err
	}
	f := PageFilter{School: p.SchoolId, ParentID: id}
	scopedCursor, err := parseCursor(value(p.Cursor), struct {
		Kind   community.Kind
		Filter PageFilter
	}{community.Comment, f})
	if err != nil {
		return out, err
	}
	size, err := pageLimit(p.Limit, lim)
	if err != nil {
		return out, err
	}
	f.Before, f.BeforeID, f.Limit = value(scopedCursor.At), scopedCursor.ID, size+1
	f.Actor = actor
	f.Moderator, err = s.moderator(ctx, actor, f.School)
	if err != nil {
		return out, err
	}
	var parent Entry
	var entries []Entry
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		parent, err = tx.Entry(community.Post, p.SchoolId, id, false)
		if err != nil {
			return err
		}
		if parent.State != sdk.StatePublished {
			return community.ErrNotFound
		}
		ok, err := s.localTargetsVisible(tx, p.SchoolId, parent.TargetReferences())
		if err != nil {
			return err
		}
		if !ok {
			return community.ErrNotFound
		}
		entries, err = tx.ListEntries(community.Comment, f)
		return err
	}); err != nil {
		return out, err
	}
	extOK, err := s.externalTargetsVisible(ctx, actor, p.SchoolId, parent.TargetReferences())
	if err != nil {
		return out, err
	}
	if !extOK {
		return out, community.ErrNotFound
	}
	if len(entries) > size {
		last := entries[size-1]
		out.NextCursor = scopedCursor.next(&last.CreatedAt, last.ID)
		entries = entries[:size]
	}
	authors, err := s.resolveAuthors(ctx, entries)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		a := buildAuthorView(actor, e, authors)
		// Strictly require matching anonymity to prevent leaking an anonymous author's identity.
		isPostAuthor := e.Owner == parent.Owner && e.Anonymous == parent.Anonymous
		out.Items = append(out.Items, sdk.Comment{
			Id: e.ID, PostId: e.ParentID, SchoolId: e.School, Body: e.Body,
			Anonymous: e.Anonymous, Author: a, IsPostAuthor: new(isPostAuthor),
			State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt,
		})
	}
	return out, nil
}

func encodeConditionalPayload(v any) (transport.EncodedPayload, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return transport.EncodedPayload{}, community.ErrUnavailable
	}
	sum := sha256.Sum256(raw)
	return transport.EncodedPayload{
		ETagRevision: hex.EncodeToString(sum[:]),
		RawJSON:      raw,
	}, nil
}

// ListPostsEncoded runs ListPosts with live cross-module projections and encodes
// the result once for conditional ETag/304 responses.
func (s *Service) ListPostsEncoded(ctx context.Context, actor community.Principal, p sdk.ListPostsParams) (transport.EncodedPayload, error) {
	page, err := s.ListPosts(ctx, actor, p)
	if err != nil {
		return transport.EncodedPayload{}, err
	}
	return encodeConditionalPayload(page)
}

// GetPostEncoded runs GetPost with live cross-module projections and encodes
// the result once for conditional ETag/304 responses.
func (s *Service) GetPostEncoded(ctx context.Context, actor community.Principal, school, id string) (transport.EncodedPayload, error) {
	post, err := s.GetPost(ctx, actor, school, id)
	if err != nil {
		return transport.EncodedPayload{}, err
	}
	return encodeConditionalPayload(post)
}

// ListCommentsEncoded runs ListComments with live cross-module projections and encodes
// the result once for conditional ETag/304 responses.
func (s *Service) ListCommentsEncoded(ctx context.Context, actor community.Principal, id string, p sdk.ListCommentsParams) (transport.EncodedPayload, error) {
	page, err := s.ListComments(ctx, actor, id, p)
	if err != nil {
		return transport.EncodedPayload{}, err
	}
	return encodeConditionalPayload(page)
}

// ListBoyaMaterialsEncoded runs ListBoyaMaterials with live cross-module projections and encodes
// the result once for conditional ETag/304 responses.
func (s *Service) ListBoyaMaterialsEncoded(ctx context.Context, actor community.Principal, id string, p sdk.ListBoyaMaterialsParams) (transport.EncodedPayload, error) {
	page, err := s.ListBoyaMaterials(ctx, actor, id, p)
	if err != nil {
		return transport.EncodedPayload{}, err
	}
	return encodeConditionalPayload(page)
}

// BoyaCoursesRevision returns a lightweight DB revision stamp covering published Boya courses
// and attendance materials in schoolID for zero-query 304 short-circuiting.
func (s *Service) BoyaCoursesRevision(ctx context.Context, schoolID string) (string, error) {
	if !validID(schoolID) {
		return "", community.ErrInput
	}
	return s.repo.BoyaCoursesRevision(ctx, schoolID)
}

// PublishedBoyaCourseRevision validates courseID and returns a single-course revision stamp.
// Unpublished or missing courses return ErrNotFound before any 304 comparison.
func (s *Service) PublishedBoyaCourseRevision(ctx context.Context, schoolID, courseID string) (string, error) {
	if !validID(schoolID) || !validID(courseID) {
		return "", community.ErrInput
	}
	return s.repo.PublishedBoyaCourseRevision(ctx, schoolID, courseID)
}

// MaxBoyaQRImageBytes returns the dynamically configured QR decode byte cap for schoolID.
func (s *Service) MaxBoyaQRImageBytes(ctx context.Context, schoolID string) (int, error) {
	if !validID(schoolID) {
		return 0, community.ErrInput
	}
	lim, err := s.limits(ctx, schoolID)
	if err != nil {
		return 0, err
	}
	return lim.MaxBoyaQRImageBytes, nil
}
