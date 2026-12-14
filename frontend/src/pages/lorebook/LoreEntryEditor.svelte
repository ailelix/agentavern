<script lang="ts">
	import EditorModal from '../../components/EditorModal.svelte';
	import Field from '../../components/Field.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { LoreEntry } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		lorebookId: number;
		entry: LoreEntry | null;
		onsaved: (entry: LoreEntry) => void;
		ondeleted?: (id: number) => void;
		onclose: () => void;
	}

	let { open, lorebookId, entry, onsaved, ondeleted, onclose }: Props = $props();

	let title = $state('');
	let zone = $state<'prefix' | 'tail' | 'search'>('search');
	let keys = $state('');
	let secondaryKeys = $state('');
	let order = $state(0);
	let constant = $state(false);
	let content = $state('');
	let saving = $state(false);

	let dirty = $derived(
		title !== (entry?.title ?? '') ||
			zone !== (entry?.zone ?? 'search') ||
			keys !== (entry?.keys ?? []).join(', ') ||
			secondaryKeys !== (entry?.secondary_keys ?? []).join(', ') ||
			order !== (entry?.order ?? 0) ||
			constant !== (entry?.constant ?? false) ||
			content !== (entry?.content ?? '')
	);

	$effect(() => {
		if (!open) return;
		const current = entry;
		title = current?.title ?? '';
		zone = current?.zone ?? 'search';
		keys = (current?.keys ?? []).join(', ');
		secondaryKeys = (current?.secondary_keys ?? []).join(', ');
		order = current?.order ?? 0;
		constant = current?.constant ?? false;
		content = current?.content ?? '';
	});

	function parseKeys(raw: string): string[] {
		return raw
			.split(/[,，]/)
			.map((key) => key.trim())
			.filter(Boolean);
	}

	async function save() {
		if (saving) return;
		saving = true;
		try {
			const data = {
				title: entry ? title : title.trim(),
				content,
				keys: parseKeys(keys),
				secondary_keys: parseKeys(secondaryKeys),
				constant,
				zone,
				order: Number(order) || 0
			};
			const saved = entry
				? await api.patchLoreEntry(entry.id, data)
				: await api.createLoreEntry(lorebookId, data);
			onsaved(saved);
			toast('ok', t('common.saved'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function remove() {
		if (!entry || saving || !window.confirm(t('common.confirmDelete'))) return;
		saving = true;
		try {
			await api.deleteLoreEntry(entry.id);
			ondeleted?.(entry.id);
			toast('ok', t('common.deleted'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}
</script>

<EditorModal
	{open}
	title={entry ? entry.title || t('lorebook.unnamedEntry') : t('lorebook.newEntry')}
	{dirty}
	{saving}
	onsave={save}
	{onclose}
>
	{#snippet fields()}
		<div class="fields-grid">
			<Field label={t('lorebook.fieldTitle')}>
				<input type="text" bind:value={title} />
			</Field>
			<Field label={t('lorebook.fieldZone')}>
				<select bind:value={zone}>
					<option value="prefix">{t('lorebook.zonePrefix')}</option>
					<option value="tail">{t('lorebook.zoneTail')}</option>
					<option value="search">{t('lorebook.zoneSearch')}</option>
				</select>
			</Field>
			<Field label={t('lorebook.fieldKeys')}>
				<input type="text" bind:value={keys} />
			</Field>
			<Field label={t('lorebook.fieldSecondaryKeys')}>
				<input type="text" bind:value={secondaryKeys} />
			</Field>
			<Field label={t('lorebook.fieldOrder')}>
				<input type="number" bind:value={order} />
			</Field>
			<div class="const-wrap">
				<label class="inline-toggle">
					<Toggle checked={constant} onchange={(value) => (constant = value)} />
					<span>{t('lorebook.fieldConstant')}</span>
				</label>
			</div>
		</div>
	{/snippet}
	<textarea class="editor-fill" bind:value={content} aria-label={t('lorebook.fieldContent')}
	></textarea>
	{#snippet extraFooter()}
		{#if entry}
			<button type="button" class="danger" disabled={saving} onclick={remove}>
				{t('lorebook.deleteEntry')}
			</button>
		{/if}
	{/snippet}
</EditorModal>

<style>
	.fields-grid {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		column-gap: 12px;
	}

	.const-wrap {
		display: flex;
		align-items: center;
		padding-top: 18px;
	}

	.inline-toggle {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		font-size: 13px;
		cursor: pointer;
	}

	@media (max-width: 767px) {
		.fields-grid {
			grid-template-columns: 1fr;
		}

		.const-wrap {
			padding-top: 0;
			padding-bottom: 12px;
		}
	}
</style>
