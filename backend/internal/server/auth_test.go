package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	testEmail    = "owner@example.com"
	testPassword = "correct horse battery"
)

func credentialsBody(email, password string) string {
	b, _ := json.Marshal(credentials{Email: email, Password: password})
	return string(b)
}

// storedUser returns a user whose password_hash matches password.
func storedUser(t *testing.T, password string) db.User {
	t.Helper()
	hash, err := HashPassword(context.Background(), password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	return db.User{ID: testUser.ID, Email: testEmail, PasswordHash: hash, CreatedAt: testUser.CreatedAt}
}

// assertSessionStarted checks that rec sets a safe session cookie whose hash
// is what was stored in the database.
func assertSessionStarted(t *testing.T, q *fakeQuerier, rec *httptest.ResponseRecorder) {
	t.Helper()
	c := sessionCookieFrom(rec)
	if c == nil {
		t.Fatal("no session cookie set")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie = %+v, want HttpOnly, Secure, SameSite=Lax, Path=/", c)
	}
	if len(c.Value) != sessionTokenLen {
		t.Errorf("token length = %d, want %d", len(c.Value), sessionTokenLen)
	}
	if len(q.gotSessions) != 1 {
		t.Fatalf("created %d sessions, want 1", len(q.gotSessions))
	}
	stored := q.gotSessions[0]
	if !bytes.Equal(stored.TokenHash, hashSessionToken(c.Value)) {
		t.Error("stored token hash does not match the cookie's token")
	}
	if bytes.Equal(stored.TokenHash, []byte(c.Value)) {
		t.Error("the raw token was stored instead of its hash")
	}
	if stored.UserID != testUser.ID {
		t.Errorf("session user = %d, want %d", stored.UserID, testUser.ID)
	}
	if d := time.Until(stored.ExpiresAt) - sessionTTL; d > time.Minute || d < -time.Minute {
		t.Errorf("session expires at %v, want about %v from now", stored.ExpiresAt, sessionTTL)
	}
}

// assertUserBody checks rec's body is the public view of the test user.
func assertUserBody(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	body := rec.Body.String()
	if strings.Contains(body, "password") || strings.Contains(body, "argon2") {
		t.Errorf("response exposes the password hash: %s", body)
	}
	var got sessionUser
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if got.ID != testUser.ID || got.Email != testEmail {
		t.Errorf("body = %+v, want user %d %s", got, testUser.ID, testEmail)
	}
}

func TestSignup(t *testing.T) {
	useFastHashing(t)

	duplicate := &pgconn.PgError{Code: pgUniqueViolation}

	tests := []struct {
		name          string
		body          string
		createUserErr error
		sessionErr    error
		wantStatus    int
		wantField     string
	}{
		{name: "valid", body: credentialsBody(testEmail, testPassword), wantStatus: http.StatusCreated},
		{name: "email is trimmed", body: credentialsBody("  "+testEmail+"  ", testPassword), wantStatus: http.StatusCreated},
		{name: "missing email", body: credentialsBody("", testPassword), wantStatus: http.StatusBadRequest, wantField: "email"},
		{name: "invalid email", body: credentialsBody("not-an-email", testPassword), wantStatus: http.StatusBadRequest, wantField: "email"},
		{name: "email with display name", body: credentialsBody("Owner <owner@example.com>", testPassword), wantStatus: http.StatusBadRequest, wantField: "email"},
		{name: "email too long", body: credentialsBody(strings.Repeat("a", maxEmailBytes)+"@example.com", testPassword), wantStatus: http.StatusBadRequest, wantField: "email"},
		{name: "password too short", body: credentialsBody(testEmail, "short"), wantStatus: http.StatusBadRequest, wantField: "password"},
		{name: "password too long", body: credentialsBody(testEmail, strings.Repeat("a", maxPasswordRunes+1)), wantStatus: http.StatusBadRequest, wantField: "password"},
		{name: "password length counts characters", body: credentialsBody(testEmail, strings.Repeat("é", maxPasswordRunes)), wantStatus: http.StatusCreated},
		{name: "unknown field", body: `{"email":"owner@example.com","password":"correct horse battery","admin":true}`, wantStatus: http.StatusBadRequest},
		{name: "empty body", body: "", wantStatus: http.StatusBadRequest},
		{name: "oversized body", body: `{"email":"` + strings.Repeat("a", maxBodyBytes) + `"}`, wantStatus: http.StatusBadRequest},
		{name: "email already registered", body: credentialsBody(testEmail, testPassword), createUserErr: duplicate, wantStatus: http.StatusConflict, wantField: "email"},
		{name: "database error", body: credentialsBody(testEmail, testPassword), createUserErr: errDatabase, wantStatus: http.StatusInternalServerError},
		{name: "session error", body: credentialsBody(testEmail, testPassword), sessionErr: errDatabase, wantStatus: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{
				user:             db.User{ID: testUser.ID, CreatedAt: testUser.CreatedAt},
				createUserErr:    tt.createUserErr,
				createSessionErr: tt.sessionErr,
			}
			rec := serveRequest(q, newRequest(http.MethodPost, "/api/auth/signup", tt.body))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			switch {
			case tt.wantStatus == http.StatusCreated:
				if q.gotCreateUser.Email != testEmail {
					t.Errorf("stored email = %q, want %q", q.gotCreateUser.Email, testEmail)
				}
				if !strings.HasPrefix(q.gotCreateUser.PasswordHash, "$argon2id$") {
					t.Errorf("stored password_hash = %q, want an Argon2id hash", q.gotCreateUser.PasswordHash)
				}
				assertSessionStarted(t, q, rec)
				assertUserBody(t, rec)
			case tt.wantStatus == http.StatusInternalServerError:
				assertGenericServerError(t, rec)
			case tt.wantField != "":
				if got := decodeError(t, rec); got.Fields[tt.wantField] == "" {
					t.Errorf("fields = %v, want an error for %q", got.Fields, tt.wantField)
				}
			}
			if tt.wantStatus != http.StatusCreated && sessionCookieFrom(rec) != nil {
				t.Error("failed signup set a session cookie")
			}
		})
	}
}

