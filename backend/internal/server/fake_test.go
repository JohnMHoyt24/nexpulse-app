package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

// fakeQuerier is an in-memory db.Querier. Each method returns whatever the
// test configured and records the arguments it was called with.
type fakeQuerier struct {
	monitor      db.Monitor
	monitors     []db.Monitor
	rowsAffected int64
	err          error

	// Check-result methods return these, so a test can make the monitor
	// lookup succeed and the results query fail.
	results    []db.CheckResult
	uptime     []db.ListUptimeStatsRow
	resultsErr error

	monitorCount int64
	countErr     error

	// Auth methods. GetSessionUser returns testUser unless sessionErr is set.
	sessionErr       error
	user             db.User // returned by GetUserByEmail and CreateUser
	userErr          error   // returned by GetUserByEmail
	createUserErr    error
	createSessionErr error
	deleteSessionErr error

	// calls counts monitor and check-result queries only, so tests can tell
	// whether a handler got past validation; session lookups don't count.
	calls          int
	gotID          int64
	gotUserID      int64
	gotCreate      db.CreateMonitorParams
	gotUpdate      db.UpdateMonitorParams
	gotListResults db.ListCheckResultsParams
	gotPerMonitor  int32
	gotSince       time.Time

	gotCreateUser       db.CreateUserParams
	gotSessions         []db.CreateSessionParams
	gotDeletedSession   []byte
	gotPasswordUpdate   db.UpdateUserPasswordHashParams
	expiredSessionPrune int
}

var _ db.Querier = (*fakeQuerier)(nil)

func (f *fakeQuerier) CreateCheckResult(ctx context.Context, arg db.CreateCheckResultParams) (db.CheckResult, error) {
	f.calls++
	return db.CheckResult{}, f.resultsErr
}

func (f *fakeQuerier) ListCheckResults(ctx context.Context, arg db.ListCheckResultsParams) ([]db.CheckResult, error) {
	f.calls++
	f.gotListResults = arg
	return f.results, f.resultsErr
}

func (f *fakeQuerier) ListDueMonitors(ctx context.Context) ([]db.Monitor, error) {
	f.calls++
	return f.monitors, f.err
}

func (f *fakeQuerier) ListRecentCheckResults(ctx context.Context, arg db.ListRecentCheckResultsParams) ([]db.CheckResult, error) {
	f.calls++
	f.gotPerMonitor = arg.PerMonitor
	f.gotUserID = arg.UserID
	return f.results, f.resultsErr
}

func (f *fakeQuerier) ListUptimeStats(ctx context.Context, arg db.ListUptimeStatsParams) ([]db.ListUptimeStatsRow, error) {
	f.calls++
	f.gotSince = arg.Since
	f.gotUserID = arg.UserID
	return f.uptime, f.resultsErr
}

func (f *fakeQuerier) CountMonitorsByUser(ctx context.Context, userID int64) (int64, error) {
	f.calls++
	f.gotUserID = userID
	return f.monitorCount, f.countErr
}

func (f *fakeQuerier) CreateMonitor(ctx context.Context, arg db.CreateMonitorParams) (db.Monitor, error) {
	f.calls++
	f.gotCreate = arg
	return f.monitor, f.err
}

func (f *fakeQuerier) DeleteMonitor(ctx context.Context, arg db.DeleteMonitorParams) (int64, error) {
	f.calls++
	f.gotID = arg.ID
	f.gotUserID = arg.UserID
	return f.rowsAffected, f.err
}

func (f *fakeQuerier) GetMonitor(ctx context.Context, arg db.GetMonitorParams) (db.Monitor, error) {
	f.calls++
	f.gotID = arg.ID
	f.gotUserID = arg.UserID
	return f.monitor, f.err
}

func (f *fakeQuerier) ListMonitors(ctx context.Context, userID int64) ([]db.Monitor, error) {
	f.calls++
	f.gotUserID = userID
	return f.monitors, f.err
}

