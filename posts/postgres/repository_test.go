package postgres_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/StuHelper/stuhelper-community"
	"github.com/StuHelper/stuhelper-community/posts"
	pg "github.com/StuHelper/stuhelper-community/posts/postgres"
	"github.com/StuHelper/stuhelper-community/sdk"
	"github.com/StuHelper/stuhelper-platform/outbox"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupPostsDB(t *testing.T) (*posts.Service, *pg.Repository, *pgxpool.Pool) {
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
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	dbName := "community_posts_" + hex.EncodeToString(suffix[:])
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
	repo := &pg.Repository{Pool: owner, Outbox: q}
	host := &ports{targetVisible: true}
	svc, err := posts.New(repo, community.HostPorts{
		Authorizer: host, Profiles: host, Media: host, References: host, Moderation: host, Notifications: host,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, repo, owner
}

// MIGRATE-GOOSE-01 & OUTBOX-LEASE-01: verifies Goose migration idempotency,
// atomic post + audit + outbox_events write, and short-tx lease relay with inbox dedup.
func TestPostsMigrationOutboxAndInbox(t *testing.T) {
	svc, repo, pool := setupPostsDB(t)
	ctx := t.Context()

	created, err := svc.CreatePost(ctx, author, school, "k-migrate-1", sdk.CreatePost{
		Zone:    sdk.ZoneSquare,
		Channel: sdk.ChannelCampus,
		Title:   "Linear Algebra Notes",
		Body:    "Summary of chapters 1-4.",
	})
	if err != nil {
		t.Fatalf("CreatePost failed: %v", err)
	}
	got, err := svc.GetPost(ctx, author, school, created.Id)
	if err != nil || got.Title == nil || *got.Title != "Linear Algebra Notes" || got.Revision != 1 {
		t.Fatalf("GetPost mismatch: got=%+v err=%v", got, err)
	}

	// Cross-school read returns ErrForbidden.
	if _, err := svc.GetPost(ctx, author, "other-school", created.Id); !errors.Is(err, community.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for foreign school, got %v", err)
	}

	var delivered []outbox.Event
	n, err := repo.Outbox.RelayBatch(ctx, pool, 10, func(ctx context.Context, ev outbox.Event) error {
		if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
			return fmt.Errorf("db connection held during deliver: acquired=%d", acquired)
		}
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			dup, err := repo.Outbox.RecordInbox(ctx, tx, ev.ID, ev.AggregateID, ev.Revision)
			if err != nil || dup {
				return fmt.Errorf("first RecordInbox failed: dup=%v err=%v", dup, err)
			}
			dup2, err := repo.Outbox.RecordInbox(ctx, tx, ev.ID, ev.AggregateID, ev.Revision)
			if err != nil || !dup2 {
				return fmt.Errorf("duplicate RecordInbox check failed: dup=%v err=%v", dup2, err)
			}
			return nil
		}); err != nil {
			return err
		}
		delivered = append(delivered, ev)
		return nil
	})
	if err != nil || n != 1 || len(delivered) != 1 || delivered[0].Topic != posts.TopicEntryEvent {
		t.Fatalf("outbox relay mismatch: n=%d delivered=%+v err=%v", n, delivered, err)
	}
	var status string
	var receiptCount int
	if err := pool.QueryRow(ctx, `SELECT status FROM community_posts.outbox_events WHERE id = $1::uuid`, delivered[0].ID).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("expected outbox status=delivered, got status=%q err=%v", status, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM community_posts.inbox_receipts WHERE event_id = $1::uuid`, delivered[0].ID).Scan(&receiptCount); err != nil || receiptCount != 1 {
		t.Fatalf("expected 1 persisted inbox receipt, got count=%d err=%v", receiptCount, err)
	}
	pruned, err := repo.PruneDeliveredOutbox(ctx, time.Now().UTC().Add(time.Hour), 100)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneDeliveredOutbox expected 1, got %d err=%v", pruned, err)
	}
}

// SQL-SAFETY-01: verifies squirrel dynamic filters parameterize hostile values and reject bad enums.
func TestPostsListSQLSafetyAndFilters(t *testing.T) {
	svc, _, _ := setupPostsDB(t)
	ctx := t.Context()

	_, err := svc.CreatePost(ctx, author, school, "k-sql-1", sdk.CreatePost{
		Zone:    sdk.ZoneSquare,
		Channel: sdk.ChannelCampus,
		Title:   "Post A",
		Body:    "Body A",
		Tags:    new([]string{"study"}),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Hostile SQL-injection payloads in q must be bound as $N parameters and match 0 rows safely.
	page, err := svc.ListPosts(ctx, author, sdk.ListPostsParams{
		SchoolId: school,
		Q:        new("study' OR '1'='1' --"),
		Limit:    new(10),
	})
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("hostile query matched rows or errored: len=%d err=%v", len(page.Items), err)
	}

	// Invalid zone/channel/status enum must be rejected before SQL execution.
	badZone := sdk.Zone("square' OR true")
	if _, err := svc.ListPosts(ctx, author, sdk.ListPostsParams{SchoolId: school, Zone: &badZone}); !errors.Is(err, community.ErrInput) {
		t.Fatalf("expected ErrInput for bad zone, got %v", err)
	}
	badStatus := sdk.MutualAidStatus("open; DROP TABLE community_posts.posts;--")
	if _, err := svc.ListPosts(ctx, author, sdk.ListPostsParams{SchoolId: school, Status: &badStatus}); !errors.Is(err, community.ErrInput) {
		t.Fatalf("expected ErrInput for bad status, got %v", err)
	}

	valid, err := svc.ListPosts(ctx, author, sdk.ListPostsParams{SchoolId: school, Tag: new("study"), Limit: new(10)})
	if err != nil || len(valid.Items) != 1 || valid.Items[0].Title == nil || *valid.Items[0].Title != "Post A" {
		t.Fatalf("expected 1 matching post, got %+v err=%v", valid, err)
	}
}

// OUTBOX-LEASE-01: verifies concurrent SKIP LOCKED delivery, expired lease takeover,
// dead-letter transition, and RequeueDeadLetter recovery on community_posts.outbox_events.
func TestPostsOutboxSkipLockedLeaseExpiryAndDeadLetter(t *testing.T) {
	svc, _, pool := setupPostsDB(t)
	ctx := t.Context()

	for i := range 4 {
		if _, err := svc.CreatePost(ctx, author, school, fmt.Sprintf("k-lease-%d", i), sdk.CreatePost{
			Zone:    sdk.ZoneSquare,
			Channel: sdk.ChannelCampus,
			Title:   fmt.Sprintf("Lease Post %d", i),
			Body:    "Body",
		}); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for w := range 2 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			q, err := outbox.New("community_posts")
			if err != nil {
				errs <- err
				return
			}
			q.WorkerID = fmt.Sprintf("worker-%d", worker)
			_, err = q.RelayBatch(ctx, pool, 10, func(_ context.Context, ev outbox.Event) error {
				mu.Lock()
				seen[ev.ID]++
				mu.Unlock()
				return nil
			})
			errs <- err
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("expected 4 unique delivered events, got %d", len(seen))
	}
	for id, count := range seen {
		if count != 1 {
			t.Fatalf("event %s delivered %d times", id, count)
		}
	}

	deadPost, err := svc.CreatePost(ctx, author, school, "k-dead", sdk.CreatePost{
		Zone:    sdk.ZoneSquare,
		Channel: sdk.ChannelCampus,
		Title:   "Dead Letter Post",
		Body:    "Body",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE community_posts.outbox_events SET status = 'delivering', lease_owner = 'crashed-worker', lease_until = clock_timestamp() - interval '1 minute', next_attempt_at = clock_timestamp() - interval '1 minute' WHERE aggregate_id = $1`,
		deadPost.Id,
	); err != nil {
		t.Fatal(err)
	}
	q2, err := outbox.New("community_posts")
	if err != nil {
		t.Fatal(err)
	}
	q2.WorkerID = "takeover-worker"
	for range 25 {
		if _, err := pool.Exec(ctx,
			`UPDATE community_posts.outbox_events SET next_attempt_at = clock_timestamp() - interval '1 second', first_failed_at = COALESCE(first_failed_at, clock_timestamp() - interval '25 hours') WHERE aggregate_id = $1 AND status IN ('pending', 'delivering')`,
			deadPost.Id,
		); err != nil {
			t.Fatal(err)
		}
		n, err := q2.RelayBatch(ctx, pool, 10, func(context.Context, outbox.Event) error {
			return errors.New("downstream_unavailable")
		})
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	deadLetters, err := q2.ListDeadLetters(ctx, pool, 10)
	if err != nil || len(deadLetters) != 1 || deadLetters[0].AggregateID != deadPost.Id {
		t.Fatalf("expected 1 dead letter for %s, got %+v err=%v", deadPost.Id, deadLetters, err)
	}
	if err := q2.RequeueDeadLetter(ctx, pool, deadLetters[0].ID); err != nil {
		t.Fatalf("RequeueDeadLetter: %v", err)
	}
	var recovered int
	n, err := q2.RelayBatch(ctx, pool, 10, func(_ context.Context, ev outbox.Event) error {
		if ev.ID == deadLetters[0].ID {
			recovered++
		}
		return nil
	})
	if err != nil || n != 1 || recovered != 1 {
		t.Fatalf("requeued dead letter failed: n=%d recovered=%d err=%v", n, recovered, err)
	}
}
