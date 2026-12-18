<!-- src/routes/+page.svelte: the monitors dashboard. -->
<script lang="ts">
	import Urlbar from '#lib/components/Urlbar.svelte';
	import Dashboard from '#lib/components/Dashboard.svelte';
	import MonitorCard from '#lib/components/MonitorCard.svelte';
	import { api, ApiError, toInput, type Monitor, type MonitorStatus } from '#lib/api.js';
	import { formatPercent } from '#lib/format.js';

	// The checker polls for due monitors every 5s and the shortest interval is
	// 30s, so refreshing every 10s shows new results promptly without much load.
	const refreshMs = 10_000;
	const clockMs = 5_000;

	let monitors = $state<Monitor[]>([]);
	let statuses = $state<MonitorStatus[]>([]);
	let loaded = $state(false);
	let loadError = $state('');
	let actionError = $state('');
	let busyIds = $state<Set<number>>(new Set());
	let now = $state(Date.now());

	let statusById = $derived(new Map(statuses.map((s) => [s.monitor_id, s])));

	let summary = $derived.by(() => {
		let up = 0;
		let down = 0;
		let uptimeTotal = 0;
		let uptimeCount = 0;
		for (const m of monitors) {
			if (!m.is_active) continue;
			const status = statusById.get(m.id);
			const latest = status?.recent[0];
			if (latest) {
				if (latest.is_up) up++;
				else down++;
			}
			const percent = status?.uptime_24h.uptime_percent;
			if (percent !== null && percent !== undefined) {
				uptimeTotal += percent;
				uptimeCount++;
			}
		}
		return {
			total: monitors.length,
			up,
			down,
			avgUptime: uptimeCount > 0 ? uptimeTotal / uptimeCount : null
		};
	});

	let tiles = $derived([
		{ label: 'Monitors', value: String(summary.total), tone: 'text-slate-800' },
		{ label: 'Up', value: String(summary.up), tone: 'text-emerald-600' },
		{ label: 'Down', value: String(summary.down), tone: summary.down > 0 ? 'text-red-600' : 'text-slate-800' },
		{ label: 'Avg uptime 24h', value: formatPercent(summary.avgUptime), tone: 'text-slate-800' }
	]);

	async function refresh() {
		try {
			const [nextMonitors, nextStatuses] = await Promise.all([api.listMonitors(), api.status()]);
			monitors = nextMonitors;
			statuses = nextStatuses;
			loadError = '';
		} catch (err) {
			loadError = err instanceof ApiError ? err.message : 'Could not load monitors.';
		} finally {
			loaded = true;
			now = Date.now();
		}
	}

	$effect(() => {
		refresh();
		const refreshTimer = setInterval(() => {
			// Skip refreshes while the tab is hidden; catch up when it's shown.
			if (!document.hidden) refresh();
		}, refreshMs);
		const clockTimer = setInterval(() => (now = Date.now()), clockMs);
		const onVisible = () => {
			if (!document.hidden) refresh();
		};
		document.addEventListener('visibilitychange', onVisible);

		return () => {
			clearInterval(refreshTimer);
			clearInterval(clockTimer);
			document.removeEventListener('visibilitychange', onVisible);
		};
	});

	// runAction marks a monitor busy while fn runs and reports any failure.
	async function runAction(id: number, fn: () => Promise<void>) {
		busyIds = new Set(busyIds).add(id);
		actionError = '';
		try {
			await fn();
		} catch (err) {
			actionError = err instanceof ApiError ? err.message : 'Something went wrong. Please try again.';
		} finally {
			const next = new Set(busyIds);
			next.delete(id);
			busyIds = next;
		}
	}

	function handleCreated(monitor: Monitor) {
		monitors = [monitor, ...monitors];
	}

	function handleToggleActive(monitor: Monitor) {
		runAction(monitor.id, async () => {
			const updated = await api.updateMonitor(monitor.id, toInput(monitor, { is_active: !monitor.is_active }));
			monitors = monitors.map((m) => (m.id === updated.id ? updated : m));
		});
	}

	function handleDelete(monitor: Monitor) {
		if (!confirm(`Delete "${monitor.name}" and all of its check history? This cannot be undone.`)) return;
		runAction(monitor.id, async () => {
			await api.deleteMonitor(monitor.id);
			monitors = monitors.filter((m) => m.id !== monitor.id);
			statuses = statuses.filter((s) => s.monitor_id !== monitor.id);
		});
	}
</script>

<svelte:head>
	<title>Nexpulse · Monitors</title>
</svelte:head>

<Dashboard title="Nexpulse" navItems={[{ label: 'Monitors', href: '/', active: true }]}>
	<div class="space-y-6">
		<Urlbar onCreated={handleCreated} />

		<section class="grid grid-cols-2 gap-4 xl:grid-cols-4" aria-label="Summary">
			{#each tiles as tile (tile.label)}
				<div class="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
					<p class="text-xs font-medium tracking-wider text-slate-400 uppercase">{tile.label}</p>
					<p class="mt-2 text-2xl font-bold tabular-nums {tile.tone}">{loaded ? tile.value : '…'}</p>
				</div>
			{/each}
		</section>

		{#if loadError}
			<div class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700" role="alert">
				{loadError}
			</div>
		{/if}
		{#if actionError}
			<div class="flex items-start justify-between gap-3 rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-700" role="alert">
				<span>{actionError}</span>
				<button type="button" class="font-medium hover:underline" onclick={() => (actionError = '')}>Dismiss</button>
			</div>
		{/if}

		{#if loaded && monitors.length === 0 && !loadError}
			<div class="rounded-xl border border-slate-200 bg-white px-6 py-12 text-center">
				<p class="font-medium text-slate-800">No monitors yet</p>
				<p class="mt-1 text-sm text-slate-500">Add a URL above and Nexpulse will start checking it within a few seconds.</p>
			</div>
		{:else}
			<section class="grid grid-cols-1 gap-4 lg:grid-cols-2 2xl:grid-cols-3" aria-label="Monitors">
				{#each monitors as monitor (monitor.id)}
					<MonitorCard
						{monitor}
						status={statusById.get(monitor.id)}
						{now}
						busy={busyIds.has(monitor.id)}
						onToggleActive={handleToggleActive}
						onDelete={handleDelete}
					/>
				{/each}
			</section>
		{/if}
	</div>
</Dashboard>
