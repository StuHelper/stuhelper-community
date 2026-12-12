package posts

import (
	"context"
	"errors"
	"strings"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

type NotificationReference struct {
	Kind community.Kind
	ID   string
}

type NotificationTitle struct {
	Title, ContextID string
}

// NotificationTitles projects only current, published contents that the
// recipient can still access. No notification uses a stored title snapshot.
func (s *Service) NotificationTitles(ctx context.Context, recipient community.Principal, refs []NotificationReference) (map[string]NotificationTitle, error) {
	if len(refs) > 100 {
		return nil, community.ErrInput
	}
	bySchool := make(map[string][]Entry)
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		for _, ref := range refs {
			if ref.Kind != EntryKind(ref.ID) {
				continue
			}
			e, err := readEntryContext(tx, ref.Kind, "", ref.ID)
			if errors.Is(err, community.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if e.State != sdk.StatePublished {
				continue
			}
			bySchool[e.School] = append(bySchool[e.School], e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	items := make(map[string]NotificationTitle, len(refs))
	for school, entries := range bySchool {
		if err := s.authorize(ctx, recipient, school, community.Read); err != nil {
			if errors.Is(err, community.ErrForbidden) || errors.Is(err, community.ErrUnauthenticated) {
				continue
			}
			return nil, err
		}
		if err := s.resolveTargets(ctx, recipient, school, entries); err != nil {
			return nil, err
		}
		for _, e := range entries {
			if !e.TargetUnavailable {
				items[e.ID] = NotificationTitle{Title: strings.Join(strings.Fields(e.Title), " "), ContextID: e.ParentID}
			}
		}
	}
	return items, nil
}
