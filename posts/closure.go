package posts

import (
	"context"
	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/StuHelper/stuhelper-platform/account"
)

type ClosureEntry struct {
	Kind       community.Kind
	School, ID string
}

// CloseOwner serializes closure with publication, edits, reactions and retries.
// Only the random label is retained on previously attributed discussions.
func (s *Service) CloseOwner(ctx context.Context, owner community.Principal, closureID string) error {
	if owner.Subject == "" || owner.Issuer == "" || closureID == "" {
		return community.ErrInput
	}
	return s.repo.Transaction(ctx, func(tx Tx) error {
		refs, claimed, err := tx.BeginClosure(owner, closureID)
		if err != nil || !claimed {
			return err
		}
		for _, ref := range refs {
			old, err := tx.Entry(ref.Kind, ref.School, ref.ID, true)
			if err != nil {
				return err
			}
			current := old
			if current.Zone == sdk.ZoneMutualAid || current.Channel == sdk.ChannelMarket || current.State != sdk.StatePublished {
				current.State = sdk.StateDeleted
			}
			current.Images = nil
			if current.Aid != nil {
				aid := *current.Aid
				aid.ContactHint = nil
				current.Aid = &aid
			}
			current.Revision++
			current.UpdatedAt = now()
			if len(old.Images) > 0 {
				current.MediaRevision++
			}
			if err := tx.UpdateEntry(current); err != nil {
				return err
			}
			if err := applyCounts(tx, old, current); err != nil {
				return err
			}
			if err := record(tx, owner, current, "owner_closed", old, false); err != nil {
				return err
			}
		}
		return tx.FinishClosure(owner, account.ClosedNickname(closureID))
	})
}
