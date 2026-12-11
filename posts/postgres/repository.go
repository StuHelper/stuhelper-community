// Package postgres implements PostgreSQL 18 persistence for community_posts
// using pgxpool, goose migrations, sqlc static queries, squirrel dynamic filters,
// and stuhelper-platform/outbox.
package postgres

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/posts/postgres/internal/db"
	"github.com/StuHelper/stuhelper-platform/migrate"
	"github.com/StuHelper/stuhelper-platform/outbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Schema = "community_posts"

//go:embed migrations/*.sql
var migrationsFS embed.FS

var psql = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

// Migrate applies all pending community_posts schema migrations via pressly/goose/v3.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return migrate.Up(ctx, pool, migrate.Options{
		Schema: Schema,
		FS:     migrationsFS,
		Dir:    "migrations",
	})
}

// GrantRuntime runs as the migration owner after the runtime login has been provisioned.
func GrantRuntime(ctx context.Context, pool *pgxpool.Pool, role string) error {
	if pool == nil || role == "" || strings.EqualFold(role, "public") || strings.IndexByte(role, 0) >= 0 {
		return community.ErrInvalidConfig
	}
	quoted := pgx.Identifier{role}.Sanitize()
	statements := []string{
		"GRANT USAGE ON SCHEMA community_posts TO " + quoted,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA community_posts TO " + quoted,
		"GRANT USAGE ON ALL SEQUENCES IN SCHEMA community_posts TO " + quoted,
		"GRANT EXECUTE ON FUNCTION community_posts.valid_boya_attendance_tags(jsonb) TO " + quoted,
		"GRANT EXECUTE ON FUNCTION community_posts.prune_delivered_outbox(timestamptz, integer) TO " + quoted,
		"DO $$ BEGIN IF to_regclass('community_posts.goose_db_version') IS NOT NULL THEN REVOKE ALL ON community_posts.goose_db_version FROM " + quoted + "; END IF; END $$",
		"DO $$ BEGIN IF to_regclass('community_posts.schema_migration_checksums') IS NOT NULL THEN REVOKE ALL ON community_posts.schema_migration_checksums FROM " + quoted + "; END IF; END $$",
		"REVOKE UPDATE, DELETE, TRUNCATE ON community_posts.audit_logs, community_posts.closed_owners, community_posts.inbox_receipts FROM " + quoted,
		"REVOKE DELETE, TRUNCATE ON community_posts.outbox_events, community_posts.inbox_revisions FROM " + quoted,
	}
	for _, stmt := range statements {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// NewOutbox returns the standard platform outbox queue bound to community_posts.
func NewOutbox() (*outbox.Queue, error) {
	return outbox.New(Schema)
}

// Repository persists community_posts state in PostgreSQL 18.
type Repository struct {
	Pool     *pgxpool.Pool
	Outbox   *outbox.Queue
	OnMutate func(schoolID string)
}

func (r *Repository) SetOnMutate(fn func(schoolID string)) {
	r.OnMutate = fn
}

var _ posts.Repository = (*Repository)(nil)
var _ posts.Tx = (*transaction)(nil)

func (r *Repository) outboxQueue() (*outbox.Queue, error) {
	if r.Outbox != nil {
		return r.Outbox, nil
	}
	return outbox.New(Schema)
}

// OutboxQueue returns the platform outbox queue bound to community_posts for host relay wiring.
func (r *Repository) OutboxQueue() (*outbox.Queue, error) {
	return r.outboxQueue()
}

type transaction struct {
	ctx            context.Context
	tx             pgx.Tx
	q              *db.Queries
	outbox         *outbox.Queue
	mutatedSchools map[string]struct{}
}

func (t *transaction) markMutated(school string) {
	if school != "" {
		t.mutatedSchools[school] = struct{}{}
	}
}

func (r *Repository) Transaction(ctx context.Context, do func(posts.Tx) error) error {
	if r == nil || r.Pool == nil {
		return community.ErrInvalidConfig
	}
	q, err := r.outboxQueue()
	if err != nil {
		return fmt.Errorf("%w: %w", community.ErrUnavailable, err)
	}
	mutated := make(map[string]struct{})
	err = pgx.BeginFunc(ctx, r.Pool, func(tx pgx.Tx) error {
		return do(&transaction{
			ctx:            ctx,
			tx:             tx,
			q:              db.New(tx),
			outbox:         q,
			mutatedSchools: mutated,
		})
	})
	if err != nil {
		if isDomainError(err) {
			return err
		}
		return dbError(err)
	}
	if r.OnMutate != nil {
		for school := range mutated {
			r.OnMutate(school)
		}
	}
	return nil
}

func isDomainError(err error) bool {
	return errors.Is(err, community.ErrInvalidConfig) ||
		errors.Is(err, community.ErrInput) ||
		errors.Is(err, community.ErrBlocked) ||
		errors.Is(err, community.ErrUnauthenticated) ||
		errors.Is(err, community.ErrForbidden) ||
		errors.Is(err, community.ErrNotFound) ||
		errors.Is(err, community.ErrConflict) ||
		errors.Is(err, community.ErrRateLimited) ||
		errors.Is(err, community.ErrUnavailable)
}

func dbError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return community.ErrNotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505", "23503", "40001", "40P01":
			return fmt.Errorf("%w: %w", community.ErrConflict, err)
		}
	}
	return fmt.Errorf("%w: %w", community.ErrUnavailable, err)
}

