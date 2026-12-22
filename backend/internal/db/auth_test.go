package db_test

// Integration tests for the user and session queries. Like monitors_test.go
// they need TEST_DATABASE_URL and run inside a transaction that is rolled back.
//
// This file is hand-written; sqlc only overwrites the files it generates.

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/JohnMHoyt24/nexpulse/backend/internal/db"
)

// pgUniqueViolation is the Postgres SQLSTATE for a duplicate unique key.
const pgUniqueViolation = "23505"

func TestUserQueries(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	t.Run("GetUserByEmail ignores case", func(t *testing.T) {
		got, err := q.GetUserByEmail(ctx, strings.ToUpper(user.Email))
		if err != nil {
			t.Fatalf("GetUserByEmail: %v", err)
		}
		if got != user {
			t.Errorf("got %+v, want %+v", got, user)
		}
	})

	t.Run("GetUserByEmail unknown", func(t *testing.T) {
		if _, err := q.GetUserByEmail(ctx, "nobody-"+user.Email); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want pgx.ErrNoRows", err)
		}
	})

	t.Run("UpdateUserPasswordHash", func(t *testing.T) {
		if err := q.UpdateUserPasswordHash(ctx, db.UpdateUserPasswordHashParams{ID: user.ID, PasswordHash: "$argon2id$new"}); err != nil {
			t.Fatalf("UpdateUserPasswordHash: %v", err)
		}
		got, err := q.GetUserByEmail(ctx, user.Email)
		if err != nil {
			t.Fatalf("GetUserByEmail: %v", err)
		}
		if got.PasswordHash != "$argon2id$new" {
			t.Errorf("password_hash = %q, want the new hash", got.PasswordHash)
		}
	})
}

func TestCreateUserRejectsDuplicateEmailIgnoringCase(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	_, err := q.CreateUser(ctx, db.CreateUserParams{Email: strings.ToUpper(user.Email), PasswordHash: "x"})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgUniqueViolation {
		t.Errorf("err = %v, want a unique violation (%s)", err, pgUniqueViolation)
	}
}

func TestSessionQueries(t *testing.T) {
	ctx, q := newTestQueries(t)
	user := createUser(t, ctx, q)

	live := bytes.Repeat([]byte{1}, 32)
	expired := bytes.Repeat([]byte{2}, 32)
	for _, s := range []db.CreateSessionParams{
		{TokenHash: live, UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour)},
		{TokenHash: expired, UserID: user.ID, ExpiresAt: time.Now().Add(-time.Hour)},
	} {
		if err := q.CreateSession(ctx, s); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}

	t.Run("live session finds its user", func(t *testing.T) {
		got, err := q.GetSessionUser(ctx, live)
		if err != nil {
			t.Fatalf("GetSessionUser: %v", err)
		}
		if got.ID != user.ID || got.Email != user.Email {
			t.Errorf("got %+v, want user %d", got, user.ID)
		}
	})

	t.Run("expired session is not found", func(t *testing.T) {
		if _, err := q.GetSessionUser(ctx, expired); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want pgx.ErrNoRows", err)
		}
	})

	t.Run("DeleteExpiredSessions keeps live ones", func(t *testing.T) {
		deleted, err := q.DeleteExpiredSessions(ctx)
		if err != nil {
			t.Fatalf("DeleteExpiredSessions: %v", err)
		}
		// Other expired rows may exist in a shared test database.
		if deleted < 1 {
			t.Errorf("deleted %d sessions, want at least 1", deleted)
		}
		if _, err := q.GetSessionUser(ctx, live); err != nil {
			t.Errorf("live session gone after pruning: %v", err)
		}
	})

	t.Run("DeleteSession logs out", func(t *testing.T) {
		if err := q.DeleteSession(ctx, live); err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
		if _, err := q.GetSessionUser(ctx, live); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want pgx.ErrNoRows", err)
		}
	})
}
