package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

var sampleResult = db.CheckResult{
	ID:             1,
	MonitorID:      7,
	CheckedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	IsUp:           true,
	StatusCode:     pgtype.Int4{Int32: http.StatusOK, Valid: true},
	ResponseTimeMs: pgtype.Int4{Int32: 120, Valid: true},
}

func TestListCheckResults(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		monitorErr error
		resultsErr error
		wantStatus int
		wantLimit  int32 // checked only on success
	}{
		{"default limit", "/api/monitors/7/results", nil, nil, http.StatusOK, defaultResultsLimit},
		{"explicit limit", "/api/monitors/7/results?limit=10", nil, nil, http.StatusOK, 10},
		{"max limit", "/api/monitors/7/results?limit=500", nil, nil, http.StatusOK, maxResultsLimit},
		{"limit over max", "/api/monitors/7/results?limit=501", nil, nil, http.StatusBadRequest, 0},
		{"limit zero", "/api/monitors/7/results?limit=0", nil, nil, http.StatusBadRequest, 0},
		{"limit not a number", "/api/monitors/7/results?limit=ten", nil, nil, http.StatusBadRequest, 0},
		{"bad id", "/api/monitors/abc/results", nil, nil, http.StatusBadRequest, 0},
		{"unknown monitor", "/api/monitors/7/results", pgx.ErrNoRows, nil, http.StatusNotFound, 0},
		{"monitor lookup fails", "/api/monitors/7/results", errDatabase, nil, http.StatusInternalServerError, 0},
		{"results query fails", "/api/monitors/7/results", nil, errDatabase, http.StatusInternalServerError, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				monitor:    sampleMonitor,
				err:        tt.monitorErr,
				results:    []db.CheckResult{sampleResult},
				resultsErr: tt.resultsErr,
			}
			rec := serve(t, q, http.MethodGet, tt.path, "")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			switch tt.wantStatus {
			case http.StatusOK:
				want := db.ListCheckResultsParams{MonitorID: 7, RowLimit: tt.wantLimit}
				if q.gotListResults != want {
					t.Errorf("params = %+v, want %+v", q.gotListResults, want)
				}
				var got []db.CheckResult
				if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
					t.Fatalf("decode body: %v", err)
				}
				if len(got) != 1 || got[0].ID != sampleResult.ID {
					t.Errorf("body = %+v, want the sample result", got)
				}
			case http.StatusInternalServerError:
				assertGenericServerError(t, rec)
			}
		})
	}
}

func TestStatus(t *testing.T) {
	tests := []struct {
		name       string
		resultsErr error
		wantStatus int
	}{
		{"ok", nil, http.StatusOK},
		{"database error", errDatabase, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				results:    []db.CheckResult{sampleResult},
				uptime:     []db.ListUptimeStatsRow{{MonitorID: 7, TotalChecks: 4, UpChecks: 3, RespondedChecks: 4, AvgResponseTimeMs: 100}},
				resultsErr: tt.resultsErr,
			}
			before := time.Now()
			rec := serve(t, q, http.MethodGet, "/api/status", "")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
				return
			}

			if q.gotUserID != testUser.ID {
				t.Errorf("user ID = %d, want %d", q.gotUserID, testUser.ID)
			}
			if q.gotPerMonitor != statusRecentResults {
				t.Errorf("per-monitor limit = %d, want %d", q.gotPerMonitor, statusRecentResults)
			}
			wantSince := before.Add(-uptimeWindow)
			if d := q.gotSince.Sub(wantSince); d < 0 || d > time.Minute {
				t.Errorf("since = %v, want about %v", q.gotSince, wantSince)
			}

			var got []monitorStatus
			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if len(got) != 1 || got[0].MonitorID != 7 || len(got[0].Recent) != 1 {
				t.Fatalf("body = %+v, want one status for monitor 7 with one result", got)
			}
			if p := got[0].Uptime24h.UptimePercent; p == nil || *p != 75 {
				t.Errorf("uptime percent = %v, want 75", p)
			}
		})
	}
}

func TestBuildStatuses(t *testing.T) {
	result := func(id, monitorID int64) db.CheckResult {
		return db.CheckResult{ID: id, MonitorID: monitorID}
	}

	recent := []db.CheckResult{result(3, 1), result(2, 1), result(5, 4)}
	stats := []db.ListUptimeStatsRow{
		{MonitorID: 4, TotalChecks: 2, UpChecks: 0, RespondedChecks: 0},
		{MonitorID: 2, TotalChecks: 1, UpChecks: 1, RespondedChecks: 1, AvgResponseTimeMs: 80},
	}

	got := buildStatuses(recent, stats)

	wantIDs := []int64{1, 2, 4}
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d statuses, want %d", len(got), len(wantIDs))
	}
	for i, id := range wantIDs {
		if got[i].MonitorID != id {
			t.Errorf("statuses[%d].MonitorID = %d, want %d", i, got[i].MonitorID, id)
		}
	}

	t.Run("recent results keep their order", func(t *testing.T) {
		if r := got[0].Recent; len(r) != 2 || r[0].ID != 3 || r[1].ID != 2 {
			t.Errorf("monitor 1 recent = %+v, want IDs 3 then 2", r)
		}
	})
	t.Run("monitor with only stats has empty recent, not null", func(t *testing.T) {
		if got[1].Recent == nil {
			t.Error("Recent is nil")
		}
	})
	t.Run("no stats means null uptime", func(t *testing.T) {
		if got[0].Uptime24h.UptimePercent != nil || got[0].Uptime24h.AvgResponseTimeMs != nil {
			t.Errorf("monitor 1 uptime = %+v, want nulls", got[0].Uptime24h)
		}
	})
	t.Run("all checks failed: 0% uptime, null response time", func(t *testing.T) {
		u := got[2].Uptime24h
		if u.UptimePercent == nil || *u.UptimePercent != 0 {
			t.Errorf("uptime percent = %v, want 0", u.UptimePercent)
		}
		if u.AvgResponseTimeMs != nil {
			t.Errorf("avg response time = %d, want null", *u.AvgResponseTimeMs)
		}
	})
	t.Run("average reported when checks responded", func(t *testing.T) {
		if a := got[1].Uptime24h.AvgResponseTimeMs; a == nil || *a != 80 {
			t.Errorf("avg response time = %v, want 80", a)
		}
	})
}
