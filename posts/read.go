package posts

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
			out.DisplayName = "匿名用户"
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

func (s *Service) imageView(ctx context.Context, actor community.Principal, e Entry) ([]string, error) {
	if len(e.Images) == 0 {
		return []string{}, nil
	}
	images, err := s.host.Media.ReadImages(ctx, actor, e.Object, e.Images)
	return listOrEmpty(images), err
}

func (s *Service) postView(ctx context.Context, tx Tx, actor community.Principal, e Entry) (sdk.Post, error) {
	out := sdk.Post{Id: e.ID, SchoolId: e.School, Zone: e.Zone, Channel: e.Channel, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt}
	visible, err := s.targetsVisible(ctx, tx, actor, e)
	if err != nil {
		return out, err
	}
	if !visible {
		out.UnavailableReason = new(sdk.LinkedTargetUnavailable)
		return out, nil
	}
	images, err := s.imageView(ctx, actor, e)
	if err != nil {
		return out, err
	}
	liked, collected, err := tx.ReactionState(e, actor)
	if err != nil {
		return out, err
	}
	out.Title, out.Body, out.Tags, out.Images = &e.Title, &e.Body, &e.Tags, &images
	out.Author, out.Anonymous, out.LinkedTarget = &sdk.Author{}, &e.Anonymous, e.Target
	out.LikeCount, out.CollectCount, out.CommentCount = &e.LikeCount, &e.CollectCount, &e.CommentCount
	out.Liked, out.Collected = &liked, &collected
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
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(community.Post, school, id, false)
		if err != nil {
			return err
		}
		visible, err := s.canView(ctx, actor, e)
		if err != nil {
			return err
		}
		if !visible {
			return community.ErrNotFound
		}
		out, err = s.postView(ctx, tx, actor, e)
		return err
	})
	if err == nil {
		err = s.fillAuthors(ctx, actor, []Entry{e}, func(int) *sdk.Author { return out.Author })
	}
	return out, err
}

func listEntries[T any](ctx context.Context, s *Service, actor community.Principal, kind community.Kind, filter PageFilter, cursor *string, limit *int,
	author func(*T) *sdk.Author, parentCheck func(Tx) error, project func(Tx, Entry) (T, bool, error),
) (out []T, next *string, err error) {
	out = []T{}
	if err := s.authorize(ctx, actor, filter.School, community.Read); err != nil {
		return out, nil, err
	}
	lim, err := s.limits(ctx, filter.School)
	if err != nil {
		return out, nil, err
	}
	scopedCursor, err := parseCursor(value(cursor), struct {
		Kind   community.Kind
		Filter PageFilter
	}{kind, filter})
	if err != nil {
		return out, nil, err
	}
	size, err := pageLimit(limit, lim)
	if err != nil {
		return out, nil, err
	}
	filter.Before, filter.BeforeID, filter.Limit = value(scopedCursor.At), scopedCursor.ID, size+2
	filter.Actor = actor
	filter.Moderator, err = s.moderator(ctx, actor, filter.School)
	if err != nil {
		return out, nil, err
	}
	var selected []Entry
	err = s.repo.Transaction(ctx, func(tx Tx) error {
		if parentCheck != nil {
			if err := parentCheck(tx); err != nil {
				return err
			}
		}
		// One bounded read. A spare candidate can replace a hidden row, and
		// the last row is lookahead only. Resume after the last examined row
		// even when the entire window is hidden.
		entries, err := tx.ListEntries(kind, filter)
		if err != nil {
			return err
		}
		for i, e := range entries {
			if len(out) == size || i == size+1 {
				last := entries[i-1]
				next = scopedCursor.next(&last.CreatedAt, last.ID)
				break
			}
			item, visible, err := project(tx, e)
			if err != nil {
				return err
			}
			if visible {
				out = append(out, item)
				selected = append(selected, e)
			}
		}
		return nil
	})
	if err == nil {
		err = s.fillAuthors(ctx, actor, selected, func(i int) *sdk.Author { return author(&out[i]) })
	}
	return out, next, err
}

func (s *Service) ListPosts(ctx context.Context, actor community.Principal, p sdk.ListPostsParams) (sdk.PostPage, error) {
	f := PageFilter{School: p.SchoolId, Zone: value(p.Zone), Channel: value(p.Channel), Status: value(p.Status), Tag: value(p.Tag), Q: value(p.Q)}
	if (p.Zone != nil && !f.Zone.Valid()) || (p.Channel != nil && !f.Channel.Valid()) ||
		(p.Zone != nil && p.Channel != nil && !validPair(f.Zone, f.Channel)) || (p.Status != nil && !f.Status.Valid()) ||
		(p.Tag != nil && !validTag(*p.Tag)) || (p.Q != nil && !validText(f.Q, 1, 120)) {
		return sdk.PostPage{}, community.ErrInput
	}
	items, next, err := listEntries(ctx, s, actor, community.Post, f, p.Cursor, p.Limit, func(v *sdk.Post) *sdk.Author { return v.Author }, nil, func(tx Tx, e Entry) (sdk.Post, bool, error) {
		out, err := s.postView(ctx, tx, actor, e)
		contentFilter := f.Q != "" || f.Tag != "" || f.Status != ""
		return out, !contentFilter || out.UnavailableReason == nil, err
	})
	return sdk.PostPage{Items: items, NextCursor: next}, err
}

func (s *Service) ListComments(ctx context.Context, actor community.Principal, id string, p sdk.ListCommentsParams) (sdk.CommentPage, error) {
	if !validID(id) {
		return sdk.CommentPage{}, community.ErrInput
	}
	items, next, err := listEntries(ctx, s, actor, community.Comment, PageFilter{School: p.SchoolId, ParentID: id}, p.Cursor, p.Limit, func(v *sdk.Comment) *sdk.Author { return &v.Author },
		func(tx Tx) error {
			_, err := s.publishedParent(ctx, tx, actor, p.SchoolId, id, false)
			return err
		}, func(_ Tx, e Entry) (sdk.Comment, bool, error) {

			return sdk.Comment{Id: e.ID, PostId: e.ParentID, SchoolId: e.School, Body: e.Body, Anonymous: e.Anonymous, State: e.State, Revision: e.Revision, CreatedAt: e.CreatedAt}, true, nil
		})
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

// BoyaCoursesRevision returns a lightweight DB revision stamp covering Boya courses
// and attendance materials in schoolID for zero-query 304 short-circuiting.
func (s *Service) BoyaCoursesRevision(ctx context.Context, schoolID string) (string, error) {
	if !validID(schoolID) {
		return "", community.ErrInput
	}
	return s.repo.BoyaCoursesRevision(ctx, schoolID)
}

// MaxBoyaQRImageBytes resolves the configured maximum QR image upload size for schoolID.
func (s *Service) MaxBoyaQRImageBytes(ctx context.Context, schoolID string) (int, error) {
	lim, err := s.limits(ctx, schoolID)
	if err != nil {
		return 0, err
	}
	return lim.MaxBoyaQRImageBytes, nil
}
