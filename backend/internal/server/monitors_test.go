package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

func TestMonitorInputValidate(t *testing.T) {
	tests := []struct {
		name      string
		in        monitorInput
		wantField string // "" means the input should be valid
	}{
		{"minimal input gets valid defaults", monitorInput{Name: "a", URL: "https://example.com"}, ""},
		{"HEAD method is allowed", monitorInput{Name: "a", URL: "http://example.com", Method: "HEAD"}, ""},
		{"name is trimmed then required", monitorInput{Name: "   ", URL: "https://example.com"}, "name"},
		{"name over limit", monitorInput{Name: strings.Repeat("é", maxNameRunes+1), URL: "https://example.com"}, "name"},
		{"name at limit counts runes, not bytes", monitorInput{Name: strings.Repeat("é", maxNameRunes), URL: "https://example.com"}, ""},
		{"url required", monitorInput{Name: "a"}, "url"},
		{"url too long", monitorInput{Name: "a", URL: "https://example.com/" + strings.Repeat("a", maxURLBytes)}, "url"},
		{"url must be absolute", monitorInput{Name: "a", URL: "example.com"}, "url"},
		{"url scheme must be http(s)", monitorInput{Name: "a", URL: "ftp://example.com"}, "url"},
		{"url needs a host", monitorInput{Name: "a", URL: "http:///path"}, "url"},
		{"method outside allowlist", monitorInput{Name: "a", URL: "https://example.com", Method: "POST"}, "method"},
		{"method is case sensitive", monitorInput{Name: "a", URL: "https://example.com", Method: "get"}, "method"},
		{"interval below min", monitorInput{Name: "a", URL: "https://example.com", IntervalSeconds: minIntervalSeconds - 1}, "interval_seconds"},
		{"interval above max", monitorInput{Name: "a", URL: "https://example.com", IntervalSeconds: maxIntervalSeconds + 1}, "interval_seconds"},
		{"negative interval", monitorInput{Name: "a", URL: "https://example.com", IntervalSeconds: -1}, "interval_seconds"},
		{"timeout above max", monitorInput{Name: "a", URL: "https://example.com", TimeoutSeconds: maxTimeoutSeconds + 1}, "timeout_seconds"},
		{"timeout must be below interval", monitorInput{Name: "a", URL: "https://example.com", IntervalSeconds: 30, TimeoutSeconds: 30}, "timeout_seconds"},
		{"expected status too low", monitorInput{Name: "a", URL: "https://example.com", ExpectedStatus: 99}, "expected_status"},
		{"expected status too high", monitorInput{Name: "a", URL: "https://example.com", ExpectedStatus: 600}, "expected_status"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := tt.in
			in.normalize()
			errs := in.validate()

			if tt.wantField == "" {
				if len(errs) != 0 {
					t.Fatalf("validate() = %v, want no errors", errs)
				}
				return
			}
			if _, ok := errs[tt.wantField]; !ok {
				t.Errorf("validate() = %v, want an error for %q", errs, tt.wantField)
			}
		})
	}
}

func TestMonitorInputNormalizeDefaults(t *testing.T) {
	in := monitorInput{Name: "  a  ", URL: "  https://example.com  "}
	in.normalize()

	if in.Name != "a" || in.URL != "https://example.com" {
		t.Errorf("did not trim: name=%q url=%q", in.Name, in.URL)
	}
	if in.Method != defaultMethod || in.IntervalSeconds != defaultIntervalSeconds ||
		in.TimeoutSeconds != defaultTimeoutSeconds || in.ExpectedStatus != defaultExpectedStatus {
		t.Errorf("defaults not applied: %+v", in)
	}
	if in.IsActive == nil || !*in.IsActive {
		t.Errorf("IsActive default = %v, want true", in.IsActive)
	}
}

func TestListMonitors(t *testing.T) {
	tests := []struct {
		name       string
		q          *fakeQuerier
		wantStatus int
		wantCount  int
	}{
		{"returns monitors", &fakeQuerier{monitors: []db.Monitor{sampleMonitor, sampleMonitor}}, http.StatusOK, 2},
		{"empty list", &fakeQuerier{monitors: []db.Monitor{}}, http.StatusOK, 0},
		{"database error", &fakeQuerier{err: errDatabase}, http.StatusInternalServerError, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.q, http.MethodGet, "/api/monitors", "")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus != http.StatusOK {
				assertGenericServerError(t, rec)
				return
			}
			var got []db.Monitor
			if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
				t.Fatalf("could not decode body: %v", err)
			}
			if got == nil || len(got) != tt.wantCount {
				t.Errorf("got %v monitors, want %d (and a JSON array, not null)", got, tt.wantCount)
			}
		})
	}
}

