// copyText copies with the Clipboard API, which browsers expose only on secure origins
// (https or localhost). Over plain http on a LAN it is missing, so the field's text is
// selected instead and the caller asks the user to press Ctrl/⌘+C. Returns true if copied.
export async function copyText(text: string, field?: HTMLInputElement | null): Promise<boolean> {
	try {
		if (navigator.clipboard) {
			await navigator.clipboard.writeText(text);
			return true;
		}
	} catch {
		// denied: fall through to selecting the text
	}
	field?.focus();
	field?.select();
	return false;
}
