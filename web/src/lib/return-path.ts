/**
 * The page to open after login: `next` if it is a path of this app outside its API, otherwise
 * `base` (the overview). `next` comes from the address bar, so anyone can put anything in it.
 * `base` ends with a slash.
 */
export function returnPath(next: string | null, base: string): string {
	if (!next?.startsWith(base)) return base;
	const path = next.split('?', 1)[0];
	// Every page has a path of plain segments. This leaves out schemes, //host, backslashes,
	// control characters and anything percent-encoded.
	if (!/^(\/[\w.~-]+)+\/?$/.test(path) && path !== base) return base;
	if (path.replace(/\/$/, '') === `${base}login`) return base;
	// The API answers with JSON, not a page.
	if (`${path}/`.startsWith(`${base}api/`)) return base;
	// The URL parser resolves dot segments and drops line breaks: refuse what it would change.
	const url = new URL(next, 'http://noct.invalid');
	return url.pathname + url.search === next ? next : base;
}
