-- Accounts: users, their login sessions, and ownership of monitors.

-- +goose Up

-- users: one row per account.
CREATE TABLE users (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email         TEXT        NOT NULL,
    -- An Argon2id PHC string, never the password itself. See
    -- internal/server/password.go for the format.
    password_hash TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Emails are unique regardless of case, so "A@x.com" and "a@x.com" can't be
-- two accounts. Lookups use lower(email) to hit this index.
CREATE UNIQUE INDEX users_email_lower_idx ON users (lower(email));

-- sessions: one row per logged-in browser.
CREATE TABLE sessions (
    -- SECURITY: the SHA-256 of the cookie token, not the token itself, so a
    -- leaked copy of this table can't be used to log in as anyone.
    token_hash BYTEA       PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);

-- Lets expired sessions be pruned without scanning the whole table.
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

-- Every monitor now belongs to a user. Existing monitors have no owner and
-- this migration runs before any production deployment, so the dev rows (and,
-- by cascade, their check results) are removed rather than backfilled.
DELETE FROM monitors;

ALTER TABLE monitors
    ADD COLUMN user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE;

-- Speeds up "this user's monitors", which every dashboard request runs.
CREATE INDEX monitors_user_id_idx ON monitors (user_id);

-- +goose Down
ALTER TABLE monitors DROP COLUMN user_id;
DROP TABLE sessions;
DROP TABLE users;
