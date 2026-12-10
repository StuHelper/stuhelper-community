package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community/chat"
	pg "github.com/StuHelper/stuhelper-community/chat/postgres"
	"github.com/StuHelper/stuhelper-platform/outbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupChatDB(t *testing.T) (*pg.Repository, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("STUHELPER_COMMUNITY_TEST_DSN")
	if dsn == "" {
		t.Fatal("STUHELPER_COMMUNITY_TEST_DSN is required; use scripts/check-with-postgres.sh")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	dbName := fmt.Sprintf("community_chat_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	owner, err := pgxpool.New(ctx, dsn+" dbname="+dbName)
	if err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		owner.Close()
		cleanCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = admin.Exec(cleanCtx, "DROP DATABASE "+dbName+" WITH (FORCE)")
		admin.Close()
	})
	for range 2 {
		if err := pg.Migrate(ctx, owner); err != nil {
			t.Fatalf("Migrate failed: %v", err)
		}
	}
	q, err := pg.NewOutbox()
	if err != nil {
		t.Fatal(err)
	}
	return &pg.Repository{Pool: owner, Outbox: q}, owner
}

func TestChatMigrationOutboxAndFilters(t *testing.T) {
	repo, pool := setupChatDB(t)
	ctx := t.Context()

	room, err := repo.CreateRoom(ctx, chat.CreateRoomInput{
		SchoolID: "buaa",
		ActorKey: "urn:test:admin-1",
		Slug:     "cs-101",
		Title:    "CS 101 Discussion",
	})
	if err != nil {
		t.Fatalf("CreateRoom failed: %v", err)
	}

	got, err := repo.GetRoom(ctx, "buaa", room.ID)
	if err != nil || got.Slug != "cs-101" {
		t.Fatalf("GetRoom mismatch: got=%+v err=%v", got, err)
	}

	if _, err := repo.ListRooms(ctx, chat.ListFilter{SchoolID: "buaa", Sort: "slug; DROP TABLE community_chat.rooms"}); !errors.Is(err, chat.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unsafe sort, got %v", err)
	}

	rooms, err := repo.ListRooms(ctx, chat.ListFilter{SchoolID: "buaa", Sort: "slug", Limit: 10})
	if err != nil || len(rooms) != 1 || rooms[0].ID != room.ID {
		t.Fatalf("ListRooms mismatch: rooms=%+v err=%v", rooms, err)
	}

	var relayed int
	n, err := repo.Outbox.RelayBatch(ctx, pool, 10, func(ctx context.Context, ev outbox.Event) error {
		if ev.Topic != chat.TopicRoomCreated {
			return fmt.Errorf("unexpected topic %s", ev.Topic)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			dup, err := repo.Outbox.RecordInbox(ctx, tx, ev.ID, ev.AggregateID, ev.Revision)
			if err != nil || dup {
				return fmt.Errorf("first RecordInbox failed: dup=%v err=%v", dup, err)
			}
			dup2, err := repo.Outbox.RecordInbox(ctx, tx, ev.ID, ev.AggregateID, ev.Revision)
			if err != nil || !dup2 {
				return fmt.Errorf("duplicate RecordInbox failed: dup=%v err=%v", dup2, err)
			}
			return nil
		}); err != nil {
			return err
		}
		relayed++
		return nil
	})
	if err != nil || n != 1 || relayed != 1 {
		t.Fatalf("chat outbox relay mismatch: n=%d relayed=%d err=%v", n, relayed, err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM community_chat.outbox_events LIMIT 1`).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("expected chat outbox status=delivered, got %q err=%v", status, err)
	}
	pruned, err := repo.PruneDeliveredOutbox(ctx, time.Now().UTC().Add(time.Hour), 100)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneDeliveredOutbox expected 1, got %d err=%v", pruned, err)
	}
}
