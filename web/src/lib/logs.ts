export type LogLevel = 'error' | 'warn' | '';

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
