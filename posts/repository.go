package posts

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalid  = errors.New("community/posts: invalid input")
	ErrNotFound = errors.New("community/posts: not found")
)

const TopicPostCreated = "community.posts.created"

// Post represents a campus wall post record.
type Post struct {
	ID        string    `json:"id"`
	SchoolID  string    `json:"school_id"`
	AuthorKey string    `json:"author_key"`
	Category  string    `json:"category"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Status    string    `json:"status"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateInput defines fields for creating a post along with its audit and outbox event.
type CreateInput struct {
	SchoolID  string
	AuthorKey string
	Category  string
	Title     string
	Body      string
}

// ListFilter defines validated dynamic query criteria for listing school posts.
type ListFilter struct {
	SchoolID string
	Category string
	Status   string
	Sort     string // "newest" (default) or "oldest"
	Limit    int
}

// SchoolSummary aggregates published posts count and latest revision for conditional ETag responses.
type SchoolSummary struct {
	SchoolID       string `json:"school_id"`
	TotalPosts     int64  `json:"total_posts"`
	LatestRevision int64  `json:"latest_revision"`
}

// Repository defines persistence operations for the community_posts sub-domain.
type Repository interface {
	Create(ctx context.Context, in CreateInput) (Post, error)
	Get(ctx context.Context, schoolID, id string) (Post, error)
	List(ctx context.Context, filter ListFilter) ([]Post, error)
	SchoolSummary(ctx context.Context, schoolID string) (SchoolSummary, error)
}
