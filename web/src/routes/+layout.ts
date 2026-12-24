import { redirect, error } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api } from '#lib/api/client.js';
import { returnPath } from '#lib/return-path.js';
import type { components } from '#lib/api/schema.js';
import type { LayoutLoad } from './$types';

// Pure SPA: no server rendering, no prerendering (data is always live).
export const ssr = false;
export const prerender = false;

// Route guard: first run goes to /setup, no session goes to /login, a session skips both.
// /login gets the page that was asked for in ?next=, and the guard opens it once there is a session.
// Kept while the server is away, so the app stays on screen and the page can offer a retry.
let last: { user: components['schemas']['User'] } | null = null;
const unavailable = () => last ?? error(503, 'server unavailable');

export const load: LayoutLoad = async ({ route, untrack, url: tracked }) => {
	// Runs again when the page changes, not when only its query does: the monitor list keeps its
	// filters there.
	void route.id;
	const url = untrack(() => new URL(tracked));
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
		if (url.pathname === login)
			redirect(307, returnPath(url.searchParams.get('next'), resolve('/')));
		return (last = { user: me.data });
	}
	last = null;
	if (url.pathname !== login) {
		const next = url.pathname + url.search;
		redirect(307, next === resolve('/') ? login : `${login}?next=${encodeURIComponent(next)}`);
	}
	return { user: null };
};
