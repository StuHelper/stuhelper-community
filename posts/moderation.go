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
	if err := s.AllowActor(actor, "write"); err != nil {
		return err
	}
	if !validID(id) || rev < 1 {
		return community.ErrInput
	}
	_, err := mutatePrepared(ctx, s, writeKey(actor, school, key), string(kind)+".delete", id, rev,
		func() (bool, error) {
			// Lock-free read first to avoid locking rows on unauthorized probes and hide non-published entries.
			var e Entry
			if err := s.repo.Transaction(ctx, func(tx Tx) error {
				var err error
				e, err = tx.Entry(kind, school, id, false)
				return err
			}); err != nil {
				return false, err
			}
			if e.Owner == actor {
				return false, nil
			}
			if kind == community.BoyaMaterial {
				isMod, err := s.moderator(ctx, actor, school)
				if err != nil {
					return false, err
				}
				if isMod {
					return true, nil
				}
			}
			if e.State != sdk.StatePublished {
				return false, community.ErrNotFound
			}
			return false, community.ErrForbidden
		},
		func(tx Tx, asModerator bool) (struct{}, error) {
			var out struct{}
			e, err := tx.Entry(kind, school, id, true)
			if err != nil {
				return out, err
			}
			targetState := sdk.StateDeleted
			action := "deleted"
			if e.Owner != actor {
				if !asModerator || kind != community.BoyaMaterial {
					if e.State != sdk.StatePublished {
						return out, community.ErrNotFound
					}
					return out, community.ErrForbidden
				}
				// Moderator deletion transitions to StateRemoved (reversible via appeal/restore)
				// instead of author-permanent StateDeleted.
				targetState = sdk.StateRemoved
				action = "moderation.delete"
			}
			if e.Revision != rev || e.State == sdk.StateDeleted || (targetState == sdk.StateRemoved && e.State == sdk.StateRemoved) {
				return out, community.ErrConflict
			}
			return out, s.transition(tx, actor, e, targetState, action)
		})
	return err
}

