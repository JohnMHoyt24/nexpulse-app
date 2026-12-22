package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	defaultResultsLimit = 50
	maxResultsLimit     = 500

	// statusRecentResults is how many recent results per monitor the status
	// endpoint returns, enough for a small history bar on the dashboard.
	statusRecentResults = 30

	// uptimeWindow is the period the status endpoint's uptime figures cover.
	uptimeWindow = 24 * time.Hour
)

// uptimeSummary describes a monitor's checks over uptimeWindow. The pointer
// fields are null when there were no checks, so "no data" can't be mistaken
// for 0% uptime.
type uptimeSummary struct {
	TotalChecks       int64    `json:"total_checks"`
	UpChecks          int64    `json:"up_checks"`
	UptimePercent     *float64 `json:"uptime_percent"`
	AvgResponseTimeMs *int32   `json:"avg_response_time_ms"`
}

// monitorStatus is one entry in the /api/status response.
type monitorStatus struct {
	MonitorID int64            `json:"monitor_id"`
	Recent    []db.CheckResult `json:"recent"` // newest first; Recent[0] is the current state
	Uptime24h uptimeSummary    `json:"uptime_24h"`
}

// parseResultsLimit reads the optional ?limit= query value. If it returns
// false, it has already written a 400 response.
func parseResultsLimit(w http.ResponseWriter, r *http.Request) (int32, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultResultsLimit, true
	}
	limit, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || limit < 1 || limit > maxResultsLimit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be an integer between 1 and %d", maxResultsLimit))
		return 0, false
	}
	return int32(limit), true
}

func (s *Server) handleListCheckResults(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMonitorID(w, r)
	if !ok {
		return
	}
	limit, ok := parseResultsLimit(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	// Look the monitor up first so an unknown ID is a 404, not an empty list.
	// SECURITY: this lookup is also the ownership check; ListCheckResults
	// itself doesn't filter by user, so don't remove it.
	if _, err := s.queries.GetMonitor(ctx, db.GetMonitorParams{ID: id, UserID: userFromContext(ctx).ID}); errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	} else if err != nil {
		serverError(w, "list check results: get monitor", err)
		return
	}

	results, err := s.queries.ListCheckResults(ctx, db.ListCheckResultsParams{MonitorID: id, RowLimit: limit})
	if err != nil {
		serverError(w, "list check results", err)
		return
	}
	writeJSON(w, http.StatusOK, results)
}

// handleStatus returns recent results and 24-hour uptime for every monitor
// the user owns that has been checked, in one response, so the dashboard doesn't need a
// request per monitor. Monitors with no results are left out.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	userID := userFromContext(ctx).ID

	recent, err := s.queries.ListRecentCheckResults(ctx, db.ListRecentCheckResultsParams{
		PerMonitor: statusRecentResults,
		UserID:     userID,
	})
	if err != nil {
		serverError(w, "status: list recent results", err)
		return
	}
	stats, err := s.queries.ListUptimeStats(ctx, db.ListUptimeStatsParams{
		UserID: userID,
		Since:  time.Now().Add(-uptimeWindow),
	})
	if err != nil {
		serverError(w, "status: list uptime stats", err)
		return
	}

	writeJSON(w, http.StatusOK, buildStatuses(recent, stats))
}

// buildStatuses groups results by monitor and attaches each monitor's
// uptime. recent must be ordered by monitor, newest first, as
// ListRecentCheckResults returns it. The output is ordered by monitor ID.
func buildStatuses(recent []db.CheckResult, stats []db.ListUptimeStatsRow) []monitorStatus {
	statuses := []monitorStatus{}
	index := map[int64]int{} // monitor ID → position in statuses

	entry := func(monitorID int64) *monitorStatus {
		i, ok := index[monitorID]
		if !ok {
			i = len(statuses)
			index[monitorID] = i
			statuses = append(statuses, monitorStatus{MonitorID: monitorID, Recent: []db.CheckResult{}})
		}
		return &statuses[i]
	}

	for _, res := range recent {
		st := entry(res.MonitorID)
		st.Recent = append(st.Recent, res)
	}
	for _, row := range stats {
		entry(row.MonitorID).Uptime24h = summarizeUptime(row)
	}

	// A monitor can appear in stats but not recent if a result was written
	// between the two queries, so sort rather than trust insertion order.
	slices.SortFunc(statuses, func(a, b monitorStatus) int {
		return cmp.Compare(a.MonitorID, b.MonitorID)
	})
	return statuses
}

func summarizeUptime(row db.ListUptimeStatsRow) uptimeSummary {
	summary := uptimeSummary{TotalChecks: row.TotalChecks, UpChecks: row.UpChecks}
	if row.TotalChecks > 0 {
		percent := float64(row.UpChecks) * 100 / float64(row.TotalChecks)
		summary.UptimePercent = &percent
	}
	// Failed connections have no response time, so the average only means
	// something when at least one check got a response.
	if row.RespondedChecks > 0 {
		avg := row.AvgResponseTimeMs
		summary.AvgResponseTimeMs = &avg
	}
	return summary
}