func requireOne(rows int64, err error) error {
	if err != nil {
		return dbError(err)
	}
	if rows != 1 {
		return community.ErrConflict
	}
	return nil
}

func tsParam(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func nullableTSParam(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func nullableTSTime(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	u := ts.Time.UTC()
	return &u
}

func (r *Repository) SchoolSummary(ctx context.Context, schoolID string) (posts.SchoolSummary, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" {
		return posts.SchoolSummary{}, community.ErrInput
	}
	row, err := db.New(r.Pool).SchoolPostSummary(ctx, schoolID)
	if err != nil {
		return posts.SchoolSummary{}, dbError(err)
	}
	return posts.SchoolSummary{
		SchoolID:       schoolID,
		TotalPosts:     row.TotalPosts,
		LatestRevision: row.LatestRevision,
		Digest:         row.Digest,
	}, nil
}

// SchoolRevision returns a lightweight DB revision stamp for multi-instance L3 cache coherence.
func (r *Repository) SchoolRevision(ctx context.Context, schoolID string) (string, error) {
	sum, err := r.SchoolSummary(ctx, schoolID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d-%d", sum.TotalPosts, sum.LatestRevision, sum.Digest), nil
}

func (r *Repository) CommentsRevision(ctx context.Context, schoolID, postID string) (string, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" || strings.TrimSpace(postID) == "" {
		return "", community.ErrInput
	}
	row, err := db.New(r.Pool).CommentsPostRevision(ctx, db.CommentsPostRevisionParams{
		SchoolID: schoolID,
		PostID:   postID,
	})
	if err != nil {
		return "", dbError(err)
	}
	return fmt.Sprintf("%d-%d-%d", row.TotalComments, row.RevisionSum, row.Digest), nil
}

func (r *Repository) BoyaCoursesRevision(ctx context.Context, schoolID string) (string, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" {
		return "", community.ErrInput
	}
	row, err := db.New(r.Pool).BoyaCoursesSchoolRevision(ctx, schoolID)
	if err != nil {
		return "", dbError(err)
	}
	return fmt.Sprintf("c:%d-%d-%d:m:%d-%d-%d",
		row.TotalCourses, row.RevisionSum, row.Digest,
		row.TotalMaterials, row.MaterialsRevisionSum, row.MaterialsDigest), nil
}

func (r *Repository) PublishedBoyaCourseRevision(ctx context.Context, schoolID, courseID string) (string, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" || strings.TrimSpace(courseID) == "" {
		return "", community.ErrInput
	}
	row, err := db.New(r.Pool).GetPublishedBoyaCourseRevision(ctx, db.GetPublishedBoyaCourseRevisionParams{
		SchoolID: schoolID,
		ID:       courseID,
	})
	if err != nil {
		return "", dbError(err)
	}
	return fmt.Sprintf("bc:%d-%d-%d:m:%d-%d-%d",
		row.Revision, row.PostCount, row.MaterialImageCount,
		row.TotalMaterials, row.MaterialsRevisionSum, row.MaterialsDigest), nil
}

