package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	sessionCookieName = "nexpulse_session"
	sessionTTL        = 30 * 24 * time.Hour

	// sessionTokenBytes of randomness make a token that can't be guessed.
	sessionTokenBytes = 32
)

// sessionTokenLen is the length of a token as it appears in the cookie.
var sessionTokenLen = base64.RawURLEncoding.EncodedLen(sessionTokenBytes)

// sessionUser is the logged-in user, as requireUser stores it in the request
// context. It deliberately has no password hash.
type sessionUser struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type userContextKey struct{}

// newSessionToken returns a random token for the cookie and its SHA-256 for
// the database.
func newSessionToken() (token string, hash []byte) {
	raw := make([]byte, sessionTokenBytes)
	// crypto/rand.Read never returns an error; it crashes the program if the
	// OS can't supply randomness.
	_, _ = rand.Read(raw)
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, hashSessionToken(token)
}

// hashSessionToken returns the value stored in sessions.token_hash.
// SECURITY: only this hash is stored, so a leaked sessions table can't be
// used to log in. A fast hash is fine here because the token is 256 random
// bits, not a guessable password.
func hashSessionToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// startSession creates a session for userID and sets its cookie.
func (s *Server) startSession(ctx context.Context, w http.ResponseWriter, userID int64) error {
	token, hash := newSessionToken()
	expiresAt := time.Now().Add(sessionTTL)
	if err := s.queries.CreateSession(ctx, db.CreateSessionParams{
		TokenHash: hash,
		UserID:    userID,
		ExpiresAt: expiresAt,
	}); err != nil {
		return err
	}
	http.SetCookie(w, s.sessionCookie(token, expiresAt))
	return nil
}

// sessionCookie builds the session cookie. An empty token with a past expiry
// tells the browser to delete it.
func (s *Server) sessionCookie(token string, expiresAt time.Time) *http.Cookie {
	return &http.Cookie{
		Name:    sessionCookieName,
		Value:   token,
		Path:    "/",
		Expires: expiresAt,
		// SECURITY: HttpOnly keeps the token away from JavaScript (and so from
		// XSS). SameSite=Lax stops the browser sending it on cross-site POSTs,
		// which, together with CrossOriginProtection, blocks CSRF.
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.cfg.CookieSecure,
	}
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, s.sessionCookie("", time.Unix(0, 0)))
}

// sessionToken returns the token from the request's session cookie, or ""
// if there is none or it can't be a token we issued.
func sessionToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || len(c.Value) != sessionTokenLen {
		return ""
	}
	return c.Value
}

// requireUser lets the request through only with a live session, and stores
// the session's user in the request context for userFromContext.
func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := sessionToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
		defer cancel()

		row, err := s.queries.GetSessionUser(ctx, hashSessionToken(token))
		if errors.Is(err, pgx.ErrNoRows) {
			// Unknown or expired: delete the stale cookie too.
			s.clearSessionCookie(w)
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if err != nil {
			serverError(w, "require user: get session", err)
			return
		}

		user := sessionUser{ID: row.ID, Email: row.Email, CreatedAt: row.CreatedAt}
		next(w, r.WithContext(context.WithValue(r.Context(), userContextKey{}, user)))
	}
}

// userFromContext returns the user requireUser stored. It panics if there is
// none, which means a route that needs a user was registered without
// requireUser: a programming error that must not fall back to "no owner".
func userFromContext(ctx context.Context) sessionUser {
	user, ok := ctx.Value(userContextKey{}).(sessionUser)
	if !ok {
		panic("server: handler requires a user but the route is not wrapped in requireUser")
	}
	return user
}
