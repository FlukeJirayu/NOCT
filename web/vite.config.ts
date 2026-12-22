import tailwindcss from '@tailwindcss/vite';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vite';

export default defineConfig({
	plugins: [
		tailwindcss(),
		sveltekit({
			compilerOptions: {
				// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
				runes: ({ filename }) =>
					filename.split(/[/\\]/).includes('node_modules') ? undefined : true
			},

			// SPA: the Go server embeds build/ and serves index.html for unknown paths.
			adapter: adapter({ fallback: 'index.html' })
		})
	],
	server: {
		// `make dev`: Go API listens on :8080.
		proxy: { '/api': 'http://localhost:8080' }
	}
});
