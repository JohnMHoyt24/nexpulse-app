-- name: CreateUser :one
-- CreateUser inserts an account and returns it. A second account with the same
-- email (ignoring case) fails with a unique violation (SQLSTATE 23505).
INSERT INTO users (email, password_hash)
VALUES ($1, $2)
RETURNING *;

-- name: GetUserByEmail :one
-- GetUserByEmail returns the account with the given email, ignoring case, or
-- pgx.ErrNoRows if there is none. lower() on both sides uses the
-- users_email_lower_idx index.
SELECT * FROM users
WHERE lower(email) = lower(@email);

-- name: UpdateUserPasswordHash :exec
-- UpdateUserPasswordHash replaces a user's stored hash. Login calls it to
-- upgrade hashes made with weaker settings than the current ones.
UPDATE users
SET password_hash = $2
WHERE id = $1;
