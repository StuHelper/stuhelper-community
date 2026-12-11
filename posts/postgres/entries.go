package postgres

import (
	"encoding/json"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/posts/postgres/internal/db"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func nonNilSlice(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

func marshalNullableJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func postEntryFromRow(
	id, school, authorIssuer, authorSubject, state string,
	revision int64,
	createdAt, updatedAt pgtype.Timestamptz,
	anonymous bool,
	zone, channel, title, body string,
	tags, images []string,
	mediaRevision int64,
	linkedTarget, mutualAid []byte,
	likeCount, collectCount, commentCount int32,
	boyaCourseID string,
) (posts.Entry, error) {
	e := posts.Entry{
		Object: community.Object{
			ID:            id,
			School:        school,
			Kind:          community.Post,
			Owner:         community.Principal{Issuer: authorIssuer, Subject: authorSubject},
			Revision:      revision,
			MediaRevision: mediaRevision,
			State:         sdk.State(state),
		},
		CreatedAt:    createdAt.Time.UTC(),
		UpdatedAt:    updatedAt.Time.UTC(),
		ParentID:     boyaCourseID,
		Zone:         sdk.Zone(zone),
		Channel:      sdk.Channel(channel),
		Title:        title,
		Body:         body,
		Tags:         nonNilSlice(tags),
		Images:       nonNilSlice(images),
		Anonymous:    anonymous,
		LikeCount:    int(likeCount),
		CollectCount: int(collectCount),
		CommentCount: int(commentCount),
	}
	if len(linkedTarget) > 0 {
		if err := json.Unmarshal(linkedTarget, &e.Target); err != nil {
			return e, dbError(err)
		}
	}
	if len(mutualAid) > 0 {
		if err := json.Unmarshal(mutualAid, &e.Aid); err != nil {
			return e, dbError(err)
		}
	}
	return e, nil
}

func commentEntryFromRow(
	id, school, authorIssuer, authorSubject, state string,
	revision int64,
	createdAt, updatedAt pgtype.Timestamptz,
	anonymous bool,
	postID, body string,
) posts.Entry {
	return posts.Entry{
		Object: community.Object{
			ID:       id,
			School:   school,
			Kind:     community.Comment,
			Owner:    community.Principal{Issuer: authorIssuer, Subject: authorSubject},
			Revision: revision,
			State:    sdk.State(state),
		},
		CreatedAt: createdAt.Time.UTC(),
		UpdatedAt: updatedAt.Time.UTC(),
		ParentID:  postID,
		Body:      body,
		Anonymous: anonymous,
	}
}

func materialEntryFromRow(
	id, school, authorIssuer, authorSubject, state string,
	revision int64,
	createdAt, updatedAt pgtype.Timestamptz,
	anonymous bool,
	boyaCourseID, title, description string,
	tags, images []string,
	mediaRevision int64,
	attendanceTags []byte,
	checkInQrPayload, checkInImage, checkOutQrPayload, checkOutImage string,
) (posts.Entry, error) {
	e := posts.Entry{
		Object: community.Object{
			ID:            id,
			School:        school,
			Kind:          community.BoyaMaterial,
			Owner:         community.Principal{Issuer: authorIssuer, Subject: authorSubject},
			Revision:      revision,
			MediaRevision: mediaRevision,
			State:         sdk.State(state),
		},
		CreatedAt:          createdAt.Time.UTC(),
		UpdatedAt:          updatedAt.Time.UTC(),
		ParentID:           boyaCourseID,
		Title:              title,
		Body:               description,
		Tags:               nonNilSlice(tags),
		Images:             nonNilSlice(images),
		Anonymous:          anonymous,
		CheckInAttachment:  posts.BoyaAttachment{QrPayload: checkInQrPayload, Image: checkInImage},
		CheckOutAttachment: posts.BoyaAttachment{QrPayload: checkOutQrPayload, Image: checkOutImage},
	}
	if len(attendanceTags) > 0 {
		if err := json.Unmarshal(attendanceTags, &e.AttendanceTags); err != nil {
			return e, dbError(err)
		}
	}
	return e, nil
}

func (t *transaction) Entry(kind community.Kind, school, id string, lock bool) (posts.Entry, error) {
	switch kind {
	case community.Post:
		switch {
		case school != "" && lock:
			r, err := t.q.GetPostForUpdate(t.ctx, db.GetPostForUpdateParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return postEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.Zone, r.Channel, r.Title, r.Body, r.Tags, r.Images, r.MediaRevision, r.LinkedTarget, r.MutualAid, r.LikeCount, r.CollectCount, r.CommentCount, r.BoyaCourseID)
		case school != "":
			r, err := t.q.GetPost(t.ctx, db.GetPostParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return postEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.Zone, r.Channel, r.Title, r.Body, r.Tags, r.Images, r.MediaRevision, r.LinkedTarget, r.MutualAid, r.LikeCount, r.CollectCount, r.CommentCount, r.BoyaCourseID)
		case lock:
			r, err := t.q.GetPostByIDForUpdate(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return postEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.Zone, r.Channel, r.Title, r.Body, r.Tags, r.Images, r.MediaRevision, r.LinkedTarget, r.MutualAid, r.LikeCount, r.CollectCount, r.CommentCount, r.BoyaCourseID)
		default:
			r, err := t.q.GetPostByID(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return postEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.Zone, r.Channel, r.Title, r.Body, r.Tags, r.Images, r.MediaRevision, r.LinkedTarget, r.MutualAid, r.LikeCount, r.CollectCount, r.CommentCount, r.BoyaCourseID)
		}
	case community.Comment:
		switch {
		case school != "" && lock:
			r, err := t.q.GetCommentForUpdate(t.ctx, db.GetCommentForUpdateParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return commentEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous, r.PostID, r.Body), nil
		case school != "":
			r, err := t.q.GetComment(t.ctx, db.GetCommentParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return commentEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous, r.PostID, r.Body), nil
		case lock:
			r, err := t.q.GetCommentByIDForUpdate(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return commentEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous, r.PostID, r.Body), nil
		default:
			r, err := t.q.GetCommentByID(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return commentEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous, r.PostID, r.Body), nil
		}
	case community.BoyaMaterial:
		switch {
		case school != "" && lock:
			r, err := t.q.GetBoyaMaterialForUpdate(t.ctx, db.GetBoyaMaterialForUpdateParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return materialEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.BoyaCourseID, r.Title, r.Description, r.Tags, r.Images, r.MediaRevision, r.AttendanceTags, r.CheckInQrPayload, r.CheckInImage, r.CheckOutQrPayload, r.CheckOutImage)
		case school != "":
			r, err := t.q.GetBoyaMaterial(t.ctx, db.GetBoyaMaterialParams{ID: id, SchoolID: school})
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return materialEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.BoyaCourseID, r.Title, r.Description, r.Tags, r.Images, r.MediaRevision, r.AttendanceTags, r.CheckInQrPayload, r.CheckInImage, r.CheckOutQrPayload, r.CheckOutImage)
		case lock:
			r, err := t.q.GetBoyaMaterialByIDForUpdate(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return materialEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.BoyaCourseID, r.Title, r.Description, r.Tags, r.Images, r.MediaRevision, r.AttendanceTags, r.CheckInQrPayload, r.CheckInImage, r.CheckOutQrPayload, r.CheckOutImage)
		default:
			r, err := t.q.GetBoyaMaterialByID(t.ctx, id)
			if err != nil {
				return posts.Entry{}, dbError(err)
			}
			return materialEntryFromRow(r.ID, r.SchoolID, r.AuthorIssuer, r.AuthorSubject, r.State, r.Revision, r.CreatedAt, r.UpdatedAt, r.Anonymous,
				r.BoyaCourseID, r.Title, r.Description, r.Tags, r.Images, r.MediaRevision, r.AttendanceTags, r.CheckInQrPayload, r.CheckInImage, r.CheckOutQrPayload, r.CheckOutImage)
		}
	default:
		return posts.Entry{}, community.ErrNotFound
	}
}

