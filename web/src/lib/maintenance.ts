import type { components } from '#lib/api/schema.js';
import { locale, t } from './strings.ts';

export type Schedule = components['schemas']['MaintenanceSchedule'];
export type Target = components['schemas']['MaintenanceTarget'];
type Day = NonNullable<Schedule['days']>[number];

const MINUTE = 60_000;
const DAY = 24 * 60 * MINUTE;
export const weekdays: Day[] = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
const MONDAY = Date.UTC(2024, 0, 1);

export function dayName(day: Day, weekday: 'long' | 'short'): string {
	const at = MONDAY + weekdays.indexOf(day) * DAY;
	return new Intl.DateTimeFormat(locale, { weekday, timeZone: 'UTC' }).format(at);
}

const pad = (n: number) => String(n).padStart(2, '0');

// "02:00–03:00", on the clock of the window's zone. The clocks may change during it: the
// duration is elapsed time, so the end is then an hour off this.
function clockRange(startTime: string, minutes: number): string {
	const [h, m] = startTime.split(':').map(Number);
	const end = h * 60 + m + minutes;
	const text = `${startTime}–${pad(Math.floor(end / 60) % 24)}:${pad(end % 60)}`;
	return end >= 24 * 60 ? t.maintenance.nextDay(text) : text;
}

function dateFormat(at: number, now: number, timeZone?: string) {
	const sameYear = new Date(at).getFullYear() === new Date(now).getFullYear();
	return new Intl.DateTimeFormat(locale, {
		day: 'numeric',
		month: 'short',
		year: sameYear ? undefined : 'numeric',
		hour: '2-digit',
		minute: '2-digit',
		hourCycle: 'h23',
		timeZone
	});
}

// "14:00" today, or "27 Dec, 14:00".
export function untilText(iso: string, now = Date.now()): string {
	const at = Date.parse(iso);
	const today = new Date(at).toDateString() === new Date(now).toDateString();
	return today
		? new Intl.DateTimeFormat(locale, { timeStyle: 'short', hourCycle: 'h23' }).format(at)
		: dateFormat(at, now).format(at);
}

// When a window is active: "Every Sunday 02:00–03:00 Asia/Bangkok", or the dates of a one-time one.
export function scheduleText(s: Schedule, now = Date.now()): string {
	if (s.type === 'once') {
		const [from, to] = [Date.parse(s.startsAt ?? ''), Date.parse(s.endsAt ?? '')];
		if (new Date(from).toDateString() !== new Date(to).toDateString())
			return `${dateFormat(from, now).format(from)} – ${dateFormat(to, now).format(to)}`;
		return `${dateFormat(from, now).format(from)}–${untilText(s.endsAt ?? '', to)}`;
	}
	const days = weekdays.filter((d) => s.days?.includes(d));
	const names =
		days.length === 7
			? null
			: new Intl.ListFormat(locale).format(days.map((d) => dayName(d, 'long')));
	const text = t.maintenance.weekly(
		names,
		clockRange(s.startTime ?? '', s.durationMinutes ?? 0),
		s.timeZone ?? ''
	);
	if (!s.endDate) return text;
	const last = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeZone: 'UTC' });
	return `${text}, ${t.maintenance.lastDay(last.format(Date.parse(s.endDate)))}`;
}

// The next start on the reader's clock. It says so when the window's zone shows another time.
export function nextText(startsAt: string, zone: string | undefined, now = Date.now()): string {
	const at = Date.parse(startsAt);
	const here = dateFormat(at, now).format(at);
	let same: boolean;
	try {
		same = !zone || dateFormat(at, now, zone).format(at) === here;
	} catch {
		same = false; // a zone that this browser does not know
	}
	return same ? t.maintenance.next(here) : t.maintenance.nextLocal(here);
}

export function covered<T extends { id: number; tags: string[] }>(target: Target, items: T[]): T[] {
	if (target.type === 'all') return items;
	return items.filter((m) =>
		target.type === 'tag' ? m.tags.includes(target.tag ?? '') : target.monitorIds?.includes(m.id)
	);
}

export function coverText(
	target: Target,
	items: { id: number; name: string; tags: string[] }[]
): string {
	const list = covered(target, items);
	const L = t.maintenance.covers;
	if (target.type === 'all') return L.all(list.length);
	if (target.type === 'tag') return L.tag(target.tag ?? '', list.length);
	if (!list.length) return L.none;
	return list.length <= 3 ? L.names(list.map((m) => m.name).join(', ')) : L.monitors(list.length);
}

// How far the clock of a zone is ahead of UTC at an instant, in ms.
function offsetAt(clock: Intl.DateTimeFormat, at: number): number {
	const p = Object.fromEntries(clock.formatToParts(at).map((x) => [x.type, Number(x.value)]));
	const shown = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second);
	return shown - Math.floor(at / 1000) * 1000;
}

// The first instant when the clock shows `wall` (written as if it were UTC), or the moment the
// clocks change when they skip it. The server has the same rule.
function instantOf(clock: Intl.DateTimeFormat, wall: number): number {
	const before = offsetAt(clock, wall - DAY);
	const after = offsetAt(clock, wall + DAY);
	for (const o of [Math.max(before, after), Math.min(before, after)])
		if (offsetAt(clock, wall - o) === o) return wall - o;
	let [lo, hi] = [wall - DAY, wall + DAY];
	while (hi - lo > 1) {
		const mid = Math.floor((lo + hi) / 2);
		if (offsetAt(clock, mid) === before) lo = mid;
		else hi = mid;
	}
	return hi;
}

// The next start of a weekly schedule that is not saved yet. A saved one has it from the server.
export function nextStart(s: Schedule, now = Date.now()): string | null {
	if (!s.days?.length || !s.startTime) return null;
	let clock;
	try {
		clock = new Intl.DateTimeFormat('en-US', {
			timeZone: s.timeZone,
			hourCycle: 'h23',
			year: 'numeric',
			month: 'numeric',
			day: 'numeric',
			hour: 'numeric',
			minute: 'numeric',
			second: 'numeric'
		});
	} catch {
		return null;
	}
	const shown = now + offsetAt(clock, now);
	const today = shown - (((shown % DAY) + DAY) % DAY);
	const [h, m] = s.startTime.split(':').map(Number);
	for (let i = 0; i <= 7; i++) {
		const date = today + i * DAY;
		if (s.endDate && new Date(date).toISOString().slice(0, 10) > s.endDate) return null;
		if (!s.days.includes(weekdays[(new Date(date).getUTCDay() + 6) % 7])) continue;
		const start = instantOf(clock, date + (h * 60 + m) * MINUTE);
		if (start > now) return new Date(start).toISOString();
	}
	return null;
}

// The value of a datetime-local field for an instant, on the reader's clock.
export function toLocalInput(at: number): string {
	const d = new Date(at);
	return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
