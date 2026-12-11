// Package postgres implements PostgreSQL 18 persistence for community_chat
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
	"github.com/StuHelper/stuhelper-community/chat"
	"github.com/StuHelper/stuhelper-community/chat/postgres/internal/db"
	"github.com/StuHelper/stuhelper-platform/migrate"
	"github.com/StuHelper/stuhelper-platform/outbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Schema = "community_chat"

//go:embed migrations/*.sql
var migrationsFS embed.FS

var psql = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

// Migrate applies all pending community_chat schema migrations via pressly/goose/v3.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return migrate.Up(ctx, pool, migrate.Options{
		Schema: Schema,
		FS:     migrationsFS,
		Dir:    "migrations",
	})
}

// NewOutbox returns the standard platform outbox queue bound to community_chat.
func NewOutbox() (*outbox.Queue, error) {
	return outbox.New(Schema)
}

// Repository persists community_chat state in PostgreSQL 18.
type Repository struct {
	Pool     *pgxpool.Pool
	Outbox   *outbox.Queue
	OnMutate func(schoolID string)
}

func (r *Repository) SetOnMutate(fn func(schoolID string)) {
	r.OnMutate = fn
}

var _ chat.Repository = (*Repository)(nil)

func (r *Repository) outboxQueue() (*outbox.Queue, error) {
	if r.Outbox != nil {
		return r.Outbox, nil
	}
	return outbox.New(Schema)
}

func (r *Repository) CreateRoom(ctx context.Context, in chat.CreateRoomInput) (chat.Room, error) {
	if r == nil || r.Pool == nil {
		return chat.Room{}, chat.ErrInvalid
	}
	if strings.TrimSpace(in.SchoolID) == "" || strings.TrimSpace(in.ActorKey) == "" || strings.TrimSpace(in.Slug) == "" || strings.TrimSpace(in.Title) == "" {
		return chat.Room{}, chat.ErrInvalid
	}
	q, err := r.outboxQueue()
	if err != nil {
		return chat.Room{}, err
	}

	var out chat.Room
	err = pgx.BeginFunc(ctx, r.Pool, func(tx pgx.Tx) error {
		queries := db.New(tx)
		row, err := queries.CreateRoom(ctx, db.CreateRoomParams{
			SchoolID: in.SchoolID,
			Slug:     in.Slug,
			Title:    in.Title,
		})
		if err != nil {
			return err
		}
		out = chat.Room{
			ID:        row.ID,
			SchoolID:  row.SchoolID,
			Slug:      row.Slug,
			Title:     row.Title,
			Status:    row.Status,
			Revision:  row.Revision,
			CreatedAt: row.CreatedAt.Time,
			UpdatedAt: row.UpdatedAt.Time,
		}
		auditPayload, err := json.Marshal(map[string]any{
			"slug":     out.Slug,
			"revision": out.Revision,
		})
		if err != nil {
			return err
		}
		if err := queries.InsertAudit(ctx, db.InsertAuditParams{
			Actor:    in.ActorKey,
			Action:   "room.create",
			Target:   out.ID,
			SchoolID: out.SchoolID,
			Payload:  auditPayload,
		}); err != nil {
			return err
		}
		eventPayload, err := json.Marshal(map[string]any{
			"id":        out.ID,
			"school_id": out.SchoolID,
			"slug":      out.Slug,
			"revision":  out.Revision,
		})
		if err != nil {
			return err
		}
		_, err = q.Enqueue(ctx, tx, outbox.Event{
			Topic:       chat.TopicRoomCreated,
			AggregateID: out.ID,
			Revision:    out.Revision,
			Payload:     eventPayload,
		})
		return err
	})
	if err == nil && r.OnMutate != nil {
		r.OnMutate(out.SchoolID)
	}
	return out, err
}

func (r *Repository) GetRoom(ctx context.Context, schoolID, id string) (chat.Room, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" || strings.TrimSpace(id) == "" {
		return chat.Room{}, chat.ErrInvalid
	}
	var uid pgtype.UUID
	if err := uid.Scan(id); err != nil {
		return chat.Room{}, chat.ErrInvalid
	}
	row, err := db.New(r.Pool).GetRoom(ctx, db.GetRoomParams{ID: uid, SchoolID: schoolID})
	if errors.Is(err, pgx.ErrNoRows) {
		return chat.Room{}, chat.ErrNotFound
	}
	if err != nil {
		return chat.Room{}, err
	}
	return chat.Room{
		ID:        row.ID,
		SchoolID:  row.SchoolID,
		Slug:      row.Slug,
		Title:     row.Title,
		Status:    row.Status,
		Revision:  row.Revision,
		CreatedAt: row.CreatedAt.Time,
		UpdatedAt: row.UpdatedAt.Time,
	}, nil
}

