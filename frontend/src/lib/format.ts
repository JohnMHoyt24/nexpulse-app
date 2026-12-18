// Display helpers shared by the dashboard components.

/** "just now", "42s ago", "5m ago", "3h ago", "2d ago". */
export function timeAgo(iso: string, now: number = Date.now()): string {
	const seconds = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
	if (seconds < 5) return 'just now';
	if (seconds < 60) return `${seconds}s ago`;
	const minutes = Math.floor(seconds / 60);
	if (minutes < 60) return `${minutes}m ago`;
	const hours = Math.floor(minutes / 60);
	if (hours < 24) return `${hours}h ago`;
	return `${Math.floor(hours / 24)}d ago`;
}

/** "30s", "5m", "1h", "1h 30m". */
export function formatInterval(seconds: number): string {
	if (seconds < 60) return `${seconds}s`;
	const hours = Math.floor(seconds / 3600);
	const minutes = Math.floor((seconds % 3600) / 60);
	if (hours === 0) return `${minutes}m`;
	return minutes === 0 ? `${hours}h` : `${hours}h ${minutes}m`;
}

/** "99.95%", "100%", or an em dash when there is no data. */
export function formatPercent(value: number | null): string {
	if (value === null) return '—';
	return `${Number(value.toFixed(2))}%`;
}

/** "120 ms" or an em dash when there is no data. */
export function formatMs(value: number | null): string {
	return value === null ? '—' : `${value} ms`;
}

/** A readable default name for a URL: its hostname, or the URL itself. */
export function nameFromURL(raw: string): string {
	try {
		return new URL(raw).hostname || raw;
	} catch {
		return raw;
	}
}
