<!-- src/lib/Navbar.svelte -->
<script lang="ts">
  import { page } from '$app/state';
</script>

<nav>
  <ul class="flex items-center gap-6">
    <li><a href="/"
      class={['hover:text-blue-600', page.url.pathname === '/home' ? 'text-blue-600 font-semibold' : 'text-gray-600']}>Home</a></li>
    <li
      class={['hover:text-blue-600', page.url.pathname === '/dashboard' ? 'text-blue-600 font-semibold' : 'text-gray-600']}><a href="/dashboard">Dashboard</a></li>
    <li
      class={['hover:text-blue-600', page.url.pathname === '/settings' ? 'text-blue-600 font-semibold' : 'text-gray-600']}><a href="/settings">Settings</a></li>
  </ul>
</nav>