func (r *Repository) BoyaMaterialsRevision(ctx context.Context, schoolID, courseID string) (string, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" || strings.TrimSpace(courseID) == "" {
		return "", community.ErrInput
	}
	row, err := db.New(r.Pool).BoyaMaterialsCourseRevision(ctx, db.BoyaMaterialsCourseRevisionParams{
		SchoolID:     schoolID,
		BoyaCourseID: courseID,
	})
	if err != nil {
		return "", dbError(err)
	}
	return fmt.Sprintf("%d-%d-%d", row.TotalMaterials, row.RevisionSum, row.Digest), nil
}

func (r *Repository) RelayOutbox(ctx context.Context, limit int, deliver func(context.Context, posts.Event) error) (int, error) {
	if r == nil || r.Pool == nil {
		return 0, community.ErrInvalidConfig
	}
	q, err := r.outboxQueue()
	if err != nil {
		return 0, fmt.Errorf("%w: %w", community.ErrUnavailable, err)
	}
	var deliveryErrs error
	count, relayErr := q.RelayBatch(ctx, r.Pool, limit, func(callCtx context.Context, raw outbox.Event) error {
		var event posts.Event
		if err := json.Unmarshal(raw.Payload, &event); err != nil {
			deliveryErrs = errors.Join(deliveryErrs, err)
			return err
		}
		if err := deliver(callCtx, event); err != nil {
			deliveryErrs = errors.Join(deliveryErrs, err)
			return err
		}
		return nil
	})
	if relayErr != nil {
		return count, fmt.Errorf("%w: %w", community.ErrUnavailable, relayErr)
	}
	return count, deliveryErrs
}

// PruneDeliveredOutbox deletes delivered outbox rows older than before via the SECURITY DEFINER helper.
func (r *Repository) PruneDeliveredOutbox(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r == nil || r.Pool == nil || limit < 1 || limit > 1000 {
		return 0, community.ErrInput
	}
	n, err := db.New(r.Pool).CallPruneDeliveredOutbox(ctx, db.CallPruneDeliveredOutboxParams{
		Column1: tsParam(before),
		Column2: int32(limit),
	})
	if err != nil {
		return 0, dbError(err)
	}
	return n, nil
}

// PruneExpiredReceipts deletes old idempotency receipts in bounded batches.
func (r *Repository) PruneExpiredReceipts(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r == nil || r.Pool == nil || limit < 1 || limit > 1000 {
		return 0, community.ErrInput
	}
	n, err := db.New(r.Pool).PruneExpiredReceipts(ctx, db.PruneExpiredReceiptsParams{
		CreatedAt: tsParam(before),
		Limit:     int32(limit),
	})
	if err != nil {
		return 0, dbError(err)
	}
	return n, nil
}