func (s *Service) Report(ctx context.Context, actor community.Principal, school, id, key string, kind community.Kind, in sdk.ReportInput) (sdk.ReportReceipt, error) {
	var out sdk.ReportReceipt
	if err := s.authorize(ctx, actor, school, community.Write); err != nil {
		return out, err
	}
	if err := s.AllowActor(actor, "write"); err != nil {
		return out, err
	}
	if !validID(id) || EntryKind(id) != kind || !validText(in.Reason, 1, 2000) ||
		!validText(value(in.Category), 0, 64) || !validList(value(in.Evidence), 5, func(s string) bool { return validText(s, 1, 2000) }) {
		return out, community.ErrInput
	}
	type preparedReport struct {
		entry  Entry
		report sdk.ReportReceipt
	}
	return mutatePrepared(ctx, s, writeKey(actor, school, key), string(kind)+".report", id, in,
		func() (preparedReport, error) {
			var e Entry
			var parent Entry
			if err := s.repo.Transaction(ctx, func(tx Tx) error {
				var err error
				e, err = tx.Entry(kind, school, id, false)
				if err != nil {
					return err
				}
				if e.State != sdk.StatePublished {
					return community.ErrNotFound
				}
				if e.Kind == community.Comment {
					parent, err = tx.Entry(community.Post, e.School, e.ParentID, false)
					if err != nil {
						return err
					}
					if parent.State != sdk.StatePublished {
						return community.ErrNotFound
					}
					ok, err := s.localTargetsVisible(tx, e.School, parent.TargetReferences())
					if err != nil {
						return err
					}
					if !ok {
						return community.ErrNotFound
					}
					return nil
				}
				ok, err := s.localTargetsVisible(tx, e.School, e.TargetReferences())
				if err != nil {
					return err
				}
				if !ok {
					return community.ErrNotFound
				}
				return nil
			}); err != nil {
				return preparedReport{}, err
			}
			targets := e.TargetReferences()
			if e.Kind == community.Comment {
				targets = parent.TargetReferences()
			}
			ok, err := s.externalTargetsVisible(ctx, actor, e.School, targets)
			if err != nil {
				return preparedReport{}, err
			}
			if !ok {
				return preparedReport{}, community.ErrNotFound
			}
			// Moderation owns the durable report; call it outside local DB transaction/locks.
			rep, err := s.host.Moderation.Report(ctx, actor, key, e.Object, in)
			if err != nil {
				return preparedReport{}, err
			}
			return preparedReport{entry: e, report: rep}, nil
		},
		func(tx Tx, prep preparedReport) (sdk.ReportReceipt, error) {
			e := prep.entry
			e.Images = nil
			if err := record(tx, actor, e, "reported", Entry{}, false); err != nil {
				return out, err
			}
			return prep.report, nil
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

// InspectModeration is for the moderation content router. Authorized moderators can
// inspect hidden states, owners can inspect their own non-deleted entries to submit
// appeals (with visible=false when unpublished), and reporters get current published targets.
func (s *Service) InspectModeration(ctx context.Context, actor community.Principal, id string) (community.Object, bool, error) {
	kind := EntryKind(id)
	if kind == "" {
		return community.Object{}, false, community.ErrNotFound
	}
	var e Entry
	var parent Entry
	var isMod bool
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(kind, "", id, false)
		if err != nil {
			return err
		}
		if e.Kind == community.Comment {
			parent, _ = tx.Entry(community.Post, e.School, e.ParentID, false)
		}
		return nil
	})
	if err != nil {
		return community.Object{}, false, err
	}
	isMod, err = s.moderator(ctx, actor, e.School)
	if err != nil {
		return community.Object{}, false, err
	}
	if isMod {
		return e.Object, e.State == sdk.StatePublished, nil
	}
	// Allow the author of a hidden/removed entry to inspect metadata for appeal submission
	// while keeping visible strictly equal to StatePublished so authors cannot report hidden items.
	if e.Owner == actor && e.State != sdk.StateDeleted {
		if e.State != sdk.StatePublished {
			return e.Object, false, nil
		}
	}
	if err := s.authorize(ctx, actor, e.School, community.Read); err != nil {
		return community.Object{}, false, err
	}
	if e.State != sdk.StatePublished {
		return community.Object{}, false, community.ErrNotFound
	}
	if e.Kind == community.Comment {
		if parent.State != sdk.StatePublished {
			return community.Object{}, false, community.ErrNotFound
		}
		var localOK bool
		if err := s.repo.Transaction(ctx, func(tx Tx) error {
			var err error
			localOK, err = s.localTargetsVisible(tx, e.School, parent.TargetReferences())
			return err
		}); err != nil {
			return community.Object{}, false, err
		}
		if !localOK {
			return community.Object{}, false, community.ErrNotFound
		}
		extOK, err := s.externalTargetsVisible(ctx, actor, e.School, parent.TargetReferences())
		if err != nil {
			return community.Object{}, false, err
		}
		if !extOK {
			return community.Object{}, false, community.ErrNotFound
		}
		return e.Object, true, nil
	}
	var localOK bool
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		localOK, err = s.localTargetsVisible(tx, e.School, e.TargetReferences())
		return err
	}); err != nil {
		return community.Object{}, false, err
	}
	if !localOK {
		return community.Object{}, false, community.ErrNotFound
	}
	extOK, err := s.externalTargetsVisible(ctx, actor, e.School, e.TargetReferences())
	if err != nil {
		return community.Object{}, false, err
	}
	if !extOK {
		return community.Object{}, false, community.ErrNotFound
	}
	return e.Object, true, nil
}

