package posts

import (
	"context"
	"errors"
	"slices"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

func (s *Service) DeletePost(ctx context.Context, actor community.Principal, school, id, key string, rev int64) error {
	return s.deleteContent(ctx, actor, school, id, key, rev, community.Post)
}

func (s *Service) DeleteComment(ctx context.Context, actor community.Principal, school, id, key string, rev int64) error {
	return s.deleteContent(ctx, actor, school, id, key, rev, community.Comment)
}

func (s *Service) DeleteBoyaMaterial(ctx context.Context, actor community.Principal, school, id, key string, rev int64) error {
	return s.deleteContent(ctx, actor, school, id, key, rev, community.BoyaMaterial)
}

func (s *Service) deleteContent(ctx context.Context, actor community.Principal, school, id, key string, rev int64, kind community.Kind) error {
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return err
	}
	if !validID(id) || rev < 1 {
		return community.ErrInput
	}
	_, err := mutate(ctx, s, writeKey(actor, school, key), string(kind)+".delete", id, rev, func(tx Tx) (struct{}, error) {
		var out struct{}
		e, err := tx.Entry(kind, school, id, true)
		if err != nil {
			return out, err
		}
		if e.Owner != actor {
			if kind != community.BoyaMaterial {
				return out, community.ErrForbidden
			}
			if err := s.authorize(ctx, actor, school, community.Moderate); err != nil {
				return out, err
			}
		}
		if e.Revision != rev || e.State == sdk.StateDeleted {
			return out, community.ErrConflict
		}
		return out, s.transition(tx, actor, e, sdk.StateDeleted, "deleted")
	})
	return err
}

func (s *Service) Report(ctx context.Context, actor community.Principal, school, id, key string, kind community.Kind, in sdk.ReportInput) (sdk.ReportReceipt, error) {
	var out sdk.ReportReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	if !validID(id) || EntryKind(id) != kind || !validText(in.Reason, 1, 2000) ||
		!validText(value(in.Category), 0, 64) || !validList(value(in.Evidence), 5, func(s string) bool { return validText(s, 1, 2000) }) {
		return out, community.ErrInput
	}
	return mutate(ctx, s, writeKey(actor, school, key), string(kind)+".report", id, in, func(tx Tx) (sdk.ReportReceipt, error) {
		e, err := tx.Entry(kind, school, id, false)
		if err != nil {
			return out, err
		}
		if e.State != sdk.StatePublished {
			return out, community.ErrNotFound
		}
		if err := s.checkParents(ctx, tx, actor, e); err != nil {
			return out, err
		}
		// Moderation owns the durable report. Its submission path reads the
		// operation receipt under a lock before creating or appending evidence.
		report, err := s.host.Moderation.Report(ctx, actor, key, e.Object, in)
		if err != nil {
			return out, err
		}
		e.Images = nil
		if err := record(tx, actor, e, "reported", Entry{}, false); err != nil {
			return out, err
		}
		return report, nil
	})
}

func (s *Service) checkParents(ctx context.Context, tx Tx, actor community.Principal, e Entry) error {
	if e.Kind == community.Comment {
		_, err := s.publishedParent(ctx, tx, actor, e.School, e.ParentID, false)
		return err
	}
	ok, err := s.targetsVisible(ctx, tx, actor, e)
	if err == nil && !ok {
		err = community.ErrNotFound
	}
	return err
}

// InspectModeration is for the moderation content router. Only an authorised
// moderator can inspect hidden states. Reporters get current published targets.
func (s *Service) InspectModeration(ctx context.Context, actor community.Principal, id string) (community.Object, bool, error) {
	var e Entry
	var visible bool
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(EntryKind(id), "", id, false)
		if err != nil {
			return err
		}
		allowed, err := s.moderator(ctx, actor, e.School)
		if err != nil {
			return err
		}
		if allowed {
			visible = e.State == sdk.StatePublished
			return nil
		}
		if err := s.authorize(ctx, actor, e.School, community.Read); err != nil {
			return err
		}
		if e.State != sdk.StatePublished {
			return community.ErrNotFound
		}
		if err := s.checkParents(ctx, tx, actor, e); err != nil {
			return err
		}
		visible = true
		return nil
	})
	return e.Object, visible, err
}