func TestCreateMonitor(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		dbErr      error
		wantStatus int
		wantField  string // field expected in the validation error, if any
		wantCalled bool
	}{
		{name: "valid body", body: validBody, wantStatus: http.StatusCreated, wantCalled: true},
		{name: "explicit is_active true", body: `{"name":"a","url":"https://example.com","is_active":true}`, wantStatus: http.StatusCreated, wantCalled: true},
		{name: "is_active false rejected", body: `{"name":"a","url":"https://example.com","is_active":false}`, wantStatus: http.StatusBadRequest, wantField: "is_active"},
		{name: "empty body", body: "", wantStatus: http.StatusBadRequest},
		{name: "malformed JSON", body: `{"name":`, wantStatus: http.StatusBadRequest},
		{name: "unknown field", body: `{"name":"a","url":"https://example.com","admin":true}`, wantStatus: http.StatusBadRequest},
		{name: "two JSON objects", body: validBody + validBody, wantStatus: http.StatusBadRequest},
		{name: "oversized body", body: `{"name":"` + strings.Repeat("a", maxBodyBytes) + `"}`, wantStatus: http.StatusBadRequest},
		{name: "invalid url", body: `{"name":"a","url":"javascript:alert(1)"}`, wantStatus: http.StatusBadRequest, wantField: "url"},
		{name: "invalid interval", body: `{"name":"a","url":"https://example.com","interval_seconds":5}`, wantStatus: http.StatusBadRequest, wantField: "interval_seconds"},
		{name: "database error", body: validBody, dbErr: errDatabase, wantStatus: http.StatusInternalServerError, wantCalled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, err: tt.dbErr}
			rec := serve(t, q, http.MethodPost, "/api/monitors", tt.body)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if called := q.calls > 0; called != tt.wantCalled {
				t.Errorf("querier called = %v, want %v", called, tt.wantCalled)
			}

			switch {
			case tt.wantStatus == http.StatusInternalServerError:
				assertGenericServerError(t, rec)
			case tt.wantField != "":
				if got := decodeError(t, rec); got.Fields[tt.wantField] == "" {
					t.Errorf("fields = %v, want an error for %q", got.Fields, tt.wantField)
				}
			}
		})
	}
}