// GetAdminEntry returns full moderation inspection details for a community post,
// comment, or Boya material in any state. Requires community.Moderate in the entry's school
// and preserves anonymity for anonymous entries.
func (s *Service) GetAdminEntry(ctx context.Context, actor community.Principal, id string) (sdk.AdminEntry, error) {
	var out sdk.AdminEntry
	kind := EntryKind(id)
	if !validID(id) || kind == "" {
		return out, community.ErrInput
	}
	var e Entry
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(kind, "", id, false)
		return err
	}); err != nil {
		return out, err
	}
	if err := s.authorize(ctx, actor, e.School, community.Moderate); err != nil {
		return out, err
	}
	authors, err := s.resolveAuthors(ctx, []Entry{e})
	if err != nil {
		return out, err
	}
	author := buildAuthorView(actor, e, authors)
	out = sdk.AdminEntry{
		Id:        e.ID,
		Kind:      sdk.AdminEntryKind(e.Kind),
		SchoolId:  e.School,
		State:     e.State,
		Revision:  e.Revision,
		Anonymous: e.Anonymous,
		Author:    author,
		CreatedAt: e.CreatedAt,
		UpdatedAt: e.UpdatedAt,
	}
	if e.ParentID != "" {
		out.ParentId = new(e.ParentID)
	}
	if e.Title != "" {
		out.Title = new(e.Title)
	}
	if e.Body != "" {
		out.Body = new(e.Body)
	}
	if len(e.Tags) > 0 {
		tags := append([]string(nil), e.Tags...)
		out.Tags = &tags
	}
	switch e.Kind {
	case community.Post:
		out.Zone = new(e.Zone)
		out.Channel = new(e.Channel)
		out.LinkedTarget = e.Target
		images, err := s.imageView(ctx, actor, e)
		if err != nil {
			return sdk.AdminEntry{}, err
		}
		out.Images = &images
		if e.Aid != nil {
			aid := sdk.MutualAid(*e.Aid)
			out.MutualAid = &aid
		}
	case community.BoyaMaterial:
		if len(e.AttendanceTags) > 0 {
			tags := append([]sdk.BoyaAttendanceTag(nil), e.AttendanceTags...)
			out.AttendanceTags = &tags
		}
		checkIn, err := s.boyaAttachmentView(ctx, actor, e.Object, e.CheckInAttachment)
		if err != nil {
			return sdk.AdminEntry{}, err
		}
		checkOut, err := s.boyaAttachmentView(ctx, actor, e.Object, e.CheckOutAttachment)
		if err != nil {
			return sdk.AdminEntry{}, err
		}
		out.CheckInAttachment = checkIn
		out.CheckOutAttachment = checkOut
		images, err := s.imageView(ctx, actor, e)
		if err != nil {
			return sdk.AdminEntry{}, err
		}
		out.Images = &images
	}
	return out, nil
}

