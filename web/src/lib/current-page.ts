/**
 * Whether the page at `path` is the one a menu link opens, or a page below it. Both carry the
 * sub-path Noct runs under. The overview's `href` ends with a slash, so nothing is below it.
 */
export function isCurrentPage(path: string, href: string): boolean {
	return path === href || path.startsWith(`${href}/`);
}