func scanEntryRow(kind community.Kind, rows pgx.Rows) (posts.Entry, error) {
	var (
		id, school, authorIssuer, authorSubject, state string
		revision                                       int64
		createdAt, updatedAt                           pgtype.Timestamptz
		anonymous                                      bool
	)
	switch kind {
	case community.Post:
		var (
			zone, channel, title, body    string
			tags, images                  []string
			mediaRevision                 int64
			linkedTarget, mutualAid       []byte
			likeCount, collectCount, cCnt int32
			boyaCourseID                  string
		)
		if err := rows.Scan(
			&id, &school, &authorIssuer, &authorSubject, &state, &revision, &createdAt, &updatedAt, &anonymous,
			&zone, &channel, &title, &body, &tags, &images, &mediaRevision, &linkedTarget, &mutualAid,
			&likeCount, &collectCount, &cCnt, &boyaCourseID,
		); err != nil {
			return posts.Entry{}, dbError(err)
		}
		return postEntryFromRow(id, school, authorIssuer, authorSubject, state, revision, createdAt, updatedAt, anonymous,
			zone, channel, title, body, tags, images, mediaRevision, linkedTarget, mutualAid, likeCount, collectCount, cCnt, boyaCourseID)
	case community.Comment:
		var postID, body string
		if err := rows.Scan(
			&id, &school, &authorIssuer, &authorSubject, &state, &revision, &createdAt, &updatedAt, &anonymous,
			&postID, &body,
		); err != nil {
			return posts.Entry{}, dbError(err)
		}
		return commentEntryFromRow(id, school, authorIssuer, authorSubject, state, revision, createdAt, updatedAt, anonymous, postID, body), nil
	case community.BoyaMaterial:
		var (
			boyaCourseID, title, description               string
			tags, images                                   []string
			mediaRevision                                  int64
			attendanceTags                                 []byte
			checkInQR, checkInImg, checkOutQR, checkOutImg string
		)
		if err := rows.Scan(
			&id, &school, &authorIssuer, &authorSubject, &state, &revision, &createdAt, &updatedAt, &anonymous,
			&boyaCourseID, &title, &description, &tags, &images, &mediaRevision,
			&attendanceTags, &checkInQR, &checkInImg, &checkOutQR, &checkOutImg,
		); err != nil {
			return posts.Entry{}, dbError(err)
		}
		return materialEntryFromRow(id, school, authorIssuer, authorSubject, state, revision, createdAt, updatedAt, anonymous,
			boyaCourseID, title, description, tags, images, mediaRevision, attendanceTags, checkInQR, checkInImg, checkOutQR, checkOutImg)
	default:
		return posts.Entry{}, community.ErrInput
	}
}

