package postgres

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/posts/postgres/internal/db"
	"github.com/StuHelper/stuhelper-platform/account"
)

func closureHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func (t *transaction) lockOwner(owner community.Principal) (string, error) {
	key := closureHash(account.Principal{Issuer: owner.Issuer, Subject: owner.Subject}.Key())
	return key, dbError(t.q.LockReceipt(t.ctx, "community-owner:"+key))
}
func (t *transaction) RequireOpenOwner(owner community.Principal) error {
	key, err := t.lockOwner(owner)
	if err != nil {
		return err
	}
	closed, err := t.q.CheckClosedOwner(t.ctx, key)
	if err != nil {
		return dbError(err)
	}
	if closed {
		return community.ErrForbidden
	}
	return nil
}

func (t *transaction) BeginClosure(owner community.Principal, id string) ([]posts.ClosureEntry, bool, error) {
	key, err := t.lockOwner(owner)
	if err != nil {
		return nil, false, err
	}
	hash := closureHash(id)
	inserted, err := t.q.ClaimClosure(t.ctx, db.ClaimClosureParams{OwnerHash: key, ClosureHash: hash})
	if err != nil {
		return nil, false, dbError(err)
	}
	if inserted == 0 {
		prior, err := t.q.GetClosureHash(t.ctx, key)
		if err != nil {
			return nil, false, dbError(err)
		}
		if prior != hash {
			return nil, false, community.ErrConflict
		}
		return nil, false, nil
	}
	rows, err := t.q.ListOwnerEntries(t.ctx, db.ListOwnerEntriesParams{AuthorIssuer: owner.Issuer, AuthorSubject: owner.Subject})
	if err != nil {
		return nil, false, dbError(err)
	}
	refs := make([]posts.ClosureEntry, len(rows))
	for i, row := range rows {
		refs[i] = posts.ClosureEntry{Kind: community.Kind(row.Kind), ID: row.ID, School: row.SchoolID}
	}
	return refs, true, nil
}

func (t *transaction) FinishClosure(owner community.Principal, label string) error {
	args := db.AnonymizePostsParams{AuthorIssuer: owner.Issuer, AuthorSubject: owner.Subject, Column3: label}
	if err := t.q.AnonymizePosts(t.ctx, args); err != nil {
		return dbError(err)
	}
	if err := t.q.AnonymizeComments(t.ctx, db.AnonymizeCommentsParams(args)); err != nil {
		return dbError(err)
	}
	if err := t.q.AnonymizeMaterials(t.ctx, db.AnonymizeMaterialsParams(args)); err != nil {
		return dbError(err)
	}
	actor := db.ListOwnerReactionsParams{ActorIssuer: owner.Issuer, ActorSubject: owner.Subject}
	reactions, err := t.q.ListOwnerReactions(t.ctx, actor)
	if err != nil {
		return dbError(err)
	}
	for _, r := range reactions {
		post, err := t.Entry(community.Post, r.SchoolID, r.PostID, true)
		if err != nil {
			return err
		}
		if _, _, err = t.SetReaction(post, owner, posts.Reaction(r.Action), false); err != nil {
			return err
		}
	}
	return dbError(t.q.ClearOwnerReceipts(t.ctx, db.ClearOwnerReceiptsParams(actor)))
}
