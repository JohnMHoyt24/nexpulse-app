package db_test

// Integration tests for the check-result queries and ListDueMonitors. Like
// monitors_test.go they need TEST_DATABASE_URL and run inside a transaction
// that is rolled back, so the database may already hold other rows; tests
// only look at rows they created.
//
// This file is hand-written; sqlc only overwrites the files it generates.

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

func createMonitor(t *testing.T, ctx context.Context, q *db.Queries, userID int64) db.Monitor {
	t.Helper()
	m, err := q.CreateMonitor(ctx, validParams(userID))
	if err != nil {
		t.Fatalf("CreateMonitor: %v", err)
	}
	return m
}

func recordResult(t *testing.T, ctx context.Context, q *db.Queries, monitorID int64, checkedAt time.Time, isUp bool, responseMs int32) db.CheckResult {
	t.Helper()
	params := db.CreateCheckResultParams{MonitorID: monitorID, CheckedAt: checkedAt, IsUp: isUp}
	if responseMs > 0 {
		params.StatusCode = pgtype.Int4{Int32: 200, Valid: true}
		params.ResponseTimeMs = pgtype.Int4{Int32: responseMs, Valid: true}
	} else {
		params.ErrorMessage = pgtype.Text{String: "timed out", Valid: true}
	}
	r, err := q.CreateCheckResult(ctx, params)
	if err != nil {
		t.Fatalf("CreateCheckResult: %v", err)
	}
	return r
}

func TestListDueMonitors(t *testing.T) {
	ctx, q := newTestQueries(t)
	now := time.Now()
	user := createUser(t, ctx, q)

	neverChecked := createMonitor(t, ctx, q, user.ID)

	recentlyChecked := createMonitor(t, ctx, q, user.ID)
	recordResult(t, ctx, q, recentlyChecked.ID, now.Add(-10*time.Second), true, 50)

	overdue := createMonitor(t, ctx, q, user.ID) // interval is 60s
	recordResult(t, ctx, q, overdue.ID, now.Add(-2*time.Minute), true, 50)

	paused := createMonitor(t, ctx, q, user.ID)
	if _, err := q.UpdateMonitor(ctx, db.UpdateMonitorParams{
		ID: paused.ID, UserID: user.ID, Name: paused.Name, URL: paused.URL, Method: paused.Method,
		IntervalSeconds: paused.IntervalSeconds, TimeoutSeconds: paused.TimeoutSeconds,
		ExpectedStatus: paused.ExpectedStatus, IsActive: false,
	}); err != nil {
		t.Fatalf("UpdateMonitor: %v", err)
	}

	due, err := q.ListDueMonitors(ctx)
	if err != nil {
		t.Fatalf("ListDueMonitors: %v", err)
	}
	dueIDs := map[int64]bool{}
	for _, m := range due {
		dueIDs[m.ID] = true
	}

	tests := []struct {
		name    string
		id      int64
		wantDue bool
	}{
		{"never checked is due", neverChecked.ID, true},
		{"checked within interval is not due", recentlyChecked.ID, false},
		{"checked longer ago than interval is due", overdue.ID, true},
		{"paused is never due", paused.ID, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if dueIDs[tt.id] != tt.wantDue {
				t.Errorf("due = %v, want %v", dueIDs[tt.id], tt.wantDue)
			}
		})
	}
}

