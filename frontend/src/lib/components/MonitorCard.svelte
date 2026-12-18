<!-- One monitor: current state, 24-hour figures, recent history, and actions. -->
<script lang="ts">
	import type { Monitor, MonitorStatus } from '#lib/api.js';
	import { formatInterval, formatMs, formatPercent, timeAgo } from '#lib/format.js';

	let {
		monitor,
		status,
		now,
		busy = false,
		onToggleActive,
		onDelete
	}: {
		monitor: Monitor;
		status: MonitorStatus | undefined;
		now: number; // passed in so every card's "x ago" ticks together
		busy?: boolean;
		onToggleActive: (monitor: Monitor) => void;
		onDelete: (monitor: Monitor) => void;
	} = $props();

	// The history bar has a fixed number of slots so cards line up; empty
	// slots on the left mean "not checked yet".
	const historySlots = 30;

	let latest = $derived(status?.recent[0]);
	let history = $derived([...(status?.recent ?? [])].reverse()); // oldest first, left to right

	type State = 'up' | 'down' | 'pending' | 'paused';
	let health: State = $derived(!monitor.is_active ? 'paused' : !latest ? 'pending' : latest.is_up ? 'up' : 'down');

	const badge: Record<State, { label: string; classes: string; dot: string }> = {
		up: { label: 'Up', classes: 'bg-emerald-50 text-emerald-700 ring-emerald-600/20', dot: 'bg-emerald-500' },
		down: { label: 'Down', classes: 'bg-red-50 text-red-700 ring-red-600/20', dot: 'bg-red-500' },
		pending: { label: 'Pending', classes: 'bg-slate-50 text-slate-600 ring-slate-500/20', dot: 'bg-slate-400' },
		paused: { label: 'Paused', classes: 'bg-amber-50 text-amber-700 ring-amber-600/20', dot: 'bg-amber-500' }
	};
</script>

<article class="flex flex-col rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
	<header class="flex items-start justify-between gap-3">
		<div class="min-w-0">
			<h3 class="truncate font-semibold text-slate-900" title={monitor.name}>{monitor.name}</h3>
			<!-- monitor.url is validated as http(s) by the API, so it is safe as an href. -->
			<a
				href={monitor.url}
				target="_blank"
				rel="noopener noreferrer"
				class="block truncate text-sm text-slate-500 hover:text-indigo-600 hover:underline"
				title={monitor.url}
			>
				{monitor.url}
			</a>
		</div>
		<span
			class="inline-flex shrink-0 items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium ring-1 ring-inset {badge[health]
				.classes}"
		>
			<span class="size-1.5 rounded-full {badge[health].dot}" aria-hidden="true"></span>
			{badge[health].label}
		</span>
	</header>

	<dl class="mt-4 grid grid-cols-3 gap-2 text-sm">
		<div>
			<dt class="text-xs text-slate-500">Uptime 24h</dt>
			<dd class="font-medium text-slate-900 tabular-nums">{formatPercent(status?.uptime_24h.uptime_percent ?? null)}</dd>
		</div>
		<div>
			<dt class="text-xs text-slate-500">Avg response</dt>
			<dd class="font-medium text-slate-900 tabular-nums">{formatMs(status?.uptime_24h.avg_response_time_ms ?? null)}</dd>
		</div>
		<div>
			<dt class="text-xs text-slate-500">Last check</dt>
			<dd class="font-medium text-slate-900 tabular-nums">{latest ? timeAgo(latest.checked_at, now) : '—'}</dd>
		</div>
	</dl>

	<div class="mt-4" aria-label="Recent checks, oldest to newest">
		<div class="flex h-6 gap-0.5">
			{#each { length: Math.max(0, historySlots - history.length) } as _, i (i)}
				<span class="flex-1 rounded-sm bg-slate-100"></span>
			{/each}
			{#each history as result (result.id)}
				<span
					class="flex-1 rounded-sm {result.is_up ? 'bg-emerald-400' : 'bg-red-400'}"
					title="{new Date(result.checked_at).toLocaleString()} — {result.is_up ? 'up' : 'down'}{result.status_code
						? ` (${result.status_code})`
						: ''}{result.response_time_ms !== null ? `, ${result.response_time_ms} ms` : ''}"
				></span>
			{/each}
		</div>
	</div>

	{#if health === 'down' && latest?.error_message}
		<!-- error_message comes from the monitored site: plain text only. -->
		<p class="mt-3 line-clamp-2 rounded-md bg-red-50 px-3 py-2 text-xs break-words text-red-700" title={latest.error_message}>
			{latest.error_message}
		</p>
	{/if}

	<footer class="mt-4 flex items-center justify-between border-t border-slate-100 pt-3 text-xs text-slate-500">
		<span>
			{monitor.method} every {formatInterval(monitor.interval_seconds)} · expects {monitor.expected_status}
		</span>
		<div class="flex gap-1">
			<button
				type="button"
				disabled={busy}
				onclick={() => onToggleActive(monitor)}
				class="rounded-md px-2 py-1 font-medium text-slate-600 hover:bg-slate-100 disabled:opacity-50"
			>
				{monitor.is_active ? 'Pause' : 'Resume'}
			</button>
			<button
				type="button"
				disabled={busy}
				onclick={() => onDelete(monitor)}
				class="rounded-md px-2 py-1 font-medium text-red-600 hover:bg-red-50 disabled:opacity-50"
			>
				Delete
			</button>
		</div>
	</footer>
</article>
