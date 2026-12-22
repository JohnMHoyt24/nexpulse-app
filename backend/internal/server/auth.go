package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

const (
	maxEmailBytes    = 254 // the longest address SMTP can deliver to (RFC 5321)
	minPasswordRunes = 10
	maxPasswordRunes = 128

	// authTimeout bounds signup and login. It is longer than dbTimeout
	// because it covers waiting for a hashing slot and the Argon2 work too.
	authTimeout = 15 * time.Second

	// pgUniqueViolation is the Postgres SQLSTATE for a duplicate unique key.
	pgUniqueViolation = "23505"
)

// errInvalidLogin is the only failure message login gives, whether the email
// is unknown or the password is wrong, so it can't be used to find accounts.
const errInvalidLogin = "invalid email or password"

// credentials is the JSON body accepted by signup and login.
type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// validate trims the email and returns a map of field name to error message.
// The password is never trimmed: spaces are legitimate characters in it.
func (c *credentials) validate() map[string]string {
	errs := map[string]string{}

	c.Email = strings.TrimSpace(c.Email)
	switch {
	case c.Email == "":
		errs["email"] = "is required"
	case len(c.Email) > maxEmailBytes:
		errs["email"] = fmt.Sprintf("must be at most %d characters", maxEmailBytes)
	case !isPlainEmail(c.Email):
		errs["email"] = "must be a valid email address"
	}

	switch n := utf8.RuneCountInString(c.Password); {
	case n < minPasswordRunes:
		errs["password"] = fmt.Sprintf("must be at least %d characters", minPasswordRunes)
	case n > maxPasswordRunes:
		errs["password"] = fmt.Sprintf("must be at most %d characters", maxPasswordRunes)
	}
	return errs
}

// isPlainEmail reports whether s is a bare address like "a@example.com".
// mail.ParseAddress also accepts forms such as `"Name" <a@example.com>`, so
// require that parsing gives back exactly the input.
func isPlainEmail(s string) bool {
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s && addr.Name == ""
}

// decodeCredentials reads and validates a signup or login body. If it returns
// false, it has already written a 400 response.
func decodeCredentials(w http.ResponseWriter, r *http.Request) (credentials, bool) {
	var c credentials
	if err := readJSON(w, r, &c); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return c, false
	}
	if errs := c.validate(); len(errs) > 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "validation failed", Fields: errs})
		return c, false
	}
	return c, true
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeCredentials(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), authTimeout)
	defer cancel()

	hash, err := HashPassword(ctx, in.Password)
	if err != nil {
		serverError(w, "signup: hash password", err)
		return
	}

	user, err := s.queries.CreateUser(ctx, db.CreateUserParams{Email: in.Email, PasswordHash: hash})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		writeJSON(w, http.StatusConflict, errorResponse{
			Error:  "validation failed",
			Fields: map[string]string{"email": "is already registered"},
		})
		return
	}
	if err != nil {
		serverError(w, "signup: create user", err)
		return
	}

	if err := s.startSession(ctx, w, user.ID); err != nil {
		serverError(w, "signup: start session", err)
		return
	}
	writeJSON(w, http.StatusCreated, sessionUser{ID: user.ID, Email: user.Email, CreatedAt: user.CreatedAt})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeCredentials(w, r)
	if !ok {
		return
	}

	// Limit by address and by account: the first slows one attacker trying
	// many accounts, the second many addresses trying one account. The cost
	// is that an attacker can lock an account out for one loginWindow.
	ipKey := "ip:" + clientIP(r)
	emailKey := "email:" + strings.ToLower(in.Email)
	if wait := max(s.loginLimiter.retryAfter(ipKey), s.loginLimiter.retryAfter(emailKey)); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Round(time.Second).Seconds())))
		writeError(w, http.StatusTooManyRequests, "too many failed logins; try again later")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), authTimeout)
	defer cancel()

	user, ok := s.authenticate(ctx, w, in)
	if !ok {
		return
	}
	if user.ID == 0 {
		s.loginLimiter.recordFailure(ipKey)
		s.loginLimiter.recordFailure(emailKey)
		writeError(w, http.StatusUnauthorized, errInvalidLogin)
		return
	}
	s.loginLimiter.reset(emailKey)

	// Housekeeping that must not block a login: log failures and carry on.
	if _, err := s.queries.DeleteExpiredSessions(ctx); err != nil {
		log.Printf("login: delete expired sessions: %v", err)
	}

	if err := s.startSession(ctx, w, user.ID); err != nil {
		serverError(w, "login: start session", err)
		return
	}
	writeJSON(w, http.StatusOK, sessionUser{ID: user.ID, Email: user.Email, CreatedAt: user.CreatedAt})
}

// authenticate checks in against the stored account. It returns the user on
// success and a zero user for a wrong email or password. If ok is false it
// has already written a 500 response.
func (s *Server) authenticate(ctx context.Context, w http.ResponseWriter, in credentials) (user db.User, ok bool) {
	user, err := s.queries.GetUserByEmail(ctx, in.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		// SECURITY: hash anyway so an unknown email takes as long as a wrong
		// password; otherwise response timing reveals which emails have
		// accounts. Don't "optimize" this away.
		if _, err := HashPassword(ctx, in.Password); err != nil {
			serverError(w, "login: hash password", err)
			return db.User{}, false
		}
		return db.User{}, true
	}
	if err != nil {
		serverError(w, "login: get user", err)
		return db.User{}, false
	}

	match, needsRehash, err := VerifyPassword(ctx, in.Password, user.PasswordHash)
	if err != nil {
		serverError(w, "login: verify password", err)
		return db.User{}, false
	}
	if !match {
		return db.User{}, true
	}

	if needsRehash {
		s.upgradePasswordHash(ctx, user.ID, in.Password)
	}
	return user, true
}

// upgradePasswordHash re-hashes a password with the current settings. A
// failure only means the upgrade waits for the next login, so it is logged
// rather than failing the request.
func (s *Server) upgradePasswordHash(ctx context.Context, userID int64, password string) {
	hash, err := HashPassword(ctx, password)
	if err == nil {
		err = s.queries.UpdateUserPasswordHash(ctx, db.UpdateUserPasswordHashParams{ID: userID, PasswordHash: hash})
	}
	if err != nil {
		log.Printf("login: upgrade password hash for user %d: %v", userID, err)
	}
}

// handleLogout ends the current session, if any. It succeeds without one so
// logging out is always safe to retry.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token := sessionToken(r); token != "" {
		ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
		defer cancel()
		if err := s.queries.DeleteSession(ctx, hashSessionToken(token)); err != nil {
			serverError(w, "logout: delete session", err)
			return
		}
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, userFromContext(r.Context()))
}

// clientIP returns the address the request came from.
//
// SECURITY: X-Forwarded-For is deliberately ignored because any client can
// set it. Behind a reverse proxy every request shares the proxy's address,
// so a deployment like that must add trusted-proxy handling here.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