func TestLogin(t *testing.T) {
	useFastHashing(t)
	user := storedUser(t, testPassword)

	tests := []struct {
		name       string
		body       string
		userErr    error
		sessionErr error
		wantStatus int
	}{
		{"valid", credentialsBody(testEmail, testPassword), nil, nil, http.StatusOK},
		{"wrong password", credentialsBody(testEmail, "wrong password!"), nil, nil, http.StatusUnauthorized},
		{"unknown email", credentialsBody("nobody@example.com", testPassword), pgx.ErrNoRows, nil, http.StatusUnauthorized},
		{"invalid body", credentialsBody("", ""), nil, nil, http.StatusBadRequest},
		{"database error", credentialsBody(testEmail, testPassword), errDatabase, nil, http.StatusInternalServerError},
		{"session error", credentialsBody(testEmail, testPassword), nil, errDatabase, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{user: user, userErr: tt.userErr, createSessionErr: tt.sessionErr}
			rec := serveRequest(q, newRequest(http.MethodPost, "/api/auth/login", tt.body))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			switch tt.wantStatus {
			case http.StatusOK:
				assertSessionStarted(t, q, rec)
				assertUserBody(t, rec)
				if q.expiredSessionPrune != 1 {
					t.Errorf("expired sessions pruned %d times, want 1", q.expiredSessionPrune)
				}
			case http.StatusUnauthorized:
				if got := decodeError(t, rec).Error; got != errInvalidLogin {
					t.Errorf("error = %q, want %q", got, errInvalidLogin)
				}
			case http.StatusInternalServerError:
				assertGenericServerError(t, rec)
			}
			if tt.wantStatus != http.StatusOK && sessionCookieFrom(rec) != nil {
				t.Error("failed login set a session cookie")
			}
		})
	}
}

