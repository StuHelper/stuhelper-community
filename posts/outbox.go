package posts

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
)

// Worker drains the outbox while the host module is enabled.
type Worker struct {
	Service *Service
	OnError func(error)

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *Worker) Start(context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done != nil {
		select {
		case <-w.done:
		default:
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	w.cancel, w.done = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			call, finish := context.WithTimeout(ctx, 25*time.Second)
			err := w.Service.Deliver(call, 30)
			finish()
			if err != nil && ctx.Err() == nil && w.OnError != nil {
				w.OnError(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

func (w *Worker) Stop(ctx context.Context) error {
	w.mu.Lock()
	cancel, done := w.cancel, w.done
	w.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Deliver relays at most one batch using the platform transactional outbox.
// Failures defer the affected event with backoff while succeeding events are marked delivered.
func (s *Service) Deliver(ctx context.Context, limit int) error {
	if limit < 1 || limit > 100 {
		return community.ErrInput
	}
	_, err := s.repo.RelayOutbox(ctx, limit, func(callCtx context.Context, event Event) error {
		call, cancel := context.WithTimeout(callCtx, 12*time.Second)
		defer cancel()
		return s.deliver(call, event)
	})
	return err
}

// DeliverEvent delivers a single outbox event for host relay integration (e.g. relayapp).
func (s *Service) DeliverEvent(ctx context.Context, event Event) error {
	return s.deliver(ctx, event)
}

// PruneDeliveredOutbox removes delivered outbox events older than before via the
// schema's SECURITY DEFINER prune_delivered_outbox function.
func (s *Service) PruneDeliveredOutbox(ctx context.Context, before time.Time, limit int) (int64, error) {
	return s.repo.PruneDeliveredOutbox(ctx, before, limit)
}

// PruneExpiredReceipts removes aged idempotency receipts in bounded batches.
func (s *Service) PruneExpiredReceipts(ctx context.Context, before time.Time, limit int) (int64, error) {
	return s.repo.PruneExpiredReceipts(ctx, before, limit)
}

func (s *Service) deliver(ctx context.Context, event Event) error {
	if !event.Track && !event.Notify && !event.Media && len(event.RetiredImages) == 0 {
		return nil
	}
	var item, post Entry
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		var err error
		item, err = tx.Entry(event.Kind, event.School, event.ObjectID, false)
		if err != nil {
			return err
		}
		if event.Notify {
			post, err = tx.Entry(community.Post, event.School, item.ParentID, false)
		}
		return err
	}); err != nil {
		return err
	}
	current := item.Revision == event.Revision
	change := community.MediaChange{EventID: event.ID, Current: item.Object, RetiredRevision: event.RetiredRevision, RetiredImages: event.RetiredImages}
	if current && event.Media {
		change.Images = item.Images
	}
	if len(change.Images) > 0 || len(change.RetiredImages) > 0 {
		if err := s.host.Media.SyncImages(ctx, change); err != nil {
			return err
		}
	}
	if !current {
		return nil
	}
	if event.Track && item.State == sdk.StatePendingReview {
		if err := s.host.Moderation.Track(ctx, event.ID, item.Object); err != nil {
			return err
		}
	}
	if !event.Notify || s.host.Notifications == nil || item.State != sdk.StatePublished || post.State != sdk.StatePublished || item.Owner == post.Owner {
		return nil
	}
	if err := s.authorize(ctx, post.Owner, post.School, community.Read); err != nil {
		if errors.Is(err, community.ErrForbidden) || errors.Is(err, community.ErrUnauthenticated) {
			return nil
		}
		return err
	}
	if err := s.repo.Transaction(ctx, func(tx Tx) error {
		_, err := s.publishedParent(ctx, tx, post.Owner, post.School, post.ID, false)
		return err
	}); err != nil {
		if errors.Is(err, community.ErrNotFound) {
			return nil
		}
		return err
	}
	return s.host.Notifications.NotifyReply(ctx, community.ReplyNotice{
		EventID: event.ID, PostID: post.ID, Revision: event.Revision, At: event.At, Recipient: post.Owner,
		Presentation: community.ReplyPresentation{PostID: post.ID, CommentID: item.ID},
	})
}
