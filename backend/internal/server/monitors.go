package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

// Limits and defaults for monitor fields. The interval and timeout ranges
// mirror the CHECK constraints in the init_schema migration so bad input is
// rejected with a 400 here instead of surfacing as a database error.
const (
	maxNameRunes = 100
	maxURLBytes  = 2048

	defaultMethod          = http.MethodGet
	defaultIntervalSeconds = 60
	defaultTimeoutSeconds  = 10
	defaultExpectedStatus  = http.StatusOK

	minIntervalSeconds = 30
	maxIntervalSeconds = 3600
	minTimeoutSeconds  = 1
	maxTimeoutSeconds  = 30
	minExpectedStatus  = 100
	maxExpectedStatus  = 599

	// dbTimeout bounds every monitor query so a slow database can't hold a
	// request open until the server's WriteTimeout.
	dbTimeout = 5 * time.Second
)

// monitorInput is the JSON body accepted by create and update.
type monitorInput struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	Method          string `json:"method"`
	IntervalSeconds int32  `json:"interval_seconds"`
	TimeoutSeconds  int32  `json:"timeout_seconds"`
	ExpectedStatus  int32  `json:"expected_status"`
	IsActive        *bool  `json:"is_active"`
}

// normalize trims whitespace and fills in defaults for omitted fields.
func (in *monitorInput) normalize() {
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	in.Method = strings.TrimSpace(in.Method)

	if in.Method == "" {
		in.Method = defaultMethod
	}
	if in.IntervalSeconds == 0 {
		in.IntervalSeconds = defaultIntervalSeconds
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = defaultTimeoutSeconds
	}
	if in.ExpectedStatus == 0 {
		in.ExpectedStatus = defaultExpectedStatus
	}
	if in.IsActive == nil {
		active := true
		in.IsActive = &active
	}
}

// validateURL returns an error message, or "" if raw is a valid http(s) URL.
//
// This only checks the URL's shape. Blocking private, loopback, and metadata
// addresses must happen in the checker at dial time, because a public
// hostname can resolve to a private IP (DNS rebinding).
func validateURL(raw string) string {
	if raw == "" {
		return "is required"
	}
	if len(raw) > maxURLBytes {
		return fmt.Sprintf("must be at most %d characters", maxURLBytes)
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil {
		return "must be a valid URL"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "must use http or https"
	}
	if u.Host == "" {
		return "must include a host"
	}
	return ""
}

// validate returns a map of field name to error message. An empty map means
// the input is valid. Call normalize first so defaults are in place.
func (in *monitorInput) validate() map[string]string {
	errs := map[string]string{}

	switch {
	case in.Name == "":
		errs["name"] = "is required"
	case utf8.RuneCountInString(in.Name) > maxNameRunes:
		errs["name"] = fmt.Sprintf("must be at most %d characters", maxNameRunes)
	}

	if msg := validateURL(in.URL); msg != "" {
		errs["url"] = msg
	}

	// Allowlist, matching the method CHECK constraint in the schema.
	if in.Method != http.MethodGet && in.Method != http.MethodHead {
		errs["method"] = "must be GET or HEAD"
	}

	if in.IntervalSeconds < minIntervalSeconds || in.IntervalSeconds > maxIntervalSeconds {
		errs["interval_seconds"] = fmt.Sprintf("must be between %d and %d", minIntervalSeconds, maxIntervalSeconds)
	}

	switch {
	case in.TimeoutSeconds < minTimeoutSeconds || in.TimeoutSeconds > maxTimeoutSeconds:
		errs["timeout_seconds"] = fmt.Sprintf("must be between %d and %d", minTimeoutSeconds, maxTimeoutSeconds)
	case in.TimeoutSeconds >= in.IntervalSeconds:
		// A check must finish before the next one is due, so checks never overlap.
		errs["timeout_seconds"] = "must be less than interval_seconds"
	}

	if in.ExpectedStatus < minExpectedStatus || in.ExpectedStatus > maxExpectedStatus {
		errs["expected_status"] = fmt.Sprintf("must be between %d and %d", minExpectedStatus, maxExpectedStatus)
	}

	return errs
}

// decodeMonitorInput reads, normalizes, and validates a monitor body. If it
// returns false, it has already written a 400 response.
func decodeMonitorInput(w http.ResponseWriter, r *http.Request) (monitorInput, bool) {
	var in monitorInput
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return in, false
	}

	in.normalize()
	if errs := in.validate(); len(errs) > 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "validation failed", Fields: errs})
		return in, false
	}
	return in, true
}

