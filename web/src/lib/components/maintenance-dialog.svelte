<script lang="ts">
	import { untrack } from 'svelte';
	import { api } from '#lib/api/client.js';
	import type { components } from '#lib/api/schema.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Checkbox } from '#lib/components/ui/checkbox/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import * as NativeSelect from '#lib/components/ui/native-select/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import {
		coverText,
		dayName,
		nextStart,
		nextText,
		scheduleText,
		toLocalInput,
		weekdays,
		type Schedule,
		type Target
	} from '#lib/maintenance.js';
	import { noFilters, filterMonitors } from '#lib/monitor-list.js';
	import { monitors } from '#lib/monitors.svelte.js';
	import { locale, t } from '#lib/strings.js';

	type Window = components['schemas']['MaintenanceWindow'];
	type Props = { open: boolean; editing: Window | null; onsaved: () => unknown };
	let { open = $bindable(), editing, onsaved }: Props = $props();
	const M = t.maintenance;
	const L = M.form;

	const here = Intl.DateTimeFormat().resolvedOptions().timeZone;
	const HOUR = 3_600_000;
	const blank = () => {
		const start = Math.ceil(Date.now() / HOUR) * HOUR; // the next full hour
		return {
			name: '',
			note: '',
			target: 'monitors' as Target['type'],
			tag: '',
			ids: [] as number[],
			type: 'once' as Schedule['type'],
			startsAt: toLocalInput(start),
			endsAt: toLocalInput(start + HOUR),
			days: ['sun'] as NonNullable<Schedule['days']>,
			startTime: '02:00',
			duration: 60 as number | null,
			zone: here,
			endDate: ''
		};
	};
	let f = $state(blank());
	let q = $state('');
	let errors = $state<Record<string, string>>({});
	let busy = $state(false);

	$effect(() => {
		if (!open) return;
		const next = blank();
		const w = editing;
		if (w) {
			const s = w.schedule;
			Object.assign(next, {
				name: w.name,
				note: w.note,
				target: w.target.type,
				tag: w.target.tag ?? '',
				ids: w.target.monitorIds ?? [],
				type: s.type
			});
			if (s.type === 'once') {
				next.startsAt = toLocalInput(Date.parse(s.startsAt ?? ''));
				next.endsAt = toLocalInput(Date.parse(s.endsAt ?? ''));
			} else {
				next.days = s.days ?? [];
				next.startTime = s.startTime ?? '';
				next.duration = s.durationMinutes ?? null;
				next.zone = s.timeZone ?? here;
				next.endDate = s.endDate ?? '';
			}
		}
		untrack(() => {
			f = next;
			q = '';
			errors = {};
		});
	});

	// Some browsers leave UTC out, and a saved zone may be one that this browser does not list.
	const zones = $derived(
		[...new Set([here, f.zone, 'UTC', ...Intl.supportedValuesOf('timeZone')])].sort()
	);
	const tags = $derived(
		[...new Set([...monitors.items.flatMap((m) => m.tags), ...(f.tag ? [f.tag] : [])])].sort()
	);
	const names = new Intl.Collator(locale, { numeric: true });
	const found = $derived(
		filterMonitors(monitors.items, { ...noFilters, q }).toSorted((a, b) =>
			names.compare(a.name, b.name)
		)
	);

	const target = $derived<Target>(
		f.target === 'tag'
			? { type: 'tag', tag: f.tag }
			: f.target === 'monitors'
				? { type: 'monitors', monitorIds: f.ids }
				: { type: 'all' }
	);
	// A saved time that was not touched is sent as it was: the field has no seconds.
	function instant(value: string, saved: string | undefined): string | undefined {
		if (saved && value === toLocalInput(Date.parse(saved))) return saved;
		const at = new Date(value);
		return Number.isNaN(at.getTime()) ? undefined : at.toISOString();
	}
	const schedule = $derived<Schedule>(
		f.type === 'once'
			? {
					type: 'once',
					startsAt: instant(f.startsAt, editing?.schedule.startsAt),
					endsAt: instant(f.endsAt, editing?.schedule.endsAt)
				}
			: {
					type: 'weekly',
					days: f.days,
					startTime: f.startTime,
					durationMinutes: f.duration ?? 0,
					timeZone: f.zone,
					...(f.endDate && { endDate: f.endDate })
				}
	);
	const complete = $derived(
		f.type === 'once'
			? !!schedule.startsAt && !!schedule.endsAt && schedule.startsAt < schedule.endsAt
			: !!f.days.length && !!f.startTime && !!f.duration
	);
	const summary = $derived.by(() => {
		if (!complete) return '';
		const next = f.type === 'weekly' ? nextStart(schedule) : null;
		return [
			scheduleText(schedule),
			next && nextText(next, schedule.timeZone),
			coverText(target, monitors.items)
		]
			.filter(Boolean)
			.join(', ');
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (busy) return;
		errors = {};
		if (!f.name.trim()) errors.name = L.needName;
		if (f.target === 'tag' && !f.tag) errors.tag = L.needTag;
		if (f.target === 'monitors' && !f.ids.length) errors.monitorIds = L.needMonitor;
		if (f.type === 'once') {
			if (!schedule.startsAt) errors.startsAt = L.needDate;
			if (!schedule.endsAt) errors.endsAt = L.needDate;
			else if (Date.parse(schedule.endsAt) <= Date.parse(schedule.startsAt ?? ''))
				errors.endsAt = L.endFirst;
		} else if (!f.days.length) errors.days = L.needDay;
		if (Object.keys(errors).length) return;
		busy = true;
		const body = { name: f.name.trim(), note: f.note.trim(), target, schedule };
		try {
			const { error } = editing
				? await api.PUT('/maintenance/{windowId}', {
						params: { path: { windowId: editing.id } },
						body
					})
				: await api.POST('/maintenance', { body });
			if (error) {
				// "schedule.endsAt" -> endsAt, "target.monitorIds.0" -> monitorIds
				for (const x of error.errors ?? []) {
					const parts = x.field.split('.');
					errors[['schedule', 'target'].includes(parts[0]) ? (parts[1] ?? 'form') : parts[0]] ??=
						`${t.monitor.invalid}: ${x.message}`;
				}
				if (!error.errors?.length) errors.form = error.detail ?? error.title;
				return;
			}
			open = false;
			await onsaved();
		} catch {
			errors = { form: t.errors.network };
		} finally {
			busy = false;
		}
	}
</script>

{#snippet problem(key: string)}
	{#if errors[key]}
		<p id="m-{key}-error" role="alert" class="wrap-anywhere text-destructive">{errors[key]}</p>
	{/if}
{/snippet}

<Dialog.Root bind:open>
	<Dialog.Content class="max-h-[90dvh] overflow-y-auto sm:max-w-lg">
		<form onsubmit={submit} novalidate class="grid grid-cols-1 gap-5">
			<Dialog.Header>
				<Dialog.Title class="pr-8">{editing ? M.editTitle : M.add}</Dialog.Title>
			</Dialog.Header>
			{@render problem('form')}
			<div class="grid gap-2">
				<Label for="m-name">{L.name}</Label>
				<Input
					id="m-name"
					autocomplete="off"
					maxlength={100}
					bind:value={f.name}
					placeholder={L.namePlaceholder}
					aria-invalid={!!errors.name}
					aria-describedby="m-name-error"
				/>
				{@render problem('name')}
			</div>

			<div class="grid grid-cols-1 gap-2">
				<Label for="m-target">{L.target}</Label>
				<NativeSelect.Root id="m-target" bind:value={f.target}>
					{#each ['monitors', 'tag', 'all'] as const as x (x)}
						<NativeSelect.Option value={x}>{L.targets[x]}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
				{#if f.target === 'monitors'}
					<Input
						type="search"
						bind:value={q}
						placeholder={L.searchMonitors}
						aria-label={L.searchMonitors}
					/>
					<div
						role="group"
						aria-label={L.target}
						class="max-h-44 overflow-y-auto rounded-md border px-3 py-1"
					>
						{#each found as m (m.id)}
							<div class="flex min-h-10 items-center gap-2">
								<Checkbox
									id="m-monitor-{m.id}"
									checked={f.ids.includes(m.id)}
									onCheckedChange={(on) =>
										(f.ids = on ? [...f.ids, m.id] : f.ids.filter((x) => x !== m.id))}
								/>
								<Label
									for="m-monitor-{m.id}"
									class="min-w-0 flex-1 py-2.5 font-normal wrap-anywhere"
								>
									{m.name}
								</Label>
							</div>
						{:else}
							<p class="py-2 text-muted-foreground">{L.noMatch}</p>
						{/each}
					</div>
					<p class="text-muted-foreground tabular-nums" aria-live="polite">
						{L.chosen(f.ids.length)}
					</p>
				{:else}
					{#if f.target === 'tag'}
						{#if tags.length}
							<NativeSelect.Root
								aria-label={L.tag}
								bind:value={f.tag}
								aria-invalid={!!errors.tag}
								aria-describedby="m-tag-error"
							>
								<NativeSelect.Option value="">–</NativeSelect.Option>
								{#each tags as x (x)}
									<NativeSelect.Option value={x}>#{x}</NativeSelect.Option>
								{/each}
							</NativeSelect.Root>
						{:else}
							<p>{L.noTags}</p>
						{/if}
					{/if}
					<p class="text-xs text-muted-foreground">{L.targetHint}</p>
				{/if}
				{@render problem('tag')}
				{@render problem('monitorIds')}
			</div>

			<div class="grid gap-2">
				<Label for="m-type">{L.when}</Label>
				<NativeSelect.Root id="m-type" bind:value={f.type}>
					{#each ['once', 'weekly'] as const as x (x)}
						<NativeSelect.Option value={x}>{L.types[x]}</NativeSelect.Option>
					{/each}
				</NativeSelect.Root>
			</div>
			{#if f.type === 'once'}
				<div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
					{#each ['startsAt', 'endsAt'] as const as key (key)}
						<div class="grid min-w-0 content-start gap-2">
							<Label for="m-{key}">{L[key]}</Label>
							<Input
								id="m-{key}"
								type="datetime-local"
								class="min-w-0"
								bind:value={f[key]}
								aria-invalid={!!errors[key]}
								aria-describedby="m-{key}-error m-local-zone"
							/>
							{@render problem(key)}
						</div>
					{/each}
					<p id="m-local-zone" class="text-xs text-muted-foreground sm:col-span-2">
						{L.localZone(here)}
					</p>
				</div>
			{:else}
				<div class="grid gap-2">
					<p id="m-days" class="leading-none font-medium">{L.days}</p>
					<div
						role="group"
						aria-labelledby="m-days"
						aria-describedby="m-days-error"
						class="flex flex-wrap gap-1.5"
					>
						{#each weekdays as d (d)}
							<Button
								variant={f.days.includes(d) ? 'default' : 'outline'}
								class="min-w-11 px-2"
								aria-pressed={f.days.includes(d)}
								aria-label={dayName(d, 'long')}
								onclick={() =>
									(f.days = f.days.includes(d) ? f.days.filter((x) => x !== d) : [...f.days, d])}
							>
								{dayName(d, 'short')}
							</Button>
						{/each}
					</div>
					{@render problem('days')}
				</div>
				<div class="grid grid-cols-2 gap-4">
					<div class="grid min-w-0 content-start gap-2">
						<Label for="m-startTime">{L.startTime}</Label>
						<Input
							id="m-startTime"
							type="time"
							class="min-w-0"
							bind:value={f.startTime}
							aria-invalid={!!errors.startTime}
							aria-describedby="m-startTime-error"
						/>
						{@render problem('startTime')}
					</div>
					<div class="grid min-w-0 content-start gap-2">
						<Label for="m-duration">{L.duration}</Label>
						<Input
							id="m-duration"
							type="number"
							inputmode="numeric"
							min="1"
							max="1440"
							bind:value={f.duration}
							aria-invalid={!!errors.durationMinutes}
							aria-describedby="m-durationMinutes-error"
						/>
						{@render problem('durationMinutes')}
					</div>
				</div>
				<div class="grid grid-cols-1 gap-2">
					<Label for="m-zone">{L.zone}</Label>
					<NativeSelect.Root
						id="m-zone"
						bind:value={f.zone}
						aria-invalid={!!errors.timeZone}
						aria-describedby="m-timeZone-error m-zone-hint"
					>
						{#each zones as z (z)}<NativeSelect.Option value={z}>{z}</NativeSelect.Option>{/each}
					</NativeSelect.Root>
					{@render problem('timeZone')}
					<p id="m-zone-hint" class="text-xs text-muted-foreground">{L.zoneHint}</p>
				</div>
				<div class="grid gap-2">
					<Label for="m-endDate">{L.endDate}</Label>
					<Input
						id="m-endDate"
						type="date"
						class="min-w-0"
						bind:value={f.endDate}
						aria-invalid={!!errors.endDate}
						aria-describedby="m-endDate-error"
					/>
					{@render problem('endDate')}
				</div>
			{/if}

			<div class="grid gap-2">
				<Label for="m-note">{L.note}</Label>
				<Textarea
					id="m-note"
					maxlength={500}
					bind:value={f.note}
					aria-invalid={!!errors.note}
					aria-describedby="m-note-error"
				/>
				{@render problem('note')}
			</div>

			{#if summary}
				<p aria-live="polite" class="rounded-md bg-muted px-3 py-2 wrap-anywhere">{summary}</p>
			{/if}
			<Dialog.Footer>
				<Button type="button" variant="outline" onclick={() => (open = false)}>
					{t.monitor.cancel}
				</Button>
				<Button type="submit" disabled={busy}>{t.monitor.save}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