func (s *Service) transition(tx Tx, actor community.Principal, old Entry, state sdk.State, action string) error {
	e := old
	e.State, e.Revision, e.UpdatedAt = state, old.Revision+1, now()
	var retired Entry
	// Keep media publication bindings active across all recoverable moderation states
	// (StateRestricted, StateRemoved) so moderators can inspect appeals and restore
	// without hitting terminal(v) 409 conflicts. Only author-permanent StateDeleted
	// (and account closure) retires media publications for physical cleanup.
	retainMedia := func(v sdk.State) bool {
		return v == sdk.StatePendingReview || v == sdk.StatePublished || v == sdk.StateRestricted || v == sdk.StateRemoved
	}
	if retainMedia(old.State) && !retainMedia(state) {
		retired = old
	}
	if !retainMedia(old.State) && retainMedia(state) {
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

var moderationDecisionActor = community.Principal{
	Issuer:  "urn:stuhelper:community-moderation",
	Subject: "decision",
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
	// Scope idempotency strictly to (school, decision.ID) rather than the retrying moderator
	// so cross-admin retries of an already-applied decision replay cleanly instead of 409ing.
	_, err := mutatePrepared(ctx, s, writeKey(moderationDecisionActor, initial.School, d.ID), "moderation", d.ObjectID, d,
		func() (struct{}, error) {
			state := decisionState(initial.State, d.Action)
			if state != sdk.StatePublished {
				return struct{}{}, nil
			}
			targets := initial.TargetReferences()
			if initial.Kind == community.Comment {
				var parent Entry
				if err := s.repo.Transaction(ctx, func(tx Tx) error {
					var err error
					parent, err = tx.Entry(community.Post, initial.School, initial.ParentID, false)
					return err
				}); err != nil {
					return struct{}{}, err
				}
				if parent.State != sdk.StatePublished {
					return struct{}{}, community.ErrNotFound
				}
				targets = parent.TargetReferences()
			}
			ok, err := s.externalTargetsVisible(ctx, initial.Owner, initial.School, targets)
			if err != nil {
				return struct{}{}, err
			}
			if !ok {
				return struct{}{}, community.ErrNotFound
			}
			return struct{}{}, nil
		},
		func(tx Tx, _ struct{}) (struct{}, error) {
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
				if e.Kind == community.Comment {
					parent, err := tx.Entry(community.Post, e.School, e.ParentID, false)
					if err != nil {
						return out, err
					}
					if parent.State != sdk.StatePublished {
						return out, community.ErrNotFound
					}
					ok, err := s.localTargetsVisible(tx, e.School, parent.TargetReferences())
					if err != nil {
						return out, err
					}
					if !ok {
						return out, community.ErrNotFound
					}
				} else {
					ok, err := s.localTargetsVisible(tx, e.School, e.TargetReferences())
					if err != nil {
						return out, err
					}
					if !ok {
						return out, community.ErrNotFound
					}
				}
			}
			return out, s.transition(tx, actor, e, state, "moderation."+d.Action)
		})
	return err
}

// AnonymizeOwner idempotently anonymizes all community posts, comments, Boya materials,
// and reactions owned by owner during account closure, deletes pending items and receipts,
// strips mutual_aid contact_hint, and enqueues RetiredImages release for all media references.
func (s *Service) AnonymizeOwner(ctx context.Context, owner community.Principal, closureID string) error {
	if owner.Issuer == "" || owner.Subject == "" || !validID(closureID) {
		return community.ErrInput
	}
	replacement := community.Principal{
		Issuer:  "urn:stuhelper:closed",
		Subject: "closed:" + closureID,
	}
	at := now()
	return s.repo.Transaction(ctx, func(tx Tx) error {
		res, err := tx.CloseOwner(closureID, owner, replacement, at)
		if err != nil || res.AlreadyProcessed {
			return err
		}
		for _, item := range res.Retired {
			ev := Event{
				ID:              token("e"),
				School:          item.School,
				ObjectID:        item.ObjectID,
				Kind:            item.Kind,
				Action:          "closure.anonymized",
				Revision:        item.Revision,
				At:              at,
				RetiredRevision: item.RetiredRevision,
				RetiredImages:   item.RetiredImages,
			}
			if err := tx.Audit(Audit{
				ID: ev.ID, Actor: replacement, School: item.School,
				ObjectID: item.ObjectID, Action: ev.Action, Result: "success",
				Revision: item.Revision, At: at,
			}); err != nil {
				return err
			}
			if err := tx.Enqueue(ev); err != nil {
				return err
			}
		}
		return nil
	})
}

// AuthorizeMedia rechecks the owning business record for every media read.
// Moderators in the entry's school may inspect media for pending_review, published,
// restricted, and removed entries without requiring student campus read eligibility.
func (s *Service) AuthorizeMedia(ctx context.Context, actor community.Principal, id, version string, mediaRevision int64) error {
	kind := EntryKind(id)
	if kind == "" {
		return community.ErrNotFound
	}
	var e Entry
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		e, err = tx.Entry(kind, "", id, false)
		return err
	}); err != nil {
		return err
	}
	if e.MediaRevision != mediaRevision || !slices.Contains(e.Images, version) {
		return community.ErrNotFound
	}
	isMod, err := s.moderator(ctx, actor, e.School)
	if err != nil {
		return err
	}
	if isMod {
		if e.State == sdk.StateDeleted {
			return community.ErrNotFound
		}
		return nil
	}
	if err := s.authorize(ctx, actor, e.School, community.Read); err != nil {
		return err
	}
	ok, err := s.canView(ctx, actor, e)
	if err != nil {
		return err
	}
	if !ok {
		return community.ErrNotFound
	}
	var localOK bool
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		localOK, err = s.localTargetsVisible(tx, e.School, e.TargetReferences())
		return err
	}); err != nil {
		return err
	}
	if !localOK {
		return community.ErrNotFound
	}
	extOK, err := s.externalTargetsVisible(ctx, actor, e.School, e.TargetReferences())
	if err != nil {
		return err
	}
	if !extOK {
		return community.ErrNotFound
	}
	return nil
}