func (t *transaction) ListEntries(kind community.Kind, f posts.PageFilter) ([]posts.Entry, error) {
	var (
		builder sq.SelectBuilder
		parent  string
	)
	switch kind {
	case community.Post:
		builder = psql.Select(
			"id", "school_id", "author_issuer", "author_subject", "state", "revision", "created_at", "updated_at", "anonymous",
			"zone", "channel", "title", "body", "tags", "images", "media_revision", "linked_target", "mutual_aid",
			"like_count", "collect_count", "comment_count", "coalesce(boya_course_id, '')::text",
		).From("community_posts.posts")
	case community.Comment:
		builder = psql.Select(
			"id", "school_id", "author_issuer", "author_subject", "state", "revision", "created_at", "updated_at", "anonymous",
			"post_id", "body",
		).From("community_posts.comments")
		parent = "post_id"
	case community.BoyaMaterial:
		builder = psql.Select(
			"id", "school_id", "author_issuer", "author_subject", "state", "revision", "created_at", "updated_at", "anonymous",
			"boya_course_id", "title", "description", "tags", "images", "media_revision",
			"attendance_tags", "check_in_qr_payload", "check_in_image", "check_out_qr_payload", "check_out_image",
		).From("community_posts.boya_materials")
		parent = "boya_course_id"
	default:
		return nil, community.ErrInput
	}

	builder = builder.Where(sq.Eq{"school_id": f.School}).
		Where(sq.Eq{"state": []string{"published", "pending_review"}})
	if !f.Moderator {
		builder = builder.Where(sq.Or{
			sq.Eq{"state": "published"},
			sq.And{
				sq.Eq{"author_issuer": f.Actor.Issuer},
				sq.Eq{"author_subject": f.Actor.Subject},
			},
		})
	}
	if parent != "" {
		builder = builder.Where(sq.Eq{parent: f.ParentID})
	}
	if f.Zone != "" {
		builder = builder.Where(sq.Eq{"zone": string(f.Zone)})
	}
	if f.Channel != "" {
		builder = builder.Where(sq.Eq{"channel": string(f.Channel)})
	}
	if f.Status != "" {
		builder = builder.Where(sq.Expr("mutual_aid->>'status' = ?", string(f.Status)))
	}
	if f.Tag != "" {
		builder = builder.Where(sq.Expr("? = ANY(tags)", f.Tag))
	}
	if f.Q != "" {
		builder = builder.Where(sq.Expr("(strpos(lower(title), lower(?)) > 0 OR strpos(lower(body), lower(?)) > 0)", f.Q, f.Q))
	}
	if f.BeforeID != "" {
		builder = builder.Where(sq.Expr("(created_at, id) < (?, ?)", f.Before.UTC(), f.BeforeID))
	}
	builder = builder.OrderBy("created_at DESC, id DESC").Limit(uint64(f.Limit))

	query, args, err := builder.ToSql()
	if err != nil {
		return nil, dbError(err)
	}
	rows, err := t.tx.Query(t.ctx, query, args...)
	if err != nil {
		return nil, dbError(err)
	}
	defer rows.Close()

	items := []posts.Entry{}
	for rows.Next() {
		item, err := scanEntryRow(kind, rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, dbError(rows.Err())
}

func (t *transaction) InsertEntry(e posts.Entry) error {
	switch e.Kind {
	case community.Post:
		var targetRaw, aidRaw []byte
		var err error
		if e.Target != nil {
			if targetRaw, err = marshalNullableJSON(e.Target); err != nil {
				return community.ErrInput
			}
		}
		if e.Aid != nil {
			if aidRaw, err = marshalNullableJSON(e.Aid); err != nil {
				return community.ErrInput
			}
		}
		err = t.q.InsertPost(t.ctx, db.InsertPostParams{
			ID:            e.ID,
			SchoolID:      e.School,
			AuthorIssuer:  e.Owner.Issuer,
			AuthorSubject: e.Owner.Subject,
			Zone:          string(e.Zone),
			Channel:       string(e.Channel),
			Title:         e.Title,
			Body:          e.Body,
			Tags:          nonNilSlice(e.Tags),
			Anonymous:     e.Anonymous,
			State:         string(e.State),
			Revision:      e.Revision,
			Images:        nonNilSlice(e.Images),
			MediaRevision: e.MediaRevision,
			LinkedTarget:  targetRaw,
			MutualAid:     aidRaw,
			Column17:      e.ParentID,
			CreatedAt:     tsParam(e.CreatedAt),
			UpdatedAt:     tsParam(e.UpdatedAt),
		})
		if err == nil {
			t.markMutated(e.School)
		}
		return dbError(err)
	case community.Comment:
		err := t.q.InsertComment(t.ctx, db.InsertCommentParams{
			ID:            e.ID,
			SchoolID:      e.School,
			PostID:        e.ParentID,
			AuthorIssuer:  e.Owner.Issuer,
			AuthorSubject: e.Owner.Subject,
			Body:          e.Body,
			Anonymous:     e.Anonymous,
			State:         string(e.State),
			Revision:      e.Revision,
			CreatedAt:     tsParam(e.CreatedAt),
			UpdatedAt:     tsParam(e.UpdatedAt),
		})
		if err == nil {
			t.markMutated(e.School)
		}
		return dbError(err)
	case community.BoyaMaterial:
		attendanceRaw, err := json.Marshal(e.AttendanceTags)
		if err != nil {
			return community.ErrInput
		}
		err = t.q.InsertBoyaMaterial(t.ctx, db.InsertBoyaMaterialParams{
			ID:                e.ID,
			SchoolID:          e.School,
			BoyaCourseID:      e.ParentID,
			AuthorIssuer:      e.Owner.Issuer,
			AuthorSubject:     e.Owner.Subject,
			Title:             e.Title,
			Description:       e.Body,
			Tags:              nonNilSlice(e.Tags),
			Images:            nonNilSlice(e.Images),
			MediaRevision:     e.MediaRevision,
			Anonymous:         e.Anonymous,
			State:             string(e.State),
			Revision:          e.Revision,
			CreatedAt:         tsParam(e.CreatedAt),
			UpdatedAt:         tsParam(e.UpdatedAt),
			AttendanceTags:    attendanceRaw,
			CheckInQrPayload:  e.CheckInAttachment.QrPayload,
			CheckInImage:      e.CheckInAttachment.Image,
			CheckOutQrPayload: e.CheckOutAttachment.QrPayload,
			CheckOutImage:     e.CheckOutAttachment.Image,
		})
		if err == nil {
			t.markMutated(e.School)
		}
		return dbError(err)
	default:
		return community.ErrInput
	}
}

func (t *transaction) UpdateEntry(e posts.Entry) error {
	switch e.Kind {
	case community.Post:
		var targetRaw, aidRaw []byte
		var err error
		if e.Target != nil {
			if targetRaw, err = marshalNullableJSON(e.Target); err != nil {
				return community.ErrInput
			}
		}
		if e.Aid != nil {
			if aidRaw, err = marshalNullableJSON(e.Aid); err != nil {
				return community.ErrInput
			}
		}
		n, err := t.q.UpdatePost(t.ctx, db.UpdatePostParams{
			SchoolID:      e.School,
			ID:            e.ID,
			Title:         e.Title,
			Body:          e.Body,
			Tags:          nonNilSlice(e.Tags),
			Anonymous:     e.Anonymous,
			State:         string(e.State),
			Revision:      e.Revision,
			Images:        nonNilSlice(e.Images),
			MediaRevision: e.MediaRevision,
			LinkedTarget:  targetRaw,
			MutualAid:     aidRaw,
			Column13:      e.ParentID,
			UpdatedAt:     tsParam(e.UpdatedAt),
			Revision_2:    e.Revision - 1,
		})
		if err := requireOne(n, err); err != nil {
			return err
		}
		t.markMutated(e.School)
		return nil
	case community.Comment:
		n, err := t.q.UpdateComment(t.ctx, db.UpdateCommentParams{
			SchoolID:   e.School,
			ID:         e.ID,
			State:      string(e.State),
			Revision:   e.Revision,
			UpdatedAt:  tsParam(e.UpdatedAt),
			Revision_2: e.Revision - 1,
		})
		if err := requireOne(n, err); err != nil {
			return err
		}
		t.markMutated(e.School)
		return nil
	case community.BoyaMaterial:
		n, err := t.q.UpdateBoyaMaterial(t.ctx, db.UpdateBoyaMaterialParams{
			SchoolID:      e.School,
			ID:            e.ID,
			State:         string(e.State),
			Revision:      e.Revision,
			UpdatedAt:     tsParam(e.UpdatedAt),
			MediaRevision: e.MediaRevision,
			Revision_2:    e.Revision - 1,
		})
		if err := requireOne(n, err); err != nil {
			return err
		}
		t.markMutated(e.School)
		return nil
	default:
		return community.ErrInput
	}
}

func (t *transaction) AdjustComments(school, post string, delta int) error {
	n, err := t.q.AdjustPostComments(t.ctx, db.AdjustPostCommentsParams{
		SchoolID:     school,
		ID:           post,
		CommentCount: int32(delta),
	})
	if err := requireOne(n, err); err != nil {
		return err
	}
	t.markMutated(school)
	return nil
}

func (t *transaction) SetReaction(e posts.Entry, p community.Principal, action posts.Reaction, active bool) (count int, changed bool, err error) {
	var n int64
	delta := int32(-1)
	if active {
		delta = 1
		n, err = t.q.InsertReaction(t.ctx, db.InsertReactionParams{
			SchoolID:     e.School,
			PostID:       e.ID,
			ActorIssuer:  p.Issuer,
			ActorSubject: p.Subject,
			Action:       string(action),
		})
	} else {
		n, err = t.q.DeleteReaction(t.ctx, db.DeleteReactionParams{
			SchoolID:     e.School,
			PostID:       e.ID,
			ActorIssuer:  p.Issuer,
			ActorSubject: p.Subject,
			Action:       string(action),
		})
	}
	if err != nil {
		return 0, false, dbError(err)
	}
	count = e.LikeCount
	if action == posts.Collect {
		count = e.CollectCount
	}
	if n == 0 {
		return count, false, nil
	}
	var updated int32
	if action == posts.Collect {
		updated, err = t.q.AdjustPostCollectCount(t.ctx, db.AdjustPostCollectCountParams{
			SchoolID:     e.School,
			ID:           e.ID,
			CollectCount: delta,
		})
	} else {
		updated, err = t.q.AdjustPostLikeCount(t.ctx, db.AdjustPostLikeCountParams{
			SchoolID:  e.School,
			ID:        e.ID,
			LikeCount: delta,
		})
	}
	if err != nil {
		return 0, false, dbError(err)
	}
	t.markMutated(e.School)
	return int(updated), true, nil
}

func (t *transaction) ReactionState(e posts.Entry, p community.Principal) (bool, bool, error) {
	row, err := t.q.GetReactionState(t.ctx, db.GetReactionStateParams{
		SchoolID:     e.School,
		PostID:       e.ID,
		ActorIssuer:  p.Issuer,
		ActorSubject: p.Subject,
	})
	if err != nil {
		return false, false, dbError(err)
	}
	return row.Liked, row.Collected, nil
}

func (t *transaction) ViewerReactions(school string, postIDs []string, p community.Principal) (map[string]posts.ReactionState, error) {
	out := make(map[string]posts.ReactionState, len(postIDs))
	if len(postIDs) == 0 {
		return out, nil
	}
	rows, err := t.q.ListViewerReactionsByPosts(t.ctx, db.ListViewerReactionsByPostsParams{
		SchoolID:     school,
		Column2:      postIDs,
		ActorIssuer:  p.Issuer,
		ActorSubject: p.Subject,
	})
	if err != nil {
		return nil, dbError(err)
	}
	for _, r := range rows {
		out[r.PostID] = posts.ReactionState{Liked: r.Liked, Collected: r.Collected}
	}
	return out, nil
}

func (t *transaction) CountActiveBoyaMaterialsByOwner(school, courseID string, owner community.Principal) (int64, error) {
	n, err := t.q.CountActiveBoyaMaterialsByOwner(t.ctx, db.CountActiveBoyaMaterialsByOwnerParams{
		SchoolID:      school,
		BoyaCourseID:  courseID,
		AuthorIssuer:  owner.Issuer,
		AuthorSubject: owner.Subject,
	})
	if err != nil {
		return 0, dbError(err)
	}
	return n, nil
}

func (t *transaction) CloseOwner(closureID string, owner, replacement community.Principal, at time.Time) (posts.ClosureResult, error) {
	inserted, err := t.q.InsertClosedOwner(t.ctx, db.InsertClosedOwnerParams{
		ClosureID:    closureID,
		OwnerIssuer:  owner.Issuer,
		OwnerSubject: owner.Subject,
		ClosedAt:     tsParam(at),
	})
	if err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	if inserted == 0 {
		return posts.ClosureResult{AlreadyProcessed: true}, nil
	}

	var result posts.ClosureResult
	ownerPosts, err := t.q.ListOwnerPostsForClosure(t.ctx, db.ListOwnerPostsForClosureParams{
		AuthorIssuer:  owner.Issuer,
		AuthorSubject: owner.Subject,
	})
	if err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	for _, p := range ownerPosts {
		t.markMutated(p.SchoolID)
		if len(p.Images) > 0 && p.State != string(sdk.StateDeleted) {
			imgs := append([]string(nil), p.Images...)
			result.Retired = append(result.Retired, posts.RetiredMedia{
				ObjectID:        p.ID,
				School:          p.SchoolID,
				Kind:            community.Post,
				Revision:        p.Revision + 1,
				RetiredRevision: p.MediaRevision,
				RetiredImages:   imgs,
			})
		}
	}

	ownerMaterials, err := t.q.ListOwnerBoyaMaterialsForClosure(t.ctx, db.ListOwnerBoyaMaterialsForClosureParams{
		AuthorIssuer:  owner.Issuer,
		AuthorSubject: owner.Subject,
	})
	if err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	for _, m := range ownerMaterials {
		t.markMutated(m.SchoolID)
		if len(m.Images) > 0 && m.State != string(sdk.StateDeleted) {
			imgs := append([]string(nil), m.Images...)
			result.Retired = append(result.Retired, posts.RetiredMedia{
				ObjectID:        m.ID,
				School:          m.SchoolID,
				Kind:            community.BoyaMaterial,
				Revision:        m.Revision + 1,
				RetiredRevision: m.MediaRevision,
				RetiredImages:   imgs,
			})
			if m.State == string(sdk.StatePublished) && m.BoyaCourseID != "" {
				if err := t.AdjustCourse(m.SchoolID, m.BoyaCourseID, 0, -len(m.Images)); err != nil {
					return posts.ClosureResult{}, err
				}
			}
		}
	}

	ts := tsParam(at)
	if err := t.q.AnonymizeOwnerPosts(t.ctx, db.AnonymizeOwnerPostsParams{
		AuthorIssuer:    owner.Issuer,
		AuthorSubject:   owner.Subject,
		AuthorIssuer_2:  replacement.Issuer,
		AuthorSubject_2: replacement.Subject,
		UpdatedAt:       ts,
	}); err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	if err := t.q.AnonymizeOwnerComments(t.ctx, db.AnonymizeOwnerCommentsParams{
		AuthorIssuer:    owner.Issuer,
		AuthorSubject:   owner.Subject,
		AuthorIssuer_2:  replacement.Issuer,
		AuthorSubject_2: replacement.Subject,
		UpdatedAt:       ts,
	}); err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	if err := t.q.AnonymizeOwnerBoyaMaterials(t.ctx, db.AnonymizeOwnerBoyaMaterialsParams{
		AuthorIssuer:    owner.Issuer,
		AuthorSubject:   owner.Subject,
		AuthorIssuer_2:  replacement.Issuer,
		AuthorSubject_2: replacement.Subject,
		UpdatedAt:       ts,
	}); err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	if err := t.q.AnonymizeOwnerReactions(t.ctx, db.AnonymizeOwnerReactionsParams{
		ActorIssuer:    owner.Issuer,
		ActorSubject:   owner.Subject,
		ActorIssuer_2:  replacement.Issuer,
		ActorSubject_2: replacement.Subject,
	}); err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	if err := t.q.DeleteOwnerReceipts(t.ctx, db.DeleteOwnerReceiptsParams{
		ActorIssuer:  owner.Issuer,
		ActorSubject: owner.Subject,
	}); err != nil {
		return posts.ClosureResult{}, dbError(err)
	}
	return result, nil
}
