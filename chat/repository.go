package chat

import (
	"context"
	"errors"
	"time"
)

var (
	ErrInvalid  = errors.New("community/chat: invalid input")
	ErrNotFound = errors.New("community/chat: not found")
)

const TopicRoomCreated = "community.chat.room_created"

// Room represents an in-app school chat room.
type Room struct {
	ID        string    `json:"id"`
	SchoolID  string    `json:"school_id"`
	Slug      string    `json:"slug"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateRoomInput defines fields for creating a chat room with audit and outbox event.
type CreateRoomInput struct {
	SchoolID string
	ActorKey string
	Slug     string
	Title    string
}

// ListFilter defines validated dynamic query criteria for listing chat rooms.
type ListFilter struct {
	SchoolID string
	Status   string
	Sort     string // "newest" (default) or "slug"
	Limit    int
}

// SchoolSummary aggregates active rooms count and latest revision for conditional ETag responses.
type SchoolSummary struct {
	SchoolID       string `json:"school_id"`
	TotalRooms     int64  `json:"total_rooms"`
	LatestRevision int64  `json:"latest_revision"`
	Digest         int64  `json:"-"`
}

// Repository defines persistence operations for the community_chat sub-domain.
type Repository interface {
	CreateRoom(ctx context.Context, in CreateRoomInput) (Room, error)
	GetRoom(ctx context.Context, schoolID, id string) (Room, error)
	ListRooms(ctx context.Context, filter ListFilter) ([]Room, error)
	SchoolSummary(ctx context.Context, schoolID string) (SchoolSummary, error)
}
