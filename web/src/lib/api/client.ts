import createClient from 'openapi-fetch';
import { resolve } from '$app/paths';
import type { paths } from './schema';

// The API's URL: under the sub-path when PUBLIC_URL has one (the server sets it in the page).
export const apiBase = `${resolve('/')}api/v1`;

// X-Requested-With is the CSRF guard the server requires on cookie-authenticated writes.
export const api = createClient<paths>({
	baseUrl: apiBase,
	headers: { 'X-Requested-With': 'fetch' }
});
