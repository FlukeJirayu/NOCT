import createClient from 'openapi-fetch';
import type { paths } from './schema';

// X-Requested-With is the CSRF guard the server requires on cookie-authenticated writes.
export const api = createClient<paths>({
	baseUrl: '/api/v1',
	headers: { 'X-Requested-With': 'fetch' }
});
