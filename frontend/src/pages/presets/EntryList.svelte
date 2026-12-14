<script lang="ts">
	import Icon from '../../components/Icon.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import PresetEntryEditor from './PresetEntryEditor.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { PresetEntry } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		presetId: number;
		entries: PresetEntry[];
		onchange: (next: PresetEntry[]) => void;
	}

	let { presetId, entries, onchange }: Props = $props();

	let editorOpen = $state(false);
	let editingEntry = $state<PresetEntry | null>(null);
	let editorZone = $state<'before' | 'after'>('before');

	let draggingId = $state<number | null>(null);
	let dropZoneHighlight = $state<'before' | 'after' | null>(null);

	let beforeEntries = $derived(entries.filter((e) => e.zone !== 'after'));
	let afterEntries = $derived(entries.filter((e) => e.zone === 'after'));

	function openEntryEditor(entry: PresetEntry) {
		if (entry.marker) return;
		editingEntry = entry;
		editorZone = entry.zone === 'after' ? 'after' : 'before';
		editorOpen = true;
	}

	function openCreateEditor(zone: 'before' | 'after') {
		editingEntry = null;
		editorZone = zone;
		editorOpen = true;
	}

	async function toggleEnabled(entry: PresetEntry) {
		try {
			const updated = await api.patchPresetEntry(entry.id, { enabled: !entry.enabled });
			onchange(entries.map((item) => (item.id === entry.id ? updated : item)));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function handleEntrySaved(saved: PresetEntry) {
		onchange(
			entries.some((item) => item.id === saved.id)
				? entries.map((item) => (item.id === saved.id ? saved : item))
				: [...entries, saved]
		);
	}

	function handleEntryDeleted(entryId: number) {
		onchange(entries.filter((item) => item.id !== entryId));
	}

	async function commitOrder(nextBefore: PresetEntry[], nextAfter: PresetEntry[]) {
		const normalized: PresetEntry[] = [
			...nextBefore.map((e, i) => ({ ...e, zone: 'before', order: i })),
			...nextAfter.map((e, i) => ({ ...e, zone: 'after', order: nextBefore.length + i }))
		];
		const prev = entries;
		onchange(normalized);
		try {
			const saved = await api.reorderPresetEntries(
				presetId,
				normalized.map((e) => ({ id: e.id, zone: e.zone === 'after' ? 'after' : 'before' }))
			);
			onchange(saved);
		} catch (err) {
			onchange(prev);
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function handleDropOnItem(targetEntry: PresetEntry, targetZone: 'before' | 'after') {
		if (draggingId === null || draggingId === targetEntry.id) {
			draggingId = null;
			dropZoneHighlight = null;
			return;
		}
		const dragged = entries.find((e) => e.id === draggingId);
		draggingId = null;
		dropZoneHighlight = null;
		if (!dragged) return;

		const b = beforeEntries.filter((e) => e.id !== dragged.id);
		const a = afterEntries.filter((e) => e.id !== dragged.id);
		const list = targetZone === 'before' ? b : a;
		const idx = list.findIndex((e) => e.id === targetEntry.id);
		const moved = { ...dragged, zone: targetZone };
		if (idx >= 0) {
			list.splice(idx, 0, moved);
		} else {
			list.push(moved);
		}
		void commitOrder(b, a);
	}

	function handleDropOnZoneEnd(targetZone: 'before' | 'after') {
		if (draggingId === null) return;
		const dragged = entries.find((e) => e.id === draggingId);
		draggingId = null;
		dropZoneHighlight = null;
		if (!dragged) return;

		const b = beforeEntries.filter((e) => e.id !== dragged.id);
		const a = afterEntries.filter((e) => e.id !== dragged.id);
		const moved = { ...dragged, zone: targetZone };
		if (targetZone === 'before') b.push(moved);
		else a.push(moved);
		void commitOrder(b, a);
	}

	function moveStep(entry: PresetEntry, zone: 'before' | 'after', delta: -1 | 1) {
		const b = [...beforeEntries];
		const a = [...afterEntries];
		const list = zone === 'before' ? b : a;
		const idx = list.findIndex((e) => e.id === entry.id);
		const nextIdx = idx + delta;
		if (idx < 0 || nextIdx < 0 || nextIdx >= list.length) return;
		const [item] = list.splice(idx, 1);
		list.splice(nextIdx, 0, item);
		void commitOrder(b, a);
	}

	function switchZone(entry: PresetEntry) {
		const b = beforeEntries.filter((e) => e.id !== entry.id);
		const a = afterEntries.filter((e) => e.id !== entry.id);
		if (entry.zone === 'after') {
			b.push({ ...entry, zone: 'before' });
		} else {
			a.unshift({ ...entry, zone: 'after' });
		}
		void commitOrder(b, a);
	}
</script>

<div class="entries-wrap">
	<div class="entries-top">
		<span class="muted hint">{t('presets.dragHint')}</span>
	</div>

	{#each [{ zone: 'before' as const, label: t('presets.zoneBefore'), list: beforeEntries }, { zone: 'after' as const, label: t('presets.zoneAfter'), list: afterEntries }] as group (group.zone)}
		<div
			class="zone-block"
			class:drop-active={dropZoneHighlight === group.zone}
			role="list"
			ondragover={(e) => {
				e.preventDefault();
				dropZoneHighlight = group.zone;
			}}
			ondragleave={() => {
				if (dropZoneHighlight === group.zone) dropZoneHighlight = null;
			}}
			ondrop={(e) => {
				e.preventDefault();
				handleDropOnZoneEnd(group.zone);
			}}
		>
			<div class="zone-head">
				<div class="zone-label">{group.label}</div>
				<button type="button" class="new-entry-btn" onclick={() => openCreateEditor(group.zone)}>
					<Icon name="plus" size={13} />
					<span>{t('presets.newEntry')}</span>
				</button>
			</div>
			{#each group.list as entry, idx (entry.id)}
				<div
					class="entry-wrap"
					role="listitem"
					draggable="true"
					ondragstart={(e) => {
						draggingId = entry.id;
						e.dataTransfer?.setData('text/plain', String(entry.id));
					}}
					ondragend={() => {
						draggingId = null;
						dropZoneHighlight = null;
					}}
					ondragover={(e) => {
						e.preventDefault();
						dropZoneHighlight = group.zone;
					}}
					ondrop={(e) => {
						e.preventDefault();
						e.stopPropagation();
						handleDropOnItem(entry, group.zone);
					}}
				>
					<div class="entry-row" class:disabled={!entry.enabled}>
						<span class="drag-handle" aria-hidden="true">
							<Icon name="drag" size={14} />
						</span>

						<button
							type="button"
							class="entry-name-btn"
							disabled={entry.marker}
							onclick={() => openEntryEditor(entry)}
						>
							<span class="entry-name">
								{entry.marker ? `‹${entry.name}›` : entry.name}
							</span>
						</button>

						{#if entry.marker}
							<span class="badge">{t('presets.markerBadge')}</span>
						{:else}
							<span class="badge" class:tail={group.zone === 'after'}>
								{group.zone === 'after'
									? t('presets.zoneAfterShort')
									: t('presets.zoneBeforeShort')}
							</span>
						{/if}

						<div class="mobile-moves">
							<button
								type="button"
								class="mini-btn"
								disabled={idx === 0}
								title={t('presets.moveUp')}
								onclick={() => moveStep(entry, group.zone, -1)}
							>
								<Icon name="chevron-up" size={13} />
							</button>
							<button
								type="button"
								class="mini-btn"
								disabled={idx === group.list.length - 1}
								title={t('presets.moveDown')}
								onclick={() => moveStep(entry, group.zone, 1)}
							>
								<Icon name="chevron-down" size={13} />
							</button>
							<button
								type="button"
								class="mini-btn"
								title={t('presets.switchZone')}
								onclick={() => switchZone(entry)}
							>
								{t('presets.switchZone')}
							</button>
						</div>

						<Toggle checked={entry.enabled} onchange={() => toggleEnabled(entry)} />
					</div>
				</div>
			{/each}
		</div>
	{/each}

	<PresetEntryEditor
		open={editorOpen}
		{presetId}
		entry={editingEntry}
		zone={editorZone}
		onsaved={handleEntrySaved}
		ondeleted={handleEntryDeleted}
		onclose={() => (editorOpen = false)}
	/>
</div>

<style>
	.entries-wrap {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.entries-top {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		flex-wrap: wrap;
	}

	.hint {
		font-size: 12px;
	}

	.zone-block {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 4px 10px;
		min-height: 52px;
	}

	.zone-block.drop-active {
		border-color: var(--accent);
	}

	.zone-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.zone-label {
		font-size: 11.5px;
		color: var(--muted);
		padding: 6px 0 4px;
		letter-spacing: 0.04em;
	}

	.new-entry-btn {
		padding: 2px 6px;
		font-size: 11px;
	}

	.entry-wrap {
		border-top: 1px solid var(--line);
	}

	.entry-row {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 7px 0;
	}

	.entry-row.disabled .entry-name {
		color: var(--muted);
		text-decoration: line-through;
	}

	.drag-handle {
		color: var(--muted);
		cursor: grab;
		display: inline-flex;
		flex-shrink: 0;
	}

	.entry-name-btn {
		flex: 1;
		min-width: 0;
		border: none;
		padding: 2px 4px;
		justify-content: flex-start;
		text-align: left;
		background: transparent;
	}

	.entry-name-btn:disabled {
		opacity: 1;
		cursor: default;
	}

	.entry-name-btn:hover:not(:disabled) {
		background: transparent;
		color: var(--accent);
	}

	.entry-name {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.badge.tail {
		color: var(--accent);
		border-color: var(--accent);
	}

	.mobile-moves {
		display: none;
		gap: 4px;
		flex-shrink: 0;
	}

	.mini-btn {
		padding: 2px 6px;
		font-size: 11px;
	}

	@media (max-width: 767px) {
		.drag-handle {
			display: none;
		}

		.mobile-moves {
			display: inline-flex;
		}
	}
</style>
