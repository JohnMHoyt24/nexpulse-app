<!-- Form for adding a monitor: a URL plus optional settings. -->
<script lang="ts">
	import { api, ApiError, type HttpMethod, type Monitor } from '#lib/api.js';
	import { nameFromURL } from '#lib/format.js';

	let { onCreated }: { onCreated: (monitor: Monitor) => void } = $props();

	// Defaults match the backend's, so leaving the options closed changes nothing.
	const defaults = { method: 'GET' as HttpMethod, interval: 60, timeout: 10, expectedStatus: 200 };

	let url = $state('');
	let name = $state('');
	let method = $state<HttpMethod>(defaults.method);
	let intervalSeconds = $state(defaults.interval);
	let timeoutSeconds = $state(defaults.timeout);
	let expectedStatus = $state(defaults.expectedStatus);

	let submitting = $state(false);
	let formError = $state('');
	let fieldErrors = $state<Record<string, string>>({});

	// Accept "example.com" by assuming https, which is what people usually mean.
	function normalizeURL(raw: string): string {
		const trimmed = raw.trim();
		return /^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`;
	}

	function reset() {
		url = '';
		name = '';
		method = defaults.method;
		intervalSeconds = defaults.interval;
		timeoutSeconds = defaults.timeout;
		expectedStatus = defaults.expectedStatus;
	}

	async function handleSubmit(event: SubmitEvent) {
		event.preventDefault();
		if (!url.trim() || submitting) return;

		const target = normalizeURL(url);
		submitting = true;
		formError = '';
		fieldErrors = {};
		try {
			const monitor = await api.createMonitor({
				name: name.trim() || nameFromURL(target),
				url: target,
				method,
				interval_seconds: intervalSeconds,
				timeout_seconds: timeoutSeconds,
				expected_status: expectedStatus
			});
			reset();
			onCreated(monitor);
		} catch (err) {
			if (err instanceof ApiError) {
				fieldErrors = err.fields;
				formError = Object.keys(err.fields).length > 0 ? 'Please fix the fields below.' : err.message;
			} else {
				formError = 'Something went wrong. Please try again.';
			}
		} finally {
			submitting = false;
		}
	}

	const inputClass =
		'w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm text-slate-900 placeholder:text-slate-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-500/20 focus:outline-none';
</script>

<form class="rounded-xl border border-slate-200 bg-white p-4 shadow-xs sm:p-5" onsubmit={handleSubmit} novalidate>
	<div class="flex flex-col gap-3 sm:flex-row sm:items-start">
		<div class="flex-1">
			<label for="monitor-url" class="sr-only">URL to monitor</label>
			<input
				id="monitor-url"
				type="text"
				inputmode="url"
				autocomplete="url"
				bind:value={url}
				placeholder="https://example.com"
				class={inputClass}
				aria-invalid={fieldErrors.url ? 'true' : undefined}
				aria-describedby={fieldErrors.url ? 'monitor-url-error' : undefined}
			/>
			{#if fieldErrors.url}
				<p id="monitor-url-error" class="mt-1 text-xs text-red-600">URL {fieldErrors.url}</p>
			{/if}
		</div>
		<div class="sm:w-56">
			<label for="monitor-name" class="sr-only">Name</label>
			<input
				id="monitor-name"
				type="text"
				bind:value={name}
				placeholder="Name (optional)"
				maxlength="100"
				class={inputClass}
			/>
			{#if fieldErrors.name}
				<p class="mt-1 text-xs text-red-600">Name {fieldErrors.name}</p>
			{/if}
		</div>
		<button
			type="submit"
			disabled={submitting || !url.trim()}
			class="rounded-lg bg-indigo-600 px-4 py-2 text-sm font-medium whitespace-nowrap text-white hover:bg-indigo-700 disabled:cursor-not-allowed disabled:opacity-50"
		>
			{submitting ? 'Adding…' : 'Monitor URL'}
		</button>
	</div>

	<details class="mt-3 text-sm">
		<summary class="cursor-pointer text-slate-500 select-none hover:text-slate-700">More options</summary>
		<div class="mt-3 grid grid-cols-2 gap-3 md:grid-cols-4">
			<label class="block">
				<span class="mb-1 block text-xs font-medium text-slate-600">Method</span>
				<select bind:value={method} class={inputClass}>
					<option value="GET">GET</option>
					<option value="HEAD">HEAD</option>
				</select>
			</label>
			<label class="block">
				<span class="mb-1 block text-xs font-medium text-slate-600">Check every (seconds)</span>
				<input type="number" min="30" max="3600" bind:value={intervalSeconds} class={inputClass} />
				{#if fieldErrors.interval_seconds}
					<span class="mt-1 block text-xs text-red-600">{fieldErrors.interval_seconds}</span>
				{/if}
			</label>
			<label class="block">
				<span class="mb-1 block text-xs font-medium text-slate-600">Timeout (seconds)</span>
				<input type="number" min="1" max="30" bind:value={timeoutSeconds} class={inputClass} />
				{#if fieldErrors.timeout_seconds}
					<span class="mt-1 block text-xs text-red-600">{fieldErrors.timeout_seconds}</span>
				{/if}
			</label>
			<label class="block">
				<span class="mb-1 block text-xs font-medium text-slate-600">Expected status</span>
				<input type="number" min="100" max="599" bind:value={expectedStatus} class={inputClass} />
				{#if fieldErrors.expected_status}
					<span class="mt-1 block text-xs text-red-600">{fieldErrors.expected_status}</span>
				{/if}
			</label>
		</div>
	</details>

	{#if formError}
		<p class="mt-3 text-sm text-red-600" role="alert">{formError}</p>
	{/if}
</form>