func (f *fakeQuerier) UpdateMonitor(ctx context.Context, arg db.UpdateMonitorParams) (db.Monitor, error) {
	f.calls++
	f.gotUpdate = arg
	return f.monitor, f.err
}

func (f *fakeQuerier) CreateUser(ctx context.Context, arg db.CreateUserParams) (db.User, error) {
	f.gotCreateUser = arg
	if f.createUserErr != nil {
		return db.User{}, f.createUserErr
	}
	return db.User{ID: f.user.ID, Email: arg.Email, PasswordHash: arg.PasswordHash, CreatedAt: f.user.CreatedAt}, nil
}

func (f *fakeQuerier) GetUserByEmail(ctx context.Context, email string) (db.User, error) {
	return f.user, f.userErr
}

func (f *fakeQuerier) UpdateUserPasswordHash(ctx context.Context, arg db.UpdateUserPasswordHashParams) error {
	f.gotPasswordUpdate = arg
	return nil
}

func (f *fakeQuerier) CreateSession(ctx context.Context, arg db.CreateSessionParams) error {
	f.gotSessions = append(f.gotSessions, arg)
	return f.createSessionErr
}

func (f *fakeQuerier) GetSessionUser(ctx context.Context, tokenHash []byte) (db.GetSessionUserRow, error) {
	if f.sessionErr != nil {
		return db.GetSessionUserRow{}, f.sessionErr
	}
	return testUser, nil
}

func (f *fakeQuerier) DeleteSession(ctx context.Context, tokenHash []byte) error {
	f.gotDeletedSession = tokenHash
	return f.deleteSessionErr
}

func (f *fakeQuerier) DeleteExpiredSessions(ctx context.Context) (int64, error) {
	f.expiredSessionPrune++
	return 0, nil
}

// errDatabase stands in for an unexpected database failure. Its text must
// never reach the client.
var errDatabase = errors.New("pq: secret internal detail")

// testUser is who every request made with serve is logged in as.
var testUser = db.GetSessionUserRow{
	ID:        42,
	Email:     "owner@example.com",
	CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
}

// testToken has the length of a real session token; the fake accepts any.
var testToken = strings.Repeat("a", sessionTokenLen)

// testConfig is the Config tests build the router with.
var testConfig = Config{CookieSecure: true, MaxMonitorsPerUser: 5}

var sampleMonitor = db.Monitor{
	ID:              7,
	UserID:          testUser.ID,
	Name:            "Example",
	URL:             "https://example.com",
	Method:          http.MethodGet,
	IntervalSeconds: 60,
	TimeoutSeconds:  10,
	ExpectedStatus:  http.StatusOK,
	IsActive:        true,
	CreatedAt:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	UpdatedAt:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
}

const validBody = `{"name":"Example","url":"https://example.com"}`

// serve runs one request through the full router against q, logged in as
// testUser and with a JSON body.
func serve(t *testing.T, q *fakeQuerier, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest(method, path, body)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: testToken})
	return serveRequest(q, req)
}

// newRequest builds a request with a JSON content type, and no session.
func newRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// serveRequest runs req through a fresh router against q.
func serveRequest(q *fakeQuerier, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	New(fakePinger{}, q, testConfig).ServeHTTP(rec, req)
	return rec
}

// decodeError parses an errorResponse body, failing the test if it isn't one.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorResponse {
	t.Helper()
	var got errorResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("could not decode error body: %v", err)
	}
	return got
}

// assertGenericServerError checks that a 500 response hides the real error.
func assertGenericServerError(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	if strings.Contains(body, errDatabase.Error()) {
		t.Errorf("response leaks internal error: %s", body)
	}
	var got errorResponse
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("could not decode error body: %v", err)
	}
	if got.Error != "internal server error" {
		t.Errorf("error = %q, want %q", got.Error, "internal server error")
	}
}

// sessionCookieFrom returns the session cookie rec sets, or nil.
func sessionCookieFrom(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			return c
		}
	}
	return nil
}
