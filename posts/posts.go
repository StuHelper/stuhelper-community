package posts

import (
	"context"
	"reflect"
	"slices"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

func validPair(zone sdk.Zone, channel sdk.Channel) bool {
	switch zone {
	case sdk.ZoneSquare:
		return slices.Contains([]sdk.Channel{sdk.ChannelCourse, sdk.ChannelResource, sdk.ChannelCampus, sdk.ChannelMarket, sdk.ChannelTeam}, channel)
	case sdk.ZoneMutualAid:
		return slices.Contains([]sdk.Channel{sdk.ChannelErrand, sdk.ChannelAgency, sdk.ChannelBoya}, channel)
	}
	return false
}

func setBoyaCourse(e *Entry) error {
	e.ParentID = ""
	if e.Target != nil && e.Target.Kind == sdk.LinkedTargetKindBoyaCourse {
		e.ParentID = e.Target.Id
	}
	if e.Aid != nil && e.Aid.BoyaCourseId != nil {
		if e.Channel != sdk.ChannelBoya || !validID(*e.Aid.BoyaCourseId) || (e.ParentID != "" && e.ParentID != *e.Aid.BoyaCourseId) {
			return community.ErrInput
		}
		e.ParentID = *e.Aid.BoyaCourseId
	}
	return nil
}

func validatePost(e *Entry, lim community.Limits) error {
	if !validPair(e.Zone, e.Channel) || !validText(e.Title, 1, lim.MaxPostTitleRunes) || !validText(e.Body, 1, lim.MaxPostBodyRunes) ||
		!validList(e.Tags, lim.MaxPostTags, validTag) || !validList(e.Images, lim.MaxPostImages, validID) ||
		(e.Target != nil && (!e.Target.Kind.Valid() || !validID(e.Target.Id))) ||
		((e.Zone == sdk.ZoneMutualAid) != (e.Aid != nil)) {
		return community.ErrInput
	}
	if a := e.Aid; a != nil {
		if !a.Status.Valid() || !validText(value(a.Campus), 0, 128) || !validText(value(a.Location), 0, 256) ||
			!validText(value(a.RewardText), 0, 160) || !validText(value(a.ContactHint), 0, 160) {
			return community.ErrInput
		}
	}
	return setBoyaCourse(e)
}

func validTag(tag string) bool { return validText(tag, 1, 32) }

func updateAllowed(e Entry) bool {
	return e.State == sdk.StatePublished || e.State == sdk.StatePendingReview
}

func (s *Service) CreatePost(ctx context.Context, actor community.Principal, school, key string, in sdk.CreatePost) (sdk.ContentReceipt, error) {
	var out sdk.ContentReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	lim, err := s.limits(ctx, school)
	if err != nil {
		return out, err
	}
	e := entryFor(actor, school, community.Post, "p")
	e.Zone, e.Channel, e.Title, e.Body = in.Zone, in.Channel, in.Title, in.Body
	e.Anonymous, e.Target, e.Aid = value(in.Anonymous), in.LinkedTarget, in.MutualAid
	e.Tags, e.Images = listOrEmpty(value(in.Tags)), listOrEmpty(value(in.Images))
	if err := validatePost(&e, lim); err != nil {
		return out, err
	}
	return mutate(ctx, s, writeKey(actor, school, key), "post.create", "", in, func(tx Tx) (sdk.ContentReceipt, error) {
		return s.seedEntry(ctx, tx, e)
	})
}

func (s *Service) UpdatePost(ctx context.Context, actor community.Principal, school, id, key string, in sdk.UpdatePost) (sdk.ContentReceipt, error) {
	var out sdk.ContentReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	if !validID(id) || in.Revision < 1 {
		return out, community.ErrInput
	}
	lim, err := s.limits(ctx, school)
	if err != nil {
		return out, err
	}
	return mutate(ctx, s, writeKey(actor, school, key), "post.update", id, in, func(tx Tx) (sdk.ContentReceipt, error) {
		old, err := tx.Entry(community.Post, school, id, true)
		if err != nil {
			return out, err
		}
		if old.Owner != actor {
			return out, community.ErrForbidden
		}
		if old.Revision != in.Revision || !updateAllowed(old) {
			return out, community.ErrConflict
		}
		e := old
		if in.Title != nil {
			e.Title = *in.Title
		}
		if in.Body != nil {
			e.Body = *in.Body
		}
		if in.Anonymous != nil {
			e.Anonymous = *in.Anonymous
		}
		if in.Tags != nil {
			e.Tags = listOrEmpty(*in.Tags)
		}
		if in.Images != nil {
			e.Images = listOrEmpty(*in.Images)
		}
		if in.LinkedTarget.IsSpecified() {
			e.Target = nil
			if !in.LinkedTarget.IsNull() {
				target, err := in.LinkedTarget.Get()
				if err != nil {
					return out, community.ErrInput
				}
				e.Target = &target
			}
		}
		if in.MutualAid != nil {
			e.Aid = in.MutualAid
		}
		if err := validatePost(&e, lim); err != nil {
			return out, err
		}
		if reflect.DeepEqual(old, e) {
			return old.Receipt(), nil
		}
		visible, err := s.targetsVisible(ctx, tx, actor, e)
		if err != nil {
			return out, err
		}
		if !visible {
			return out, community.ErrNotFound
		}
		e.State, err = s.mutationState(ctx, e)
		if err != nil {
			return out, err
		}
		e.Revision++
		e.UpdatedAt = now()
		var retired Entry
		if !slices.Equal(old.Images, e.Images) {
			retired = old
			e.MediaRevision = e.Revision
			if err := s.host.Media.ValidateImages(ctx, e.Object, e.Images); err != nil {
				return out, err
			}
		}
		if err := tx.UpdateEntry(e); err != nil {
			return out, err
		}
		if err := applyCounts(tx, old, e); err != nil {
			return out, err
		}
		if err := record(tx, actor, e, "updated", retired, false); err != nil {
			return out, err
		}
		return e.Receipt(), nil
	})
}

func (s *Service) SetReaction(ctx context.Context, actor community.Principal, school, id, key string, action Reaction, active bool) (sdk.ReactionReceipt, error) {
	var out sdk.ReactionReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	if !validID(id) || (action != Like && action != Collect) {
		return out, community.ErrInput
	}
	return mutate(ctx, s, writeKey(actor, school, key), "post."+string(action), id, active, func(tx Tx) (sdk.ReactionReceipt, error) {
		post, err := s.publishedParent(ctx, tx, actor, school, id, true)
		if err != nil {
			return out, err
		}
		count, changed, err := tx.SetReaction(post, actor, action, active)
		if err != nil {
			return out, err
		}
		if changed {
			event := post
			event.Images = nil
			name := string(action) + ".added"
			if !active {
				name = string(action) + ".removed"
			}
			if err := record(tx, actor, event, name, Entry{}, false); err != nil {
				return out, err
			}
		}
		return sdk.ReactionReceipt{Active: active, Count: count}, nil
	})
}

func (s *Service) CreateComment(ctx context.Context, actor community.Principal, school, id, key string, in sdk.CreateComment) (sdk.ContentReceipt, error) {
	var out sdk.ContentReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	lim, err := s.limits(ctx, school)
	if err != nil {
		return out, err
	}
	if !validID(id) || !validText(in.Body, 1, lim.MaxCommentBodyRunes) {
		return out, community.ErrInput
	}
	e := entryFor(actor, school, community.Comment, "c")
	e.ParentID, e.Body, e.Anonymous = id, in.Body, value(in.Anonymous)
	return mutate(ctx, s, writeKey(actor, school, key), "comment.create", id, in, func(tx Tx) (sdk.ContentReceipt, error) {
		if _, err := s.publishedParent(ctx, tx, actor, school, id, true); err != nil {
			return out, err
		}
		return s.seedEntry(ctx, tx, e)
	})
}
