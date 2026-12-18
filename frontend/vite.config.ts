import tailwindcss from '@tailwindcss/vite';
import adapter from '@sveltejs/adapter-auto';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig, loadEnv } from 'vite';

export default defineConfig(({ mode }) => {
	// Where the Go API listens during development. Set API_URL (in the
	// environment or frontend/.env) if the backend runs elsewhere. The empty
	// prefix lets loadEnv read API_URL; it is only used here, in Node, and is
	// never exposed to the browser bundle.
	const apiURL = loadEnv(mode, '.', '').API_URL || 'http://localhost:8080';

	return {
		server: {
			// Forward /api to the Go backend so the browser sees a single origin
			// and the API needs no CORS headers. In production, put a reverse
			// proxy in front that does the same thing.
			proxy: {
				'/api': { target: apiURL, changeOrigin: true }
			}
		},
		plugins: [
			// Keep Tailwind ahead of sveltekit(), the order the Tailwind SvelteKit guide uses.
			tailwindcss(),
			sveltekit({
				compilerOptions: {
					// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
					runes: ({ filename }) =>
						filename.split(/[/\\]/).includes('node_modules') ? undefined : true
				},

				// adapter-auto only supports some environments, see https://svelte.dev/docs/kit/adapter-auto for a list.
				// If your environment is not supported, or you settled on a specific environment, switch out the adapter.
				// See https://svelte.dev/docs/kit/adapters for more information about adapters.
				adapter: adapter()
			})
		]
	};
});
