import type uPlot from 'uplot';

type Size = { width: number; height: number };

const OFFSET = 12; // between the crosshair and the box, in px
const NEAR = 5; // how far beside a line or a lone dot the cursor still reads its value, in px

// Right of and below the cursor; left of it when the right side has no room. Always inside
// the plot, and at its left or top edge when the box is larger than the plot.
export function tooltipPosition(plot: Size, cursor: { left: number; top: number }, box: Size) {
	const right = cursor.left + OFFSET;
	const left = right + box.width > plot.width ? cursor.left - OFFSET - box.width : right;
	return {
		left: Math.max(0, Math.min(left, plot.width - box.width)),
		top: Math.max(0, Math.min(cursor.top + OFFSET, plot.height - box.height))
	};
}

export const reachOf = (u: uPlot) => u.posToVal(NEAR, 'x') - u.posToVal(0, 'x');

type Options = {
	time: (idx: number | null, ms: number) => string; // idx is null where there is no point
	value: (v: number) => string;
	noData: string;
	lines: () => { name: string; color: string }[]; // color is a CSS variable
	status?: (idx: number) => string | null; // shown under the time
};

// A box beside the crosshair with the time and the value of each line. One plugin serves every
// uPlot a chart component builds, so a rebuild (new data, theme) under a resting mouse keeps
// the box open. Its DOM lives in the plot and goes with uPlot's destroy().
export function chartTooltip({ time, value, noData, lines, status }: Options): uPlot.Plugin {
	let box: HTMLElement;
	let touch = false; // a tap leaves uPlot's cursor behind; the legend shows its values
	let last = { left: -10, top: -10 };

	function el(tag: string, className: string, text = '') {
		const node = document.createElement(tag);
		node.className = className;
		node.textContent = text;
		return node;
	}

	return {
		hooks: {
			init: (u) => {
				box = el(
					'div',
					'pointer-events-none absolute top-0 left-0 z-10 max-w-full rounded-md border bg-popover px-2.5 py-1.5 font-sans text-xs text-popover-foreground shadow-md'
				);
				box.setAttribute('aria-hidden', 'true');
				box.hidden = true;
				u.over.append(box);
				// Pointer events come before the mouse events a browser makes up for a tap.
				for (const type of ['pointerdown', 'pointermove'] as const)
					u.over.addEventListener(type, (e) => (touch = e.pointerType === 'touch'));
			},
			ready: (u) => {
				const parent = u.root.parentElement;
				if (!parent) return;
				if (last.left >= 0 && parent.matches(':hover')) u.setCursor(last);
				// A mouse that leaves right after a rebuild was never seen inside the new plot.
				const hide = () => u.setCursor({ left: -10, top: -10 });
				parent.onmouseleave = hide;
				parent.onmousemove = (e) => {
					if (!touch && (u.cursor.left ?? -10) >= 0 && !u.over.contains(e.target as Node)) hide();
				};
			},
			destroy: (u) => {
				last = { left: u.cursor.left ?? -10, top: u.cursor.top ?? -10 };
			},
			setCursor: (u) => {
				const { left = -10, top = -10, idxs } = u.cursor;
				box.hidden = touch || left < 0;
				if (box.hidden) return;

				const idx = idxs?.[0];
				const values = u.data.slice(1).map((ys) => (idx == null ? null : ys[idx]));
				// In a hole there is no point to name, so say where the cursor is.
				const at = idx == null ? u.posToVal(left, 'x') : u.data[0][idx];
				const note = idx == null ? null : status?.(idx);
				box.replaceChildren(
					el('div', 'text-muted-foreground tabular-nums', time(idx ?? null, at * 1000)),
					...(note ? [el('div', 'font-semibold', note)] : []),
					...values.flatMap((v, i) => {
						if (!u.series[i + 1].show) return []; // switched off in the legend
						const { name, color } = lines()[i];
						const row = el('div', 'flex items-center gap-2');
						const dot = el('span', 'size-2 shrink-0 rounded-full');
						dot.style.background = `var(${color})`;
						row.append(
							dot,
							el('span', 'truncate', name),
							el(
								'span',
								'ml-auto shrink-0 pl-2 font-medium tabular-nums',
								v == null ? noData : value(v)
							)
						);
						return [row];
					})
				);
				const pos = tooltipPosition(
					{ width: u.over.clientWidth, height: u.over.clientHeight },
					{ left, top },
					{ width: box.offsetWidth, height: box.offsetHeight }
				);
				box.style.transform = `translate(${pos.left}px, ${pos.top}px)`;
			}
		}
	};
}
