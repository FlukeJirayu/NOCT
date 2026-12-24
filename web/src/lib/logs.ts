export type LogLevel = 'error' | 'warn' | '';

// The values of the since parameter of /containers/logs.
export const LOG_RANGES = ['15m', '1h', '6h', '24h'] as const;
export type LogRange = '' | (typeof LOG_RANGES)[number]; // '' is the live tail

// The most lines the API sends per container before the new ones.
export const MAX_TAIL = 1000;

// A time range asks for as many lines as the API allows; tail sizes the live tail only.
export function logsQuery(names: string[], tail: string, range: LogRange): string {
	const q = new URLSearchParams(names.map((n) => ['name', n]));
	q.set('tail', range ? String(MAX_TAIL) : tail);
	if (range) q.set('since', range);
	return q.toString();
}

// The level word in a line, as most log viewers read it. stderr alone says little:
// many programs (Go's slog, Python logging) write every line there.
export function logLevel(text: string): LogLevel {
	if (/\b(error|fatal|panic|critical)\b/i.test(text)) return 'error';
	if (/\bwarn(ing)?\b/i.test(text)) return 'warn';
	return '';
}

// min 'warn' keeps warnings and errors; 'error' keeps errors only.
export function matchesLevel(text: string, min: 'all' | 'warn' | 'error'): boolean {
	if (min === 'all') return true;
	const l = logLevel(text);
	return min === 'warn' ? l !== '' : l === 'error';
}