func TestCreateMonitorPassesNormalizedParams(t *testing.T) {
	q := &fakeQuerier{monitor: sampleMonitor}
	rec := serve(t, q, http.MethodPost, "/api/monitors", `{"name":"  Example  ","url":"https://example.com","method":"HEAD"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusCreated)
	}

	want := db.CreateMonitorParams{
		UserID:          testUser.ID,
		Name:            "Example",
		URL:             "https://example.com",
		Method:          http.MethodHead,
		IntervalSeconds: defaultIntervalSeconds,
		TimeoutSeconds:  defaultTimeoutSeconds,
		ExpectedStatus:  defaultExpectedStatus,
	}
	if q.gotCreate != want {
		t.Errorf("CreateMonitor params = %+v, want %+v", q.gotCreate, want)
	}

	var got db.Monitor
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("could not decode body: %v", err)
	}
	if got != sampleMonitor {
		t.Errorf("body = %+v, want %+v", got, sampleMonitor)
	}
}

func TestGetMonitor(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		dbErr      error
		wantStatus int
		wantID     int64
	}{
		{"found", "/api/monitors/7", nil, http.StatusOK, 7},
		{"not found", "/api/monitors/7", pgx.ErrNoRows, http.StatusNotFound, 7},
		// A wrapped ErrNoRows must still map to 404, i.e. handlers use errors.Is.
		{"wrapped not found", "/api/monitors/7", fmt.Errorf("get: %w", pgx.ErrNoRows), http.StatusNotFound, 7},
		{"database error", "/api/monitors/7", errDatabase, http.StatusInternalServerError, 7},
		{"non-numeric id", "/api/monitors/abc", nil, http.StatusBadRequest, 0},
		{"zero id", "/api/monitors/0", nil, http.StatusBadRequest, 0},
		{"negative id", "/api/monitors/-1", nil, http.StatusBadRequest, 0},
		{"id overflows int64", "/api/monitors/99999999999999999999", nil, http.StatusBadRequest, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, err: tt.dbErr}
			rec := serve(t, q, http.MethodGet, tt.path, "")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if q.gotID != tt.wantID {
				t.Errorf("queried id = %d, want %d", q.gotID, tt.wantID)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
			}
		})
	}
}

func TestUpdateMonitor(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		dbErr      error
		wantStatus int
		wantCalled bool
	}{
		{"valid update", "/api/monitors/7", `{"name":"a","url":"https://example.com","is_active":false}`, nil, http.StatusOK, true},
		{"not found", "/api/monitors/7", validBody, pgx.ErrNoRows, http.StatusNotFound, true},
		{"database error", "/api/monitors/7", validBody, errDatabase, http.StatusInternalServerError, true},
		{"bad id", "/api/monitors/abc", validBody, nil, http.StatusBadRequest, false},
		{"invalid body", "/api/monitors/7", `{"name":""}`, nil, http.StatusBadRequest, false},
		{"unknown field", "/api/monitors/7", `{"id":8,"name":"a","url":"https://example.com"}`, nil, http.StatusBadRequest, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, err: tt.dbErr}
			rec := serve(t, q, http.MethodPut, tt.path, tt.body)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if called := q.calls > 0; called != tt.wantCalled {
				t.Errorf("querier called = %v, want %v", called, tt.wantCalled)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
			}
		})
	}
}

func TestUpdateMonitorPassesParams(t *testing.T) {
	q := &fakeQuerier{monitor: sampleMonitor}
	body := `{"name":"a","url":"https://example.com","interval_seconds":120,"timeout_seconds":20,"expected_status":204,"is_active":false}`
	rec := serve(t, q, http.MethodPut, "/api/monitors/42", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	want := db.UpdateMonitorParams{
		ID:              42,
		UserID:          testUser.ID,
		Name:            "a",
		URL:             "https://example.com",
		Method:          defaultMethod,
		IntervalSeconds: 120,
		TimeoutSeconds:  20,
		ExpectedStatus:  http.StatusNoContent,
		IsActive:        false,
	}
	if q.gotUpdate != want {
		t.Errorf("UpdateMonitor params = %+v, want %+v", q.gotUpdate, want)
	}
}

func TestDeleteMonitor(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		rowsAffected int64
		dbErr        error
		wantStatus   int
	}{
		{"deleted", "/api/monitors/7", 1, nil, http.StatusNoContent},
		{"not found", "/api/monitors/7", 0, nil, http.StatusNotFound},
		{"database error", "/api/monitors/7", 0, errDatabase, http.StatusInternalServerError},
		{"bad id", "/api/monitors/abc", 0, nil, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{rowsAffected: tt.rowsAffected, err: tt.dbErr}
			rec := serve(t, q, http.MethodDelete, tt.path, "")

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusNoContent && rec.Body.Len() != 0 {
				t.Errorf("204 response has body %q", rec.Body)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
			}
		})
	}
}

func TestCreateMonitorLimit(t *testing.T) {
	tests := []struct {
		name       string
		count      int64
		countErr   error
		wantStatus int
		wantCreate bool
	}{
		{"under the limit", int64(testConfig.MaxMonitorsPerUser - 1), nil, http.StatusCreated, true},
		{"at the limit", int64(testConfig.MaxMonitorsPerUser), nil, http.StatusForbidden, false},
		{"count fails", 0, errDatabase, http.StatusInternalServerError, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, monitorCount: tt.count, countErr: tt.countErr}
			rec := serve(t, q, http.MethodPost, "/api/monitors", validBody)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if q.gotUserID != testUser.ID {
				t.Errorf("counted monitors of user %d, want %d", q.gotUserID, testUser.ID)
			}
			if created := q.gotCreate != (db.CreateMonitorParams{}); created != tt.wantCreate {
				t.Errorf("CreateMonitor called = %v, want %v", created, tt.wantCreate)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
			}
		})
	}
}

// TestMonitorRoutesScopeToUser checks that every monitor route passes the
// logged-in user's ID to its query. The SQL does the filtering (covered by
// the internal/db integration tests); this makes sure handlers always ask.
func TestMonitorRoutesScopeToUser(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		gotID  func(q *fakeQuerier) int64
	}{
		{"list", http.MethodGet, "/api/monitors", "", func(q *fakeQuerier) int64 { return q.gotUserID }},
		{"create", http.MethodPost, "/api/monitors", validBody, func(q *fakeQuerier) int64 { return q.gotCreate.UserID }},
		{"get", http.MethodGet, "/api/monitors/7", "", func(q *fakeQuerier) int64 { return q.gotUserID }},
		{"update", http.MethodPut, "/api/monitors/7", validBody, func(q *fakeQuerier) int64 { return q.gotUpdate.UserID }},
		{"delete", http.MethodDelete, "/api/monitors/7", "", func(q *fakeQuerier) int64 { return q.gotUserID }},
		{"results", http.MethodGet, "/api/monitors/7/results", "", func(q *fakeQuerier) int64 { return q.gotUserID }},
		{"status", http.MethodGet, "/api/status", "", func(q *fakeQuerier) int64 { return q.gotUserID }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, rowsAffected: 1}
			rec := serve(t, q, tt.method, tt.path, tt.body)

			if rec.Code >= 400 {
				t.Fatalf("status = %d, want success (body %s)", rec.Code, rec.Body)
			}
			if got := tt.gotID(q); got != testUser.ID {
				t.Errorf("query user ID = %d, want %d", got, testUser.ID)
			}
		})
	}
}

// TestMonitorRoutesRequireSession checks that no monitor route runs a query
// without a logged-in user.
func TestMonitorRoutesRequireSession(t *testing.T) {
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/monitors", ""},
		{http.MethodPost, "/api/monitors", validBody},
		{http.MethodGet, "/api/monitors/7", ""},
		{http.MethodPut, "/api/monitors/7", validBody},
		{http.MethodDelete, "/api/monitors/7", ""},
		{http.MethodGet, "/api/monitors/7/results", ""},
		{http.MethodGet, "/api/status", ""},
		{http.MethodGet, "/api/auth/me", ""},
	}

	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor, rowsAffected: 1}
			rec := serveRequest(q, newRequest(rt.method, rt.path, rt.body))

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
			if q.calls != 0 {
				t.Errorf("querier called %d times without a session", q.calls)
			}
		})
	}
}
