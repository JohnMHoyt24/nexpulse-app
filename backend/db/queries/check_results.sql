-- name: CreateCheckResult :one
-- CreateCheckResult records the outcome of one check. checked_at is passed in
-- (the time the check started) rather than defaulted, so the next check is due
-- interval_seconds after this one started, not after it finished.
INSERT INTO check_results (monitor_id, checked_at, is_up, status_code, response_time_ms, error_message)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListCheckResults :many
-- ListCheckResults returns up to row_limit of a monitor's results, newest first.
SELECT * FROM check_results
WHERE monitor_id = @monitor_id
ORDER BY checked_at DESC
LIMIT @row_limit;

-- name: ListRecentCheckResults :many
-- ListRecentCheckResults returns up to per_monitor of the newest results for
-- every monitor user_id owns, ordered by monitor and then newest first. The
-- LATERAL join lets each monitor use the (monitor_id, checked_at) index
-- instead of scanning the whole table.
SELECT cr.* FROM monitors m
CROSS JOIN LATERAL (
    SELECT * FROM check_results c
    WHERE c.monitor_id = m.id
    ORDER BY c.checked_at DESC
    LIMIT @per_monitor
) cr
WHERE m.user_id = @user_id
ORDER BY cr.monitor_id, cr.checked_at DESC;

-- name: ListUptimeStats :many
-- ListUptimeStats summarizes the results since the given time of each monitor
-- user_id owns. Monitors with no results in that window are left out.
-- responded_checks counts checks that got a response; avg_response_time_ms
-- averages only those, and is 0 when there were none.
SELECT cr.monitor_id,
       count(*) AS total_checks,
       count(*) FILTER (WHERE cr.is_up) AS up_checks,
       count(cr.response_time_ms) AS responded_checks,
       coalesce(round(avg(cr.response_time_ms)), 0)::integer AS avg_response_time_ms
FROM check_results cr
JOIN monitors m ON m.id = cr.monitor_id
WHERE m.user_id = @user_id
  AND cr.checked_at >= @since
GROUP BY cr.monitor_id;
