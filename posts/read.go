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

// Resolve names after the community transaction releases its connection.
// Anonymous, closed and hidden rows never enter the profile lookup.
func (s *Service) fillAuthors(ctx context.Context, actor community.Principal, entries []Entry, at func(int) *sdk.Author) error {
	indices := make(map[community.Principal][]int)
	var owners []community.Principal
	for i, e := range entries {
		out := at(i)
		if out == nil {
			continue
		}
		out.Anonymous, out.IsViewer = e.Anonymous, actor == e.Owner
		switch {
		case e.Anonymous:
			out.DisplayId = new("anonymous-" + e.ID)
			out.DisplayName = *out.DisplayId
		case e.Owner.Issuer == "":
			out.DisplayName = e.Owner.Subject
		default:
			if _, ok := indices[e.Owner]; !ok {
				owners = append(owners, e.Owner)
			}
			indices[e.Owner] = append(indices[e.Owner], i)
		}
	}
	if len(owners) == 0 {
		return nil
	}
	names, err := s.host.Profiles.PublicAuthors(ctx, owners)
	if err != nil {
		return err
	}
	for owner, rows := range indices {
		name := names[owner]
		if !validText(name, 1, 128) {
			return community.ErrUnavailable
		}
		for _, i := range rows {
			at(i).DisplayName = name
		}
	}
	return nil
}

func imageRef(e Entry, version string) community.ImageReference {
	return community.ImageReference{ObjectID: e.ID, VersionID: version, MediaRevision: e.MediaRevision, Kind: e.Kind}
}

func (s *Service) pageImages(ctx context.Context, actor community.Principal, entries []Entry) (map[community.ImageReference]string, error) {
	var images []community.ImageReference
	for _, e := range entries {
		if e.TargetUnavailable {
			continue
		}
		for _, id := range e.Images {
			images = append(images, imageRef(e, id))
		}
	}
	if len(images) == 0 {
		return nil, nil
	}
	return s.host.Media.ReadImages(ctx, actor, images)
}

// Local Boya availability comes from the same read as the page. Only send
// distinct external targets to their owners after releasing the connection.
func (s *Service) resolveTargets(ctx context.Context, actor community.Principal, school string, entries []Entry) error {
	indices := make(map[sdk.LinkedTarget][]int)
	var refs []sdk.LinkedTarget
	for i, e := range entries {
		if e.TargetUnavailable || e.Target == nil || e.Target.Kind == sdk.LinkedTargetKindBoyaCourse {
			continue
		}
		ref := *e.Target
		if _, exists := indices[ref]; !exists {
			refs = append(refs, ref)
		}
		indices[ref] = append(indices[ref], i)
	}
	if len(refs) == 0 {
		return nil
	}
	visible, err := s.host.References.VisibleTargets(ctx, actor, school, refs)
	if err != nil {
		return err
	}
	for ref, rows := range indices {
		if !visible[ref] {
			for _, i := range rows {
				entries[i].TargetUnavailable = true
			}
		}
	}
	return nil
}

func (s *Service) postViews(ctx context.Context, actor community.Principal, entries []Entry) ([]sdk.Post, error) {
	refs, err := s.pageImages(ctx, actor, entries)
	if err != nil {
		return nil, err
	}
	out := make([]sdk.Post, len(entries))
	for i, e := range entries {
		post := sdk.Post{Id: e.ID, SchoolId: e.School, Zone: e.Zone, Channel: e.Channel, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt}
		if e.TargetUnavailable {
			post.UnavailableReason = new(sdk.LinkedTargetUnavailable)
			out[i] = post
			continue
		}
		images := make([]string, 0, len(e.Images))
		for _, id := range e.Images {
			if ref, ok := refs[imageRef(e, id)]; ok {
				if !validID(ref) {
					return nil, community.ErrUnavailable
				}
				images = append(images, ref)
			}
		}
		post.Title, post.Body, post.Tags, post.Images = &e.Title, &e.Body, &e.Tags, &images
		post.Author, post.Anonymous, post.LinkedTarget = &sdk.Author{}, &e.Anonymous, e.Target
		post.LikeCount, post.CollectCount, post.CommentCount = &e.LikeCount, &e.CollectCount, &e.CommentCount
		post.Liked, post.Collected = &e.Liked, &e.Collected
		if e.Aid != nil {
			aid := sdk.MutualAid(*e.Aid)
			if e.State != sdk.StatePublished {
				aid.ContactHint = nil
			}
			post.MutualAid = &aid
		}
		out[i] = post
	}
	err = s.fillAuthors(ctx, actor, entries, func(i int) *sdk.Author { return out[i].Author })
	return out, err
}

