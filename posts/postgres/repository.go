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
	"github.com/StuHelper/stuhelper-community/posts"
	"github.com/StuHelper/stuhelper-community/posts/postgres/internal/db"
	"github.com/StuHelper/stuhelper-platform/migrate"
	"github.com/StuHelper/stuhelper-platform/outbox"
	"github.com/jackc/pgx/v5"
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

func (r *Repository) outboxQueue() (*outbox.Queue, error) {
	if r.Outbox != nil {
		return r.Outbox, nil
	}
	return outbox.New(Schema)
}

func (r *Repository) Create(ctx context.Context, in posts.CreateInput) (posts.Post, error) {
	if r == nil || r.Pool == nil {
		return posts.Post{}, posts.ErrInvalid
	}
	if strings.TrimSpace(in.SchoolID) == "" || strings.TrimSpace(in.AuthorKey) == "" || strings.TrimSpace(in.Title) == "" {
		return posts.Post{}, posts.ErrInvalid
	}
	category := strings.TrimSpace(in.Category)
	if category == "" {
		category = "general"
	}
	q, err := r.outboxQueue()
	if err != nil {
		return posts.Post{}, err
	}

	var out posts.Post
	err = pgx.BeginFunc(ctx, r.Pool, func(tx pgx.Tx) error {
		queries := db.New(tx)
		row, err := queries.CreatePost(ctx, db.CreatePostParams{
			SchoolID:  in.SchoolID,
			AuthorKey: in.AuthorKey,
			Category:  category,
			Title:     in.Title,
			Body:      in.Body,
		})
		if err != nil {
			return err
		}
		out = posts.Post{
			ID:        row.ID,
			SchoolID:  row.SchoolID,
			AuthorKey: row.AuthorKey,
			Category:  row.Category,
			Title:     row.Title,
			Body:      row.Body,
			Status:    row.Status,
			Revision:  row.Revision,
			CreatedAt: row.CreatedAt.Time,
			UpdatedAt: row.UpdatedAt.Time,
		}
		auditPayload, err := json.Marshal(map[string]any{
			"category": out.Category,
			"revision": out.Revision,
		})
		if err != nil {
			return err
		}
		if err := queries.InsertAudit(ctx, db.InsertAuditParams{
			Actor:    out.AuthorKey,
			Action:   "post.create",
			Target:   out.ID,
			SchoolID: out.SchoolID,
			Payload:  auditPayload,
		}); err != nil {
			return err
		}
		eventPayload, err := json.Marshal(map[string]any{
			"id":        out.ID,
			"school_id": out.SchoolID,
			"category":  out.Category,
			"revision":  out.Revision,
		})
		if err != nil {
			return err
		}
		_, err = q.Enqueue(ctx, tx, outbox.Event{
			Topic:       posts.TopicPostCreated,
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

func (r *Repository) Get(ctx context.Context, schoolID, id string) (posts.Post, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" || strings.TrimSpace(id) == "" {
		return posts.Post{}, posts.ErrInvalid
	}
	var uid pgtype.UUID
	if err := uid.Scan(id); err != nil {
		return posts.Post{}, posts.ErrInvalid
	}
	row, err := db.New(r.Pool).GetPost(ctx, db.GetPostParams{ID: uid, SchoolID: schoolID})
	if errors.Is(err, pgx.ErrNoRows) {
		return posts.Post{}, posts.ErrNotFound
	}
	if err != nil {
		return posts.Post{}, err
	}
	return posts.Post{
		ID:        row.ID,
		SchoolID:  row.SchoolID,
		AuthorKey: row.AuthorKey,
		Category:  row.Category,
		Title:     row.Title,
		Body:      row.Body,
		Status:    row.Status,
		Revision:  row.Revision,
		CreatedAt: row.CreatedAt.Time,
		UpdatedAt: row.UpdatedAt.Time,
	}, nil
}

func (r *Repository) List(ctx context.Context, filter posts.ListFilter) ([]posts.Post, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(filter.SchoolID) == "" {
		return nil, posts.ErrInvalid
	}
	limit := filter.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, posts.ErrInvalid
	}
	orderBy := "created_at DESC, id DESC"
	switch filter.Sort {
	case "", "newest":
		orderBy = "created_at DESC, id DESC"
	case "oldest":
		orderBy = "created_at ASC, id ASC"
	default:
		return nil, fmt.Errorf("%w: unsupported sort %q", posts.ErrInvalid, filter.Sort)
	}

	status := filter.Status
	if status == "" {
		status = "published"
	}
	switch status {
	case "published", "hidden", "deleted":
	default:
		return nil, fmt.Errorf("%w: unsupported status %q", posts.ErrInvalid, status)
	}

	builder := psql.Select(
		"id::text", "school_id", "author_key", "category", "title", "body", "status", "revision", "created_at", "updated_at",
	).From("community_posts.posts").
		Where(sq.Eq{"school_id": filter.SchoolID, "status": status}).
		OrderBy(orderBy).
		Limit(uint64(limit))
	if filter.Category != "" {
		builder = builder.Where(sq.Eq{"category": filter.Category})
	}

	query, args, err := builder.ToSql()
	if err != nil {
		return nil, err
	}
	rows, err := r.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []posts.Post{}
	for rows.Next() {
		var item posts.Post
		if err := rows.Scan(
			&item.ID, &item.SchoolID, &item.AuthorKey, &item.Category,
			&item.Title, &item.Body, &item.Status, &item.Revision, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) SchoolSummary(ctx context.Context, schoolID string) (posts.SchoolSummary, error) {
	if r == nil || r.Pool == nil || strings.TrimSpace(schoolID) == "" {
		return posts.SchoolSummary{}, posts.ErrInvalid
	}
	row, err := db.New(r.Pool).SchoolPostSummary(ctx, schoolID)
	if err != nil {
		return posts.SchoolSummary{}, err
	}
	return posts.SchoolSummary{
		SchoolID:       schoolID,
		TotalPosts:     row.TotalPosts,
		LatestRevision: row.LatestRevision,
	}, nil
}

// SchoolRevision returns a lightweight DB revision stamp for multi-instance L3 cache coherence.
func (r *Repository) SchoolRevision(ctx context.Context, schoolID string) (string, error) {
	sum, err := r.SchoolSummary(ctx, schoolID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d", sum.TotalPosts, sum.LatestRevision), nil
}

// PruneDeliveredOutbox deletes delivered outbox rows older than before via the SECURITY DEFINER helper.
func (r *Repository) PruneDeliveredOutbox(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r == nil || r.Pool == nil || limit < 1 || limit > 1000 {
		return 0, posts.ErrInvalid
	}
	return db.New(r.Pool).CallPruneDeliveredOutbox(ctx, db.CallPruneDeliveredOutboxParams{
		Column1: pgtype.Timestamptz{Time: before.UTC(), Valid: true},
		Column2: int32(limit),
	})
}