// ReadAudit queries community_posts.audit_logs with dynamic filters for the admin audit console.
func (r *Repository) ReadAudit(ctx context.Context, f posts.AuditFilter) (posts.AuditPage, error) {
	if r == nil || r.Pool == nil {
		return posts.AuditPage{}, community.ErrInvalidConfig
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	builder := psql.Select(
		"id", "actor_issuer", "actor_subject", "school_id", "object_id", "action", "result", "revision", "occurred_at",
	).From("community_posts.audit_logs")
	if len(f.Schools) > 0 {
		builder = builder.Where(sq.Eq{"school_id": f.Schools})
	}
	if f.ObjectID != "" {
		builder = builder.Where(sq.Eq{"object_id": f.ObjectID})
	}
	if f.Actor != "" {
		builder = builder.Where(sq.Eq{"actor_subject": f.Actor})
	}
	if f.Action != "" {
		builder = builder.Where(sq.Eq{"action": f.Action})
	}
	if f.Result != "" {
		builder = builder.Where(sq.Eq{"result": f.Result})
	}
	if f.Since != nil {
		builder = builder.Where(sq.GtOrEq{"occurred_at": f.Since.UTC()})
	}
	if f.Until != nil {
		builder = builder.Where(sq.LtOrEq{"occurred_at": f.Until.UTC()})
	}
	if f.BeforeAt != nil && f.BeforeID != "" {
		builder = builder.Where(sq.Expr("(occurred_at, id) < (?, ?)", f.BeforeAt.UTC(), f.BeforeID))
	}
	builder = builder.OrderBy("occurred_at DESC, id DESC").Limit(uint64(limit + 1))
	query, args, err := builder.ToSql()
	if err != nil {
		return posts.AuditPage{}, dbError(err)
	}
	rows, err := r.Pool.Query(ctx, query, args...)
	if err != nil {
		return posts.AuditPage{}, dbError(err)
	}
	defer rows.Close()
	out := posts.AuditPage{Records: []posts.Audit{}}
	for rows.Next() {
		var a posts.Audit
		if err := rows.Scan(&a.ID, &a.Actor.Issuer, &a.Actor.Subject, &a.School, &a.ObjectID, &a.Action, &a.Result, &a.Revision, &a.At); err != nil {
			return posts.AuditPage{}, dbError(err)
		}
		a.At = a.At.UTC()
		out.Records = append(out.Records, a)
	}
	if err := rows.Err(); err != nil {
		return posts.AuditPage{}, dbError(err)
	}
	if len(out.Records) > limit {
		out.Records = out.Records[:limit]
		out.HasMore = true
	}
	return out, nil
}

// CheckRuntime verifies that the current database connection is a least-privilege
// runtime role restricted to community schemas with immutable audit and outbox boundaries.
func (r *Repository) CheckRuntime(ctx context.Context) error {
	if r == nil || r.Pool == nil {
		return community.ErrInvalidConfig
	}
	unsafe, err := db.New(r.Pool).CheckRuntimeUnsafe(ctx)
	if err != nil {
		return dbError(err)
	}
	if unsafe {
		return community.ErrInvalidConfig
	}
	return nil
}

func (t *transaction) LockReceipt(k posts.ReceiptKey) error {
	key, err := json.Marshal(k)
	if err != nil {
		return community.ErrInput
	}
	return dbError(t.q.LockReceipt(t.ctx, string(key)))
}

func (t *transaction) Receipt(k posts.ReceiptKey) (string, json.RawMessage, error) {
	row, err := t.q.GetReceipt(t.ctx, db.GetReceiptParams{
		ActorIssuer:  k.Actor.Issuer,
		ActorSubject: k.Actor.Subject,
		SchoolID:     k.School,
		Key:          k.Key,
	})
	if err != nil {
		return "", nil, dbError(err)
	}
	return row.Digest, json.RawMessage(row.Result), nil
}

func (t *transaction) SaveReceipt(k posts.ReceiptKey, digest string, result json.RawMessage, at time.Time) error {
	return dbError(t.q.SaveReceipt(t.ctx, db.SaveReceiptParams{
		ActorIssuer:  k.Actor.Issuer,
		ActorSubject: k.Actor.Subject,
		SchoolID:     k.School,
		Key:          k.Key,
		Digest:       digest,
		Result:       []byte(result),
		CreatedAt:    tsParam(at),
	}))
}

func (t *transaction) Audit(a posts.Audit) error {
	return dbError(t.q.InsertAuditLog(t.ctx, db.InsertAuditLogParams{
		ID:           a.ID,
		ActorIssuer:  a.Actor.Issuer,
		ActorSubject: a.Actor.Subject,
		SchoolID:     a.School,
		ObjectID:     a.ObjectID,
		Action:       a.Action,
		Result:       a.Result,
		Revision:     a.Revision,
		OccurredAt:   tsParam(a.At),
	}))
}

func (t *transaction) Enqueue(e posts.Event) error {
	payload, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("%w: %w", community.ErrUnavailable, err)
	}
	rev := e.Revision
	if rev < 1 {
		rev = 1
	}
	_, err = t.outbox.Enqueue(t.ctx, t.tx, outbox.Event{
		Topic:       posts.TopicEntryEvent,
		AggregateID: e.ObjectID,
		Revision:    rev,
		Payload:     payload,
	})
	if err != nil {
		return dbError(err)
	}
	t.markMutated(e.School)
	return nil
}