// readEntryContext reads local visibility facts only. A comment inherits its
// parent's title and references solely for this read, never for persistence.
func readEntryContext(tx Tx, kind community.Kind, school, id string) (Entry, error) {
	e, err := tx.Entry(kind, school, id, false)
	if err != nil {
		return Entry{}, err
	}
	if e.Kind != community.Comment {
		err = loadBoyaVisibility(tx, &e)
		return e, err
	}
	parent, err := readEntryContext(tx, community.Post, e.School, e.ParentID)
	if errors.Is(err, community.ErrNotFound) {
		e.TargetUnavailable = true
		return e, nil
	}
	if err != nil {
		return Entry{}, err
	}
	e.Title, e.Target = parent.Title, parent.Target
	e.TargetUnavailable = parent.TargetUnavailable || parent.State != sdk.StatePublished
	return e, nil
}

func (s *Service) readObject(ctx context.Context, id string) (Entry, error) {
	var e Entry
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = readEntryContext(tx, EntryKind(id), "", id)
		return err
	})
	return e, err
}

func (s *Service) requireTargets(ctx context.Context, actor community.Principal, e Entry) error {
	entries := []Entry{e}
	if err := s.resolveTargets(ctx, actor, e.School, entries); err != nil {
		return err
	}
	if entries[0].TargetUnavailable {
		return community.ErrNotFound
	}
	return nil
}

func (s *Service) GetPost(ctx context.Context, actor community.Principal, school, id string) (sdk.Post, error) {
	if err := s.authorize(ctx, actor, school, community.Read); err != nil {
		return sdk.Post{}, err
	}
	if !validID(id) {
		return sdk.Post{}, community.ErrInput
	}
	var e Entry
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = readEntryContext(tx, community.Post, school, id)
		if err != nil {
			return err
		}
		e.Liked, e.Collected, err = tx.ReactionState(e, actor)
		return err
	})
	if err != nil {
		return sdk.Post{}, err
	}
	visible, err := s.canView(ctx, actor, e)
	if err != nil {
		return sdk.Post{}, err
	}
	if !visible {
		return sdk.Post{}, community.ErrNotFound
	}
	entries := []Entry{e}
	if err = s.resolveTargets(ctx, actor, school, entries); err != nil {
		return sdk.Post{}, err
	}
	items, err := s.postViews(ctx, actor, entries)
	if err != nil {
		return sdk.Post{}, err
	}
	return items[0], nil
}

