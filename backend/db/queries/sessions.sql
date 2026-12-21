-- name: CreateSession :exec
-- CreateSession records a login that is valid until expires_at.
INSERT INTO sessions (token_hash, user_id, expires_at)
VALUES ($1, $2, $3);

-- name: GetSessionUser :one
-- GetSessionUser returns the user a live session belongs to, or pgx.ErrNoRows
-- if the token is unknown or the session has expired.
SELECT u.id, u.email, u.created_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = $1
  AND s.expires_at > now();

-- name: DeleteSession :exec
-- DeleteSession ends a session (logout). Deleting an unknown token is not an
-- error.
DELETE FROM sessions
WHERE token_hash = $1;

-- name: DeleteExpiredSessions :execrows
-- DeleteExpiredSessions removes every expired session and returns how many
-- were removed.
DELETE FROM sessions
WHERE expires_at <= now();
