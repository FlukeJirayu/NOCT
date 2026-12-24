import createClient from 'openapi-fetch';
import { invalidateAll } from '$app/navigation';
import { resolve } from '$app/paths';
import type { paths } from './schema';

// The API's URL: under the sub-path when PUBLIC_URL has one (the server sets it in the page).
export const apiBase = `${resolve('/')}api/v1`;

// X-Requested-With is the CSRF guard the server requires on cookie-authenticated writes.
export const api = createClient<paths>({
	baseUrl: apiBase,
	headers: { 'X-Requested-With': 'fetch' }
});

// The session ended: the layout guard sends the user to /login. /auth/* answers 401 to the
// guard itself and to a wrong password. One at a time: the guard's rerun also reloads the page
// data, which answers 401 again.
let leaving = false;
api.use({
	onResponse({ response, schemaPath }) {
		if (response.status !== 401 || schemaPath.startsWith('/auth/') || leaving) return;
		leaving = true;
		void invalidateAll().finally(() => (leaving = false));
	}
});