func (s *Service) transition(tx Tx, actor community.Principal, old Entry, state sdk.State, action string) error {
	e := old
	e.State, e.Revision, e.UpdatedAt = state, old.Revision+1, now()
	var retired Entry
	active := func(v sdk.State) bool { return v == sdk.StatePendingReview || v == sdk.StatePublished }
	if active(old.State) && !active(state) {
		retired = old
	}
	if !active(old.State) && active(state) {
		e.MediaRevision = e.Revision
	}
	if err := tx.UpdateEntry(e); err != nil {
		return err
	}
	if err := applyCounts(tx, old, e); err != nil {
		return err
	}
	return record(tx, actor, e, action, retired, e.Kind == community.Comment && state == sdk.StatePublished && old.State == sdk.StatePendingReview)
}

func decisionState(before sdk.State, action string) sdk.State {
	switch {
	case action == "publish" && before == sdk.StatePendingReview:
		return sdk.StatePublished
	case action == "restore" && (before == sdk.StateRestricted || before == sdk.StateRemoved):
		return sdk.StatePublished
	case action == "hide" && (before == sdk.StatePublished || before == sdk.StatePendingReview):
		return sdk.StateRestricted
	case action == "delete" && before != sdk.StateDeleted && before != sdk.StateRemoved:
		return sdk.StateRemoved
	}
	return ""
}

func (s *Service) ApplyDecision(ctx context.Context, actor community.Principal, d community.Decision) error {
	kind := EntryKind(d.ObjectID)
	if kind == "" || !validID(d.ID) || !validID(d.ObjectID) || d.Revision < 1 {
		return community.ErrInput
	}
	var initial Entry
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		initial, err = tx.Entry(kind, "", d.ObjectID, false)
		return err
	}); err != nil {
		return err
	}
	if err := s.authorize(ctx, actor, initial.School, community.Moderate); err != nil {
		if errors.Is(err, community.ErrForbidden) {
			auditErr := s.repo.Transaction(ctx, func(tx Tx) error {
				return tx.Audit(Audit{ID: token("e"), Actor: actor, School: initial.School, ObjectID: initial.ID, Revision: initial.Revision, Action: "moderation." + d.Action, Result: "denied", At: now()})
			})
			if auditErr != nil {
				return auditErr
			}
		}
		return err
	}
	internal := community.Principal{Issuer: "community-moderation:" + actor.Issuer, Subject: actor.Subject}
	_, err := mutate(ctx, s, writeKey(internal, initial.School, d.ID), "moderation", d.ObjectID, d, func(tx Tx) (struct{}, error) {
		var out struct{}
		e, err := tx.Entry(kind, initial.School, d.ObjectID, true)
		if err != nil {
			return out, err
		}
		state := decisionState(e.State, d.Action)
		if state == "" || e.Revision != d.Revision {
			return out, community.ErrConflict
		}
		if state == sdk.StatePublished {
			if err := s.checkParents(ctx, tx, e.Owner, e); err != nil {
				return out, err
			}
		}
		return out, s.transition(tx, actor, e, state, "moderation."+d.Action)
	})
	return err
}

// AuthorizeMedia rechecks the owning business record for every media read.
func (s *Service) AuthorizeMedia(ctx context.Context, actor community.Principal, id, version string, mediaRevision int64) error {
	return s.repo.Transaction(ctx, func(tx Tx) error {
		e, err := tx.Entry(EntryKind(id), "", id, false)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, actor, e.School, community.Read); err != nil {
			return err
		}
		ok, err := s.canView(ctx, actor, e)
		if err != nil {
			return err
		}
		if !ok || e.MediaRevision != mediaRevision || !slices.Contains(e.Images, version) {
			return community.ErrNotFound
		}
		return s.checkParents(ctx, tx, actor, e)
	})
}