func TestCheckResultQueries(t *testing.T) {
	ctx, q := newTestQueries(t)
	now := time.Now()
	user := createUser(t, ctx, q)
	stranger := createUser(t, ctx, q)

	m := createMonitor(t, ctx, q, user.ID)
	old := recordResult(t, ctx, q, m.ID, now.Add(-48*time.Hour), true, 999) // outside 24h window
	up := recordResult(t, ctx, q, m.ID, now.Add(-2*time.Minute), true, 100)
	down := recordResult(t, ctx, q, m.ID, now.Add(-1*time.Minute), false, 0)
	newestUp := recordResult(t, ctx, q, m.ID, now, true, 300)

	t.Run("ListCheckResults is newest first and limited", func(t *testing.T) {
		got, err := q.ListCheckResults(ctx, db.ListCheckResultsParams{MonitorID: m.ID, RowLimit: 3})
		if err != nil {
			t.Fatalf("ListCheckResults: %v", err)
		}
		wantIDs := []int64{newestUp.ID, down.ID, up.ID}
		if len(got) != len(wantIDs) {
			t.Fatalf("got %d results, want %d", len(got), len(wantIDs))
		}
		for i, id := range wantIDs {
			if got[i].ID != id {
				t.Errorf("results[%d].ID = %d, want %d", i, got[i].ID, id)
			}
		}
	})

	t.Run("ListRecentCheckResults limits per monitor", func(t *testing.T) {
		other := createMonitor(t, ctx, q, user.ID)
		otherResult := recordResult(t, ctx, q, other.ID, now, true, 10)

		got, err := q.ListRecentCheckResults(ctx, db.ListRecentCheckResultsParams{PerMonitor: 2, UserID: user.ID})
		if err != nil {
			t.Fatalf("ListRecentCheckResults: %v", err)
		}
		var mine, others []int64
		for _, r := range got {
			switch r.MonitorID {
			case m.ID:
				mine = append(mine, r.ID)
			case other.ID:
				others = append(others, r.ID)
			}
		}
		if len(mine) != 2 || mine[0] != newestUp.ID || mine[1] != down.ID {
			t.Errorf("monitor results = %v, want [%d %d]", mine, newestUp.ID, down.ID)
		}
		if len(others) != 1 || others[0] != otherResult.ID {
			t.Errorf("other monitor results = %v, want [%d]", others, otherResult.ID)
		}
	})

	t.Run("ListUptimeStats covers only the window", func(t *testing.T) {
		got, err := q.ListUptimeStats(ctx, db.ListUptimeStatsParams{UserID: user.ID, Since: now.Add(-24 * time.Hour)})
		if err != nil {
			t.Fatalf("ListUptimeStats: %v", err)
		}
		var row *db.ListUptimeStatsRow
		for i := range got {
			if got[i].MonitorID == m.ID {
				row = &got[i]
			}
		}
		if row == nil {
			t.Fatal("no stats row for the monitor")
		}
		// old is outside the window; down has no response time.
		want := db.ListUptimeStatsRow{MonitorID: m.ID, TotalChecks: 3, UpChecks: 2, RespondedChecks: 2, AvgResponseTimeMs: 200}
		if *row != want {
			t.Errorf("stats = %+v, want %+v (old result id %d should be excluded)", *row, want, old.ID)
		}
	})

	t.Run("other users see none of the results", func(t *testing.T) {
		recent, err := q.ListRecentCheckResults(ctx, db.ListRecentCheckResultsParams{PerMonitor: 10, UserID: stranger.ID})
		if err != nil {
			t.Fatalf("ListRecentCheckResults: %v", err)
		}
		stats, err := q.ListUptimeStats(ctx, db.ListUptimeStatsParams{UserID: stranger.ID, Since: now.Add(-24 * time.Hour)})
		if err != nil {
			t.Fatalf("ListUptimeStats: %v", err)
		}
		if len(recent) != 0 || len(stats) != 0 {
			t.Errorf("stranger sees %d results and %d stats rows, want 0 and 0", len(recent), len(stats))
		}
	})

	t.Run("deleting the monitor deletes its results", func(t *testing.T) {
		if _, err := q.DeleteMonitor(ctx, db.DeleteMonitorParams{ID: m.ID, UserID: user.ID}); err != nil {
			t.Fatalf("DeleteMonitor: %v", err)
		}
		got, err := q.ListCheckResults(ctx, db.ListCheckResultsParams{MonitorID: m.ID, RowLimit: 10})
		if err != nil {
			t.Fatalf("ListCheckResults: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d results after delete, want 0", len(got))
		}
	})
}
