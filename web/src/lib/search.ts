// Matching for the search box. No word boundaries: Thai is written without spaces.
// Not toLocaleLowerCase: a Turkish browser makes the I of "API" another letter than i.
// NFC keeps the two ways to write sara am apart, also with a tone mark in between.
const norm = (s: string) =>
	s
		.normalize('NFC')
		.replace(/\u0e4d([\u0e48-\u0e4b]?)\u0e32/g, '$1\u0e33')
		.toLowerCase()
		.replaceAll('i\u0307', 'i'); // what İ becomes

export const searchWords = (q: string): string[] => norm(q).split(/\s+/).filter(Boolean);

// Every word must be somewhere: 0 = all in the name, which starts with the first one, 1 = all in
// the name, 2 = some only in the other fields, null = no match.
export function matchRank(words: string[], name: string, others: string[]): 0 | 1 | 2 | null {
	const n = norm(name);
	const rest = words.filter((w) => !n.includes(w));
	if (!rest.length) return !words.length || n.startsWith(words[0]) ? 0 : 1;
	const o = norm(others.join('\n'));
	return rest.every((w) => o.includes(w)) ? 2 : null;
}

// The best match first, then the lowest `problem`, then the order of items.
export function searchItems<T>(
	items: T[],
	q: string,
	fields: (item: T) => { name: string; others: string[]; problem?: number }
): T[] {
	const words = searchWords(q);
	return items
		.flatMap((item) => {
			const { name, others, problem = 0 } = fields(item);
			const rank = matchRank(words, name, others);
			return rank === null ? [] : { item, rank, problem };
		})
		.sort((a, b) => a.rank - b.rank || a.problem - b.problem)
		.map((x) => x.item);
}
