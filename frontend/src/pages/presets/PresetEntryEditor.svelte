<script lang="ts">
	import EditorModal from '../../components/EditorModal.svelte';
	import Field from '../../components/Field.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { PresetEntry } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		presetId: number;
		entry: PresetEntry | null;
		zone: 'before' | 'after';
		onsaved: (entry: PresetEntry) => void;
		ondeleted?: (id: number) => void;
		onclose: () => void;
	}

	let { open, presetId, entry, zone, onsaved, ondeleted, onclose }: Props = $props();

	let name = $state('');
	let content = $state('');
	let saving = $state(false);
	let dirty = $derived(name !== (entry?.name ?? '') || content !== (entry?.content ?? ''));

	$effect(() => {
		if (!open) return;
		name = entry?.name ?? '';
		content = entry?.content ?? '';
	});

	async function save() {
		if (saving) return;
		const trimmedName = name.trim();
		if (!trimmedName) {
			toast('error', t('presets.entryNameRequired'));
			return;
		}
		saving = true;
		try {
			const saved = entry
				? await api.patchPresetEntry(entry.id, { name: trimmedName, content })
				: await api.createPresetEntry(presetId, {
						name: trimmedName,
						content,
						zone,
						original_role: 'system'
					});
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
			await api.deletePresetEntry(entry.id);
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
	title={entry ? entry.name || t('common.edit') : t('presets.newEntry')}
	{dirty}
	{saving}
	onsave={save}
	{onclose}
>
	{#snippet fields()}
		<Field label={t('presets.entryName')}>
			<input type="text" bind:value={name} required />
		</Field>
	{/snippet}
	<textarea class="editor-fill" bind:value={content} aria-label={t('presets.entryContent')}
	></textarea>
	{#snippet extraFooter()}
		{#if entry}
			<button type="button" class="danger" disabled={saving} onclick={remove}>
				{t('common.delete')}
			</button>
		{/if}
	{/snippet}
</EditorModal>