func (s *Service) listEntries(ctx context.Context, actor community.Principal, kind community.Kind, filter PageFilter, cursor *string, limit *int) ([]Entry, *string, error) {
	if err := s.authorize(ctx, actor, filter.School, community.Read); err != nil {
		return nil, nil, err
	}
	lim, err := s.limits(ctx, filter.School)
	if err != nil {
		return nil, nil, err
	}
	scopedCursor, err := parseCursor(value(cursor), struct {
		Kind   community.Kind
		Filter PageFilter
	}{kind, filter})
	if err != nil {
		return nil, nil, err
	}
	size, err := pageLimit(limit, lim)
	if err != nil {
		return nil, nil, err
	}
	filter.Before, filter.BeforeID, filter.Limit = value(scopedCursor.At), scopedCursor.ID, size+2
	filter.Actor = actor
	filter.Moderator, err = s.moderator(ctx, actor, filter.School)
	if err != nil {
		return nil, nil, err
	}
	var entries []Entry
	var parent Entry
	err = s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		switch kind {
		case community.Comment:
			parent, err = readEntryContext(tx, community.Post, filter.School, filter.ParentID)
			if err == nil && parent.State != sdk.StatePublished {
				return community.ErrNotFound
			}
		case community.BoyaMaterial:
			_, err = publishedCourse(tx, filter.School, filter.ParentID)
		}
		if err != nil {
			return err
		}
		entries, err = tx.ListEntries(kind, filter)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if kind == community.Comment {
		if err = s.requireTargets(ctx, actor, parent); err != nil {
			return nil, nil, err
		}
	}
	// Only filtered feeds can skip a hidden row. Examine at most one spare
	// candidate, keeping the final row exclusively for the continuation check.
	filtered := filter.Q != "" || filter.Tag != "" || filter.Status != ""
	count := size
	if filtered {
		count++
	}
	window := entries[:min(len(entries), count)]
	if kind == community.Post {
		if err = s.resolveTargets(ctx, actor, filter.School, window); err != nil {
			return nil, nil, err
		}
	}
	selected := make([]Entry, 0, len(window))
	examined := 0
	for _, e := range window {
		examined++
		if filtered && e.TargetUnavailable {
			continue
		}
		selected = append(selected, e)
		if len(selected) == size {
			break
		}
	}
	var next *string
	if examined < len(entries) {
		last := entries[examined-1]
		next = scopedCursor.next(&last.CreatedAt, last.ID)
	}
	return selected, next, nil
}

func (s *Service) ListPosts(ctx context.Context, actor community.Principal, p sdk.ListPostsParams) (sdk.PostPage, error) {
	f := PageFilter{School: p.SchoolId, Zone: value(p.Zone), Channel: value(p.Channel), Status: value(p.Status), Tag: value(p.Tag), Q: value(p.Q)}
	if (p.Zone != nil && !f.Zone.Valid()) || (p.Channel != nil && !f.Channel.Valid()) ||
		(p.Zone != nil && p.Channel != nil && !validPair(f.Zone, f.Channel)) || (p.Status != nil && !f.Status.Valid()) ||
		(p.Tag != nil && !validTag(*p.Tag)) || (p.Q != nil && !validText(f.Q, 1, 120)) {
		return sdk.PostPage{}, community.ErrInput
	}
	entries, next, err := s.listEntries(ctx, actor, community.Post, f, p.Cursor, p.Limit)
	if err != nil {
		return sdk.PostPage{}, err
	}
	items, err := s.postViews(ctx, actor, entries)
	return sdk.PostPage{Items: items, NextCursor: next}, err
}

func (s *Service) ListComments(ctx context.Context, actor community.Principal, id string, p sdk.ListCommentsParams) (sdk.CommentPage, error) {
	if !validID(id) {
		return sdk.CommentPage{}, community.ErrInput
	}
	entries, next, err := s.listEntries(ctx, actor, community.Comment, PageFilter{School: p.SchoolId, ParentID: id}, p.Cursor, p.Limit)
	if err != nil {
		return sdk.CommentPage{}, err
	}
	items := make([]sdk.Comment, len(entries))
	for i, e := range entries {
		items[i] = sdk.Comment{Id: e.ID, PostId: e.ParentID, SchoolId: e.School, Body: e.Body, Anonymous: e.Anonymous, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt}
	}
	err = s.fillAuthors(ctx, actor, entries, func(i int) *sdk.Author { return &items[i].Author })
	return sdk.CommentPage{Items: items, NextCursor: next}, err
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

// MaxBoyaQRImageBytes resolves the configured maximum QR image upload size for schoolID.
func (s *Service) MaxBoyaQRImageBytes(ctx context.Context, schoolID string) (int, error) {
	lim, err := s.limits(ctx, schoolID)
	if err != nil {
		return 0, err
	}
	return lim.MaxBoyaQRImageBytes, nil
}
