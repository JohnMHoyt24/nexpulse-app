-- Queries for the monitors table. sqlc turns each "-- name:" block into a Go
-- method in internal/db/monitors.sql.go; the suffix sets what it returns
-- (:one = a single row, :many = a slice, :execrows = rows affected).
-- Comments placed right after a "-- name:" line become that method's doc comment.

-- name: CreateMonitor :one
-- CreateMonitor inserts a new monitor owned by user_id and returns it with its
-- generated ID and timestamps. is_active is left to its default (true).
INSERT INTO monitors (user_id, name, url, method, interval_seconds, timeout_seconds, expected_status)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetMonitor :one
-- GetMonitor returns the monitor with the given ID if user_id owns it, or
-- pgx.ErrNoRows otherwise. SECURITY: another user's monitor looks exactly like
-- a missing one, so handlers can't reveal that it exists.
SELECT * FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: ListMonitors :many
-- ListMonitors returns the monitors user_id owns, newest first.
SELECT * FROM monitors
WHERE user_id = $1
ORDER BY created_at DESC;

-- name: CountMonitorsByUser :one
-- CountMonitorsByUser returns how many monitors user_id owns, for enforcing
-- the per-user monitor limit.
SELECT count(*) FROM monitors
WHERE user_id = $1;

-- name: DeleteMonitor :execrows
-- DeleteMonitor removes a monitor owned by user_id (and, by cascade, its check
-- results) and returns the number of rows deleted; 0 means no such monitor
-- belongs to that user.
DELETE FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: UpdateMonitor :one
-- UpdateMonitor replaces every editable field of a monitor owned by user_id,
-- bumps updated_at, and returns the updated row, or pgx.ErrNoRows if no such
-- monitor belongs to that user.
UPDATE monitors
SET name = $3,
    url = $4,
    method = $5,
    interval_seconds = $6,
    timeout_seconds = $7,
    expected_status = $8,
    is_active = $9,
    updated_at = now()
WHERE id = $1 AND user_id = $2
RETURNING *;

-- name: ListDueMonitors :many
-- ListDueMonitors returns the active monitors, across all users, whose most
-- recent check started at least interval_seconds ago, or that have never been
-- checked. The checker
-- polls this instead of keeping its own schedule, so edits, pauses, deletes and
-- restarts take effect without any in-memory state to keep in sync.
SELECT m.* FROM monitors m
WHERE m.is_active
  AND NOT EXISTS (
    SELECT 1 FROM check_results cr
    WHERE cr.monitor_id = m.id
      AND cr.checked_at > now() - make_interval(secs => m.interval_seconds)
  )
ORDER BY m.id;
