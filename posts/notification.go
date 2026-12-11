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
	items := make(map[string]NotificationTitle, len(refs))
	err := s.repo.Transaction(ctx, func(tx Tx) error {
		for _, ref := range refs {
			if ref.Kind != EntryKind(ref.ID) {
				continue
			}
			e, err := tx.Entry(ref.Kind, "", ref.ID, false)
			if errors.Is(err, community.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if e.State != sdk.StatePublished {
				continue
			}
			if err := s.authorize(ctx, recipient, e.School, community.Read); err != nil {
				if errors.Is(err, community.ErrForbidden) || errors.Is(err, community.ErrUnauthenticated) {
					continue
				}
				return err
			}
			title, contextID := e.Title, e.ParentID
			if e.Kind == community.Comment {
				parent, err := s.publishedParent(ctx, tx, recipient, e.School, e.ParentID, false)
				if errors.Is(err, community.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				title = parent.Title
			} else if err := s.checkParents(ctx, tx, recipient, e); err != nil {
				if errors.Is(err, community.ErrNotFound) {
					continue
				}
				return err
			}
			items[ref.ID] = NotificationTitle{Title: strings.Join(strings.Fields(title), " "), ContextID: contextID}
		}
		return nil
	})
	return items, err
}
