// Dark mode on or off. Charts draw on a canvas with colours read from CSS once, so they
// read this to redraw when the theme changes.
export const theme = $state({
	dark: typeof document !== 'undefined' && document.documentElement.classList.contains('dark')
});

export function setDark(dark: boolean) {
	theme.dark = dark;
	document.documentElement.classList.toggle('dark', dark);
	localStorage.setItem('theme', dark ? 'dark' : 'light');
}