func TestLoginUpgradesWeakHash(t *testing.T) {
	useFastHashing(t)
	user := storedUser(t, testPassword)
	hashParams.iterations++ // the stored hash is now weaker than current settings

	q := &fakeQuerier{user: user}
	rec := serveRequest(q, newRequest(http.MethodPost, "/api/auth/login", credentialsBody(testEmail, testPassword)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	got := q.gotPasswordUpdate
	if got.ID != user.ID || got.PasswordHash == "" || got.PasswordHash == user.PasswordHash {
		t.Fatalf("password hash update = %+v, want a new hash for user %d", got, user.ID)
	}
	if _, needsRehash, err := VerifyPassword(context.Background(), testPassword, got.PasswordHash); err != nil || needsRehash {
		t.Errorf("new hash: needsRehash = %v, err = %v; want current settings", needsRehash, err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	useFastHashing(t)
	q := &fakeQuerier{user: storedUser(t, testPassword)}
	// One router for every request, so they share its limiter.
	handler := New(fakePinger{}, q, testConfig)
	login := func(password string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newRequest(http.MethodPost, "/api/auth/login", credentialsBody(testEmail, password)))
		return rec
	}

	for i := range maxFailedLogins {
		if rec := login("wrong password!"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want %d", i+1, rec.Code, http.StatusUnauthorized)
		}
	}

	// Even the right password is refused once the limit is reached, or the
	// limit would only slow guessing down instead of stopping it.
	rec := login(testPassword)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 response has no Retry-After header")
	}
	if len(q.gotSessions) != 0 {
		t.Error("a session was created while rate limited")
	}
}

func TestLogout(t *testing.T) {
	tests := []struct {
		name       string
		withCookie bool
		dbErr      error
		wantStatus int
	}{
		{"with a session", true, nil, http.StatusNoContent},
		{"without a session", false, nil, http.StatusNoContent},
		{"database error", true, errDatabase, http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{deleteSessionErr: tt.dbErr}
			req := newRequest(http.MethodPost, "/api/auth/logout", "")
			if tt.withCookie {
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: testToken})
			}
			rec := serveRequest(q, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
				return
			}
			if tt.withCookie && !bytes.Equal(q.gotDeletedSession, hashSessionToken(testToken)) {
				t.Error("logout did not delete the session by its token hash")
			}
			c := sessionCookieFrom(rec)
			if c == nil || c.Value != "" || c.Expires.After(time.Now()) {
				t.Errorf("cookie = %+v, want it cleared", c)
			}
		})
	}
}

func TestMe(t *testing.T) {
	rec := serve(t, &fakeQuerier{}, http.MethodGet, "/api/auth/me", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	assertUserBody(t, rec)
}

func TestRequireUser(t *testing.T) {
	tests := []struct {
		name        string
		cookie      string // "" means no cookie
		sessionErr  error
		wantStatus  int
		wantCleared bool
	}{
		{"valid session", testToken, nil, http.StatusOK, false},
		{"no cookie", "", nil, http.StatusUnauthorized, false},
		{"malformed token", "short", nil, http.StatusUnauthorized, false},
		{"unknown or expired session", testToken, pgx.ErrNoRows, http.StatusUnauthorized, true},
		{"database error", testToken, errDatabase, http.StatusInternalServerError, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{sessionErr: tt.sessionErr}
			req := newRequest(http.MethodGet, "/api/auth/me", "")
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tt.cookie})
			}
			rec := serveRequest(q, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusInternalServerError {
				assertGenericServerError(t, rec)
			}
			if cleared := sessionCookieFrom(rec) != nil; cleared != tt.wantCleared {
				t.Errorf("cookie cleared = %v, want %v", cleared, tt.wantCleared)
			}
		})
	}
}

// TestCrossOriginProtection checks that a browser on another site can't use
// a logged-in user's cookie to change their data (CSRF).
func TestCrossOriginProtection(t *testing.T) {
	tests := []struct {
		name        string
		header      string
		value       string
		contentType string
		wantStatus  int
	}{
		{"same origin", "Sec-Fetch-Site", "same-origin", "application/json", http.StatusCreated},
		{"non-browser client", "", "", "application/json", http.StatusCreated},
		{"cross-site request", "Sec-Fetch-Site", "cross-site", "application/json", http.StatusForbidden},
		{"Origin of another host", "Origin", "https://evil.example", "application/json", http.StatusForbidden},
		{"Origin of the same host", "Origin", "http://example.com", "application/json", http.StatusCreated},
		{"form content type", "", "", "application/x-www-form-urlencoded", http.StatusBadRequest},
		{"no content type", "", "", "", http.StatusBadRequest},
		{"JSON with charset", "", "", "application/json; charset=utf-8", http.StatusCreated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQuerier{monitor: sampleMonitor}
			// httptest requests have Host example.com.
			req := httptest.NewRequest(http.MethodPost, "/api/monitors", strings.NewReader(validBody))
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: testToken})
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			if tt.header != "" {
				req.Header.Set(tt.header, tt.value)
			}
			rec := serveRequest(q, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantStatus != http.StatusCreated && q.gotCreate != (db.CreateMonitorParams{}) {
				t.Error("monitor was created by a rejected request")
			}
		})
	}
}
