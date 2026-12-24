import type { components } from './api/schema';

export type Configuration = components['schemas']['Configuration'];

export const maxFileBytes = 1 << 20; // the server's limit for a request body

export type FileProblem = 'tooLarge' | 'notJson' | 'notExport' | 'format';

// Only what the server cannot explain well: it checks everything else.
export function parseConfiguration(
	text: string
): { file: Configuration } | { problem: FileProblem } {
	if (new TextEncoder().encode(text).length > maxFileBytes) return { problem: 'tooLarge' };
	let file: Partial<Configuration> | null;
	try {
		file = JSON.parse(text) as Partial<Configuration> | null;
	} catch {
		return { problem: 'notJson' };
	}
	const format: unknown = file?.noct?.format;
	if (typeof format !== 'number') return { problem: 'notExport' };
	if (format !== 1) return { problem: 'format' };
	return { file: file as Configuration };
}