func (r *Repository) ListRooms(ctx context.Context, filter chat.ListFilter) ([]chat.Room, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(filter.SchoolID) == "" {
		return nil, chat.ErrInvalid
	}
	limit := filter.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, chat.ErrInvalid
	}
	orderBy := "updated_at DESC, id DESC"
	switch filter.Sort {
	case "", "newest":
		orderBy = "updated_at DESC, id DESC"
	case "slug":
		orderBy = "slug ASC, id ASC"
	default:
		return nil, fmt.Errorf("%w: unsupported sort %q", chat.ErrInvalid, filter.Sort)
	}
	status := filter.Status
	if status == "" {
		status = "active"
	}
	switch status {
	case "active", "archived":
	default:
		return nil, fmt.Errorf("%w: unsupported status %q", chat.ErrInvalid, status)
	}

	query, args, err := psql.Select(
		"id::text", "school_id", "slug", "title", "status", "revision", "created_at", "updated_at",
	).From("community_chat.rooms").
		Where(sq.Eq{"school_id": filter.SchoolID, "status": status}).
		OrderBy(orderBy).
		Limit(uint64(limit)).
		ToSql()
	if err != nil {
		return nil, err
	}
	rows, err := r.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []chat.Room{}
	for rows.Next() {
		var item chat.Room
		if err := rows.Scan(
			&item.ID, &item.SchoolID, &item.Slug, &item.Title,
			&item.Status, &item.Revision, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) SchoolSummary(ctx context.Context, schoolID string) (chat.SchoolSummary, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" {
		return chat.SchoolSummary{}, chat.ErrInvalid
	}
	row, err := db.New(r.Pool).SchoolRoomSummary(ctx, schoolID)
	if err != nil {
		return chat.SchoolSummary{}, err
	}
	return chat.SchoolSummary{
		SchoolID:       schoolID,
		TotalRooms:     row.TotalRooms,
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
	return fmt.Sprintf("%d-%d-%d", sum.TotalRooms, sum.LatestRevision, sum.Digest), nil
}

// CheckRuntime verifies that the current database connection is a least-privilege
// runtime role restricted to community_chat immutable audit and outbox boundaries.
func (r *Repository) CheckRuntime(ctx context.Context) error {
	if r == nil || r.Pool == nil {
		return chat.ErrInvalid
	}
	unsafe, err := db.New(r.Pool).CheckChatRuntimeUnsafe(ctx)
	if err != nil {
		return err
	}
	if unsafe {
		return chat.ErrInvalid
	}
	return nil
}

// GrantRuntime runs as the migration owner after the runtime login has been provisioned.
func GrantRuntime(ctx context.Context, pool *pgxpool.Pool, role string) error {
	if pool == nil || role == "" || strings.EqualFold(role, "public") || strings.IndexByte(role, 0) >= 0 {
		return chat.ErrInvalid
	}
	quoted := pgx.Identifier{role}.Sanitize()
	statements := []string{
		"GRANT USAGE ON SCHEMA community_chat TO " + quoted,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA community_chat TO " + quoted,
		"GRANT USAGE ON ALL SEQUENCES IN SCHEMA community_chat TO " + quoted,
		"GRANT EXECUTE ON FUNCTION community_chat.prune_delivered_outbox(timestamptz, integer) TO " + quoted,
		"REVOKE UPDATE, DELETE, TRUNCATE ON community_chat.audit FROM " + quoted,
		"REVOKE DELETE, TRUNCATE ON community_chat.outbox_events FROM " + quoted,
	}
	for _, stmt := range statements {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// PruneDeliveredOutbox deletes delivered outbox rows older than before via the SECURITY DEFINER helper.
func (r *Repository) PruneDeliveredOutbox(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r == nil || r.Pool == nil || limit < 1 || limit > 1000 {
		return 0, chat.ErrInvalid
	}
	return db.New(r.Pool).CallPruneDeliveredOutbox(ctx, db.CallPruneDeliveredOutboxParams{
		Column1: pgtype.Timestamptz{Time: before.UTC(), Valid: true},
		Column2: int32(limit),
	})
}
