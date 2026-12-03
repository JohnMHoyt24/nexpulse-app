<script lang="ts">
  import type { Snippet } from 'svelte';

  interface NavItem {
    label: string;
    href: string;
    active?: boolean;
  }

  let {
    title = 'Workspace',
    navItems = [
      { label: 'Overview', href: '#', active: true },
      { label: 'Analytics', href: '#' },
      { label: 'Projects', href: '#' },
      { label: 'Settings', href: '#' }
    ],
    children,
    headerActions
  }: {
    title?: string;
    navItems?: NavItem[];
    children?: Snippet;
    headerActions?: Snippet;
  } = $props();

  let sidebarOpen = $state(false);
</script>

<div class="flex h-screen w-full overflow-hidden bg-slate-50 text-slate-900">
  <!-- Mobile Backdrop -->
  {#if sidebarOpen}
    <button
      type="button"
      aria-label="Close sidebar"
      class="fixed inset-0 z-20 bg-slate-900/50 backdrop-blur-xs lg:hidden"
      onclick={() => (sidebarOpen = false)}
    ></button>
  {/if}

  <!-- Sidebar -->
  <aside
    class="fixed inset-y-0 left-0 z-30 flex w-64 flex-col border-r border-slate-200 bg-white transition-transform duration-200 ease-in-out lg:static lg:translate-x-0 {sidebarOpen
      ? 'translate-x-0'
      : '-translate-x-full'}"
  >
    <div class="flex h-16 items-center justify-between border-b border-slate-200 px-6">
      <span class="text-lg font-semibold tracking-tight text-slate-800">{title}</span>
      <button
        type="button"
        class="rounded-md p-1 text-slate-500 hover:bg-slate-100 lg:hidden"
        onclick={() => (sidebarOpen = false)}
      >
        ✕
      </button>
    </div>

    <nav class="flex-1 space-y-1 overflow-y-auto p-4">
      {#each navItems as item}
        <a
          href={item.href}
          class="flex items-center rounded-lg px-3 py-2 text-sm font-medium transition-colors {item.active
            ? 'bg-indigo-50 text-indigo-600'
            : 'text-slate-600 hover:bg-slate-100 hover:text-slate-900'}"
        >
          {item.label}
        </a>
      {/each}
    </nav>

    <div class="border-t border-slate-200 p-4 text-xs text-slate-500">
      v1.0 • Ready
    </div>
  </aside>

  <!-- Main Column -->
  <div class="flex flex-1 flex-col overflow-hidden">
    <!-- Top Header -->
    <header class="flex h-16 shrink-0 items-center justify-between border-b border-slate-200 bg-white px-4 sm:px-6">
      <div class="flex items-center gap-3">
        <button
          type="button"
          aria-label="Open menu"
          class="rounded-lg border border-slate-200 p-2 text-slate-600 hover:bg-slate-50 lg:hidden"
          onclick={() => (sidebarOpen = true)}
        >
          ☰
        </button>
        <h1 class="text-base font-semibold text-slate-800 sm:text-lg">Dashboard</h1>
      </div>

      <div class="flex items-center gap-3">
        {#if headerActions}
          {@render headerActions()}
        {/if}
      </div>
    </header>

    <!-- Scrollable Canvas Workspace -->
    <main class="flex-1 overflow-y-auto p-4 sm:p-6 lg:p-8">
      <!-- Optional subtle dot-grid background for a "canvas" feel -->
      <div
        class="min-h-full rounded-xl border border-dashed border-slate-300 bg-[radial-gradient(#cbd5e1_1px,transparent_1px)] [background-size:16px_16px] p-4 sm:p-6"
      >
        {#if children}
          {@render children()}
        {:else}
          <!-- Default Placeholder Grid -->
          <div class="grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-4">
            {#each Array(4) as _, i}
              <div class="rounded-xl border border-slate-200 bg-white p-5 shadow-xs">
                <p class="text-xs font-medium uppercase tracking-wider text-slate-400">Metric {i + 1}</p>
                <p class="mt-2 text-2xl font-bold text-slate-800">--</p>
              </div>
            {/each}
          </div>
        {/if}
      </div>
    </main>
  </div>
</div>
