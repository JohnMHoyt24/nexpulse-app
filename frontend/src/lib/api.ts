// Typed client for the Nexpulse Go API.
//
// Requests use relative /api paths. In development Vite proxies them to the
// backend (see vite.config.ts), so the browser only ever talks to one origin
// and the API needs no CORS configuration.

export type HttpMethod = 'GET' | 'HEAD';

/** A URL Nexpulse checks on a schedule. Mirrors db.Monitor in the backend. */
export interface Monitor {
	id: number;
	name: string;
	url: string;
	method: HttpMethod;
	interval_seconds: number;
	timeout_seconds: number;
	expected_status: number;
	is_active: boolean;
	created_at: string;
	updated_at: string;
}

/** The outcome of one check. Mirrors db.CheckResult in the backend. */
export interface CheckResult {
	id: number;
	monitor_id: number;
	checked_at: string;
	is_up: boolean;
	status_code: number | null;
	response_time_ms: number | null;
	// Text derived from the monitored site's response. Untrusted: render it
	// only as plain text, never with {@html}.
	error_message: string | null;
}

/** A monitor's checks over the last 24 hours. Nulls mean "no data". */
export interface UptimeSummary {
	total_checks: number;
	up_checks: number;
	uptime_percent: number | null;
	avg_response_time_ms: number | null;
}

/** One entry from GET /api/status. */
export interface MonitorStatus {
	monitor_id: number;
	recent: CheckResult[]; // newest first
	uptime_24h: UptimeSummary;
}

/** The body accepted by create and update. Omitted fields get server defaults. */
export interface MonitorInput {
	name: string;
	url: string;
	method?: HttpMethod;
	interval_seconds?: number;
	timeout_seconds?: number;
	expected_status?: number;
	is_active?: boolean;
}

/** An error response from the API, with per-field messages when validation failed. */
export class ApiError extends Error {
	constructor(
		readonly status: number,
		message: string,
		readonly fields: Record<string, string> = {}
	) {
		super(message);
		this.name = 'ApiError';
	}
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
	let response: Response;
	try {
		response = await fetch(`/api${path}`, {
			...init,
			headers: { 'Content-Type': 'application/json', ...init.headers }
		});
	} catch {
		throw new ApiError(0, 'Could not reach the Nexpulse API. Is the backend running?');
	}

	if (response.status === 204) {
		return undefined as T;
	}

	const body = await response.json().catch(() => null);
	if (!response.ok) {
		throw new ApiError(
			response.status,
			typeof body?.error === 'string' ? body.error : `Request failed (${response.status})`,
			body?.fields ?? {}
		);
	}
	return body as T;
}

export const api = {
	listMonitors: () => request<Monitor[]>('/monitors'),

	createMonitor: (input: MonitorInput) =>
		request<Monitor>('/monitors', { method: 'POST', body: JSON.stringify(input) }),

	updateMonitor: (id: number, input: MonitorInput) =>
		request<Monitor>(`/monitors/${id}`, { method: 'PUT', body: JSON.stringify(input) }),

	deleteMonitor: (id: number) => request<void>(`/monitors/${id}`, { method: 'DELETE' }),

	listResults: (id: number, limit = 50) =>
		request<CheckResult[]>(`/monitors/${id}/results?limit=${limit}`),

	status: () => request<MonitorStatus[]>('/status')
};

/** Returns the update body that keeps every field of m except the overrides. */
export function toInput(m: Monitor, overrides: Partial<MonitorInput> = {}): MonitorInput {
	return {
		name: m.name,
		url: m.url,
		method: m.method,
		interval_seconds: m.interval_seconds,
		timeout_seconds: m.timeout_seconds,
		expected_status: m.expected_status,
		is_active: m.is_active,
		...overrides
	};
}