// parseMonitorID reads the {id} path value. If it returns false, it has
// already written a 400 response.
func parseMonitorID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "id must be a positive integer")
		return 0, false
	}
	return id, true
}

func (s *Server) handleListMonitors(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	monitors, err := s.queries.ListMonitors(ctx, userFromContext(ctx).ID)
	if err != nil {
		serverError(w, "list monitors", err)
		return
	}
	writeJSON(w, http.StatusOK, monitors)
}

func (s *Server) handleCreateMonitor(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeMonitorInput(w, r)
	if !ok {
		return
	}
	// CreateMonitor always inserts active monitors. Reject an explicit false
	// rather than silently ignoring it; pausing is done with PUT.
	if !*in.IsActive {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error:  "validation failed",
			Fields: map[string]string{"is_active": "cannot be false on create; use PUT to pause a monitor"},
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	userID := userFromContext(ctx).ID

	// Count then insert can let two simultaneous creates both slip under the
	// limit by one. That's acceptable for a soft abuse limit and avoids
	// locking.
	count, err := s.queries.CountMonitorsByUser(ctx, userID)
	if err != nil {
		serverError(w, "create monitor: count monitors", err)
		return
	}
	if count >= int64(s.cfg.MaxMonitorsPerUser) {
		writeError(w, http.StatusForbidden, fmt.Sprintf("monitor limit reached: an account can have at most %d monitors", s.cfg.MaxMonitorsPerUser))
		return
	}

	monitor, err := s.queries.CreateMonitor(ctx, db.CreateMonitorParams{
		UserID:          userID,
		Name:            in.Name,
		URL:             in.URL,
		Method:          in.Method,
		IntervalSeconds: in.IntervalSeconds,
		TimeoutSeconds:  in.TimeoutSeconds,
		ExpectedStatus:  in.ExpectedStatus,
	})
	if err != nil {
		serverError(w, "create monitor", err)
		return
	}
	writeJSON(w, http.StatusCreated, monitor)
}

func (s *Server) handleGetMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMonitorID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	monitor, err := s.queries.GetMonitor(ctx, db.GetMonitorParams{ID: id, UserID: userFromContext(ctx).ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		serverError(w, "get monitor", err)
		return
	}
	writeJSON(w, http.StatusOK, monitor)
}

func (s *Server) handleUpdateMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMonitorID(w, r)
	if !ok {
		return
	}
	in, ok := decodeMonitorInput(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	monitor, err := s.queries.UpdateMonitor(ctx, db.UpdateMonitorParams{
		ID:              id,
		UserID:          userFromContext(ctx).ID,
		Name:            in.Name,
		URL:             in.URL,
		Method:          in.Method,
		IntervalSeconds: in.IntervalSeconds,
		TimeoutSeconds:  in.TimeoutSeconds,
		ExpectedStatus:  in.ExpectedStatus,
		IsActive:        *in.IsActive,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		serverError(w, "update monitor", err)
		return
	}
	writeJSON(w, http.StatusOK, monitor)
}

func (s *Server) handleDeleteMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMonitorID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()

	deleted, err := s.queries.DeleteMonitor(ctx, db.DeleteMonitorParams{ID: id, UserID: userFromContext(ctx).ID})
	if err != nil {
		serverError(w, "delete monitor", err)
		return
	}
	if deleted == 0 {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
