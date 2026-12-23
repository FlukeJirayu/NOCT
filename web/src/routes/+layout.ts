import { redirect, error } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api } from '#lib/api/client.js';
import type { components } from '#lib/api/schema.js';
import type { LayoutLoad } from './$types';

// Pure SPA: no server rendering, no prerendering (data is always live).
export const ssr = false;
export const prerender = false;

// Route guard: first run goes to /setup, no session goes to /login, a session skips both.
// Kept while the server is away, so the app stays on screen and the page can offer a retry.
let last: { user: components['schemas']['User'] } | null = null;
const unavailable = () => last ?? error(503, 'server unavailable');

export const load: LayoutLoad = async ({ url }) => {
	const setup = resolve('/setup');
	const login = resolve('/login');

	const health = await api.GET('/healthz').catch(() => null);
	// 503: Noct runs but is unhealthy (say, a full disk). The pages still load, and are needed then.
	if (!health?.data && health?.response.status !== 503) return unavailable();

	if (health.data?.setupRequired) {
		if (url.pathname !== setup) redirect(307, setup);
		return { user: null };
	}
	if (url.pathname === setup) redirect(307, login);

	const me = await api.GET('/auth/me').catch(() => null);
	if (!me || (!me.data && me.response.status !== 401)) return unavailable();
	if (me.data) {
		if (url.pathname === login) redirect(307, resolve('/'));
		return (last = { user: me.data });
	}
	last = null;
	if (url.pathname !== login) redirect(307, login);
	return { user: null };
};
