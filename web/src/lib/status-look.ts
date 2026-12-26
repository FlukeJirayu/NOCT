import CircleCheck from '@lucide/svelte/icons/circle-check';
import CircleQuestionMark from '@lucide/svelte/icons/circle-question-mark';
import CircleMinus from '@lucide/svelte/icons/circle-minus';
import CircleX from '@lucide/svelte/icons/circle-x';
import Clock from '@lucide/svelte/icons/clock';
import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
import Wrench from '@lucide/svelte/icons/wrench';
import CirclePause from '@lucide/svelte/icons/circle-pause';

// The icon and colour of each status, for every place that shows one.
// Colour always comes with an icon and text. The chip background is the status colour
// mixed into the card colour, opaque, so the text contrast does not depend on what is
// behind the chip.
export const statusLook = {
	up: { icon: CircleCheck, cls: 'text-status-up', color: 'var(--status-up)' },
	down: { icon: CircleX, cls: 'text-status-down', color: 'var(--status-down)' },
	pending: { icon: Clock, cls: 'text-status-pending', color: 'var(--status-pending)' },
	maintenance: {
		icon: Wrench,
		cls: 'text-status-maintenance',
		color: 'var(--status-maintenance)'
	},
	paused: { icon: CirclePause, cls: 'text-status-paused', color: 'var(--status-paused)' },
	unknown: {
		icon: CircleQuestionMark,
		cls: 'text-status-unknown',
		color: 'var(--status-unknown)'
	},
	// Outages that are over: the monitor recovered, or something else ended it.
	resolved: { icon: CircleCheck, cls: 'text-muted-foreground', color: 'var(--muted-foreground)' },
	ended: { icon: CircleMinus, cls: 'text-muted-foreground', color: 'var(--muted-foreground)' },
	warning: { icon: TriangleAlert, cls: 'text-status-pending', color: 'var(--status-pending)' }
};
