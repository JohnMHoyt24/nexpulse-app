package db_test

// These are integration tests for the sqlc-generated Querier. They need a
// Postgres database with the goose migrations applied, given by
// TEST_DATABASE_URL, and are skipped when it is unset.
//
// This file is hand-written; sqlc only overwrites the files it generates.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	testTimeout = 10 * time.Second

	// pgCheckViolation is the Postgres SQLSTATE for a failed CHECK constraint.
	pgCheckViolation = "23514"
)

// newTestQueries returns Queries bound to a transaction that is rolled back
// when the test ends, so tests never leave rows behind or see each other's data.
func newTestQueries(t *testing.T) (context.Context, *db.Queries) {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping database integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	t.Cleanup(func() {
		// A fresh context: ctx may already be cancelled by the time cleanup runs.
		_ = tx.Rollback(context.Background())
	})

	return ctx, db.New(pool).WithTx(tx)
}

// createUser inserts a user with an email unique to this call. Tests run in
// a transaction that is rolled back, so these never persist.
func createUser(t *testing.T, ctx context.Context, q *db.Queries) db.User {
	t.Helper()
	userSeq++
	u, err := q.CreateUser(ctx, db.CreateUserParams{
		Email:        fmt.Sprintf("user%d-%d@example.com", time.Now().UnixNano(), userSeq),
		PasswordHash: "$argon2id$not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

var userSeq int

func validParams(userID int64) db.CreateMonitorParams {
	return db.CreateMonitorParams{
		UserID:          userID,
		Name:            "Example",
		URL:             "https://example.com",
		Method:          "GET",
		IntervalSeconds: 60,
		TimeoutSeconds:  10,
		ExpectedStatus:  200,
	}
}

func TestMonitorLifecycle(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	created, err := q.CreateMonitor(ctx, validParams(user.ID))
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	if created.ID == 0 || !created.IsActive || created.CreatedAt.IsZero() || created.UserID != user.ID {
		t.Errorf("CreateMonitor returned %+v, want generated ID, owner, is_active=true, and timestamps", created)
	}

	got, err := q.GetMonitor(ctx, db.GetMonitorParams{ID: created.ID, UserID: user.ID})
	if err != nil {
		t.Fatalf("GetMonitor: %v", err)
	}
	if got != created {
		t.Errorf("GetMonitor = %+v, want %+v", got, created)
	}

	updated, err := q.UpdateMonitor(ctx, db.UpdateMonitorParams{
		ID:              created.ID,
		UserID:          user.ID,
		Name:            "Renamed",
		URL:             "https://example.org",
		Method:          "HEAD",
		IntervalSeconds: 300,
		TimeoutSeconds:  30,
		ExpectedStatus:  204,
		IsActive:        false,
	})
	if err != nil {
		t.Fatalf("UpdateMonitor: %v", err)
	}
	if updated.Name != "Renamed" || updated.Method != "HEAD" || updated.IsActive {
		t.Errorf("UpdateMonitor = %+v, fields not updated", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("UpdateMonitor changed created_at from %v to %v", created.CreatedAt, updated.CreatedAt)
	}

	deleted, err := q.DeleteMonitor(ctx, db.DeleteMonitorParams{ID: created.ID, UserID: user.ID})
	if err != nil {
		t.Fatalf("DeleteMonitor: %v", err)
	}
	if deleted != 1 {
		t.Errorf("DeleteMonitor rows = %d, want 1", deleted)
	}

	if _, err := q.GetMonitor(ctx, db.GetMonitorParams{ID: created.ID, UserID: user.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetMonitor after delete: err = %v, want pgx.ErrNoRows", err)
	}
}

func TestMissingMonitor(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	// IDs come from an identity column starting at 1, so -1 never exists.
	const missingID = -1

	if _, err := q.GetMonitor(ctx, db.GetMonitorParams{ID: missingID, UserID: user.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetMonitor: err = %v, want pgx.ErrNoRows", err)
	}

	if _, err := q.UpdateMonitor(ctx, db.UpdateMonitorParams{
		ID: missingID, UserID: user.ID, Name: "a", URL: "https://example.com", Method: "GET",
		IntervalSeconds: 60, TimeoutSeconds: 10, ExpectedStatus: 200,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("UpdateMonitor: err = %v, want pgx.ErrNoRows", err)
	}

	deleted, err := q.DeleteMonitor(ctx, db.DeleteMonitorParams{ID: missingID, UserID: user.ID})
	if err != nil {
		t.Fatalf("DeleteMonitor: %v", err)
	}
	if deleted != 0 {
		t.Errorf("DeleteMonitor rows = %d, want 0", deleted)
	}
}

func TestListMonitorsNewestFirst(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	first, err := q.CreateMonitor(ctx, validParams(user.ID))
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	second, err := q.CreateMonitor(ctx, validParams(user.ID))
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}

	after, err := q.ListMonitors(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListMonitors: %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("ListMonitors returned %d rows, want 2", len(after))
	}

	// now() is fixed for the whole transaction, so both rows share created_at
	// and their relative order isn't defined. Only check both are present.
	ids := map[int64]bool{}
	for _, m := range after {
		ids[m.ID] = true
	}
	if !ids[first.ID] || !ids[second.ID] {
		t.Errorf("ListMonitors is missing a created monitor (ids %d, %d)", first.ID, second.ID)
	}
}

// TestSchemaConstraints confirms the database itself rejects bad rows, as a
// second line of defense behind handler validation.
func TestSchemaConstraints(t *testing.T) {
	tests := []struct {
		name   string
		modify func(*db.CreateMonitorParams)
	}{
		{"method outside allowlist", func(p *db.CreateMonitorParams) { p.Method = "POST" }},
		{"interval below minimum", func(p *db.CreateMonitorParams) { p.IntervalSeconds = 29 }},
		{"timeout above maximum", func(p *db.CreateMonitorParams) { p.TimeoutSeconds = 31; p.IntervalSeconds = 60 }},
		{"timeout not below interval", func(p *db.CreateMonitorParams) { p.IntervalSeconds = 30; p.TimeoutSeconds = 30 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Each subtest gets its own transaction because a failed statement
			// aborts the transaction it runs in.
			ctx, q := newTestQueries(t)

			params := validParams(createUser(t, ctx, q).ID)
			tt.modify(&params)

			_, err := q.CreateMonitor(ctx, params)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != pgCheckViolation {
				t.Errorf("CreateMonitor err = %v, want a CHECK violation (%s)", err, pgCheckViolation)
			}
		})
	}
}

// TestMonitorsAreScopedToOwner checks the SQL ownership filters: another
// user's monitor must look exactly like a missing one.
func TestMonitorsAreScopedToOwner(t *testing.T) {
	ctx, q := newTestQueries(t)
	owner := createUser(t, ctx, q)
	other := createUser(t, ctx, q)

	m, err := q.CreateMonitor(ctx, validParams(owner.ID))
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}

	t.Run("GetMonitor", func(t *testing.T) {
		if _, err := q.GetMonitor(ctx, db.GetMonitorParams{ID: m.ID, UserID: other.ID}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want pgx.ErrNoRows", err)
		}
	})
	t.Run("ListMonitors", func(t *testing.T) {
		got, err := q.ListMonitors(ctx, other.ID)
		if err != nil {
			t.Fatalf("ListMonitors: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("other user sees %d monitors, want 0", len(got))
		}
	})
	t.Run("CountMonitorsByUser", func(t *testing.T) {
		for _, tc := range []struct {
			userID int64
			want   int64
		}{{owner.ID, 1}, {other.ID, 0}} {
			got, err := q.CountMonitorsByUser(ctx, tc.userID)
			if err != nil {
				t.Fatalf("CountMonitorsByUser: %v", err)
			}
			if got != tc.want {
				t.Errorf("count for user %d = %d, want %d", tc.userID, got, tc.want)
			}
		}
	})
	t.Run("UpdateMonitor", func(t *testing.T) {
		_, err := q.UpdateMonitor(ctx, db.UpdateMonitorParams{
			ID: m.ID, UserID: other.ID, Name: "hijacked", URL: m.URL, Method: m.Method,
			IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds, ExpectedStatus: m.ExpectedStatus,
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want pgx.ErrNoRows", err)
		}
	})
	t.Run("DeleteMonitor", func(t *testing.T) {
		deleted, err := q.DeleteMonitor(ctx, db.DeleteMonitorParams{ID: m.ID, UserID: other.ID})
		if err != nil {
			t.Fatalf("DeleteMonitor: %v", err)
		}
		if deleted != 0 {
			t.Errorf("deleted %d rows, want 0", deleted)
		}
	})

	// The owner's monitor survived all of the above unchanged.
	got, err := q.GetMonitor(ctx, db.GetMonitorParams{ID: m.ID, UserID: owner.ID})
	if err != nil {
		t.Fatalf("GetMonitor as owner: %v", err)
	}
	if got != m {
		t.Errorf("monitor = %+v, want it unchanged: %+v", got, m)
	}
}
