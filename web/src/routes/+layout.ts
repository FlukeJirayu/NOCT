import { redirect, error } from '@sveltejs/kit';
import { resolve } from '$app/paths';
import { api } from '#lib/api/client.js';
import type { LayoutLoad } from './$types';

// Pure SPA: no server rendering, no prerendering (data is always live).
export const ssr = false;
export const prerender = false;

// Route guard: first run goes to /setup, no session goes to /login, a session skips both.
export const load: LayoutLoad = async ({ url }) => {
	const setup = resolve('/setup');
	const login = resolve('/login');

	const health = await api.GET('/healthz').catch(() => null);
	if (!health?.data) error(503, 'server unavailable');

	if (health.data.setupRequired) {
		if (url.pathname !== setup) redirect(307, setup);
		return { user: null };
	}
	if (url.pathname === setup) redirect(307, login);

	const me = await api.GET('/auth/me');
	if (me.data) {
		if (url.pathname === login) redirect(307, resolve('/'));
		return { user: me.data };
	}
	if (url.pathname !== login) redirect(307, login);
	return { user: null };
};
