<script lang="ts">
	import Field from '../../components/Field.svelte';
	import Icon from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { CharacterDetail, LorebookItem } from '../../lib/types.ts';
	import { navigate } from '../../router.svelte.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		character: CharacterDetail;
		lorebooks: LorebookItem[];
		onupdate: (next: CharacterDetail) => void;
		onlorebookCreated: (lb: LorebookItem) => void;
	}

	let { character, lorebooks, onupdate, onlorebookCreated }: Props = $props();

	let selectedId = $state<string>('');
	let creating = $state(false);
	let newName = $state('');
	let saving = $state(false);

	$effect(() => {
		selectedId = character.lorebook_id ? String(character.lorebook_id) : '';
	});

	let currentBook = $derived(
		character.lorebook_id ? lorebooks.find((b) => b.id === character.lorebook_id) ?? null : null
	);

	async function changeLorebook(value: string) {
		saving = true;
		try {
			const lorebookId = value ? Number(value) : null;
			const updated = await api.patchCharacter(character.id, { lorebook_id: lorebookId });
			onupdate(updated);
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function createAndBind(e: SubmitEvent) {
		e.preventDefault();
		const trimmed = newName.trim();
		if (!trimmed) return;
		saving = true;
		try {
			const lb = await api.createLorebook(trimmed);
			onlorebookCreated(lb);
			const updated = await api.patchCharacter(character.id, { lorebook_id: lb.id });
			onupdate(updated);
			newName = '';
			creating = false;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}
</script>

<div class="lore-tab">
	<Field label={t('char.boundLorebook')} hint={t('char.lorebookNote')}>
		<div class="select-row">
			<select
				value={selectedId}
				disabled={saving}
				onchange={(e) => void changeLorebook((e.currentTarget as HTMLSelectElement).value)}
			>
				<option value="">{t('char.noLorebook')}</option>
				{#each lorebooks as lb (lb.id)}
					<option value={String(lb.id)}>
						{lb.name} ({t('home.entryCount', { count: lb.entry_count })})
					</option>
				{/each}
			</select>
			{#if currentBook}
				<button type="button" onclick={() => navigate(`/lorebooks/${currentBook.id}`)}>
					{t('char.editLorebook')}
				</button>
			{/if}
			<button type="button" onclick={() => (creating = !creating)}>
				<Icon name="plus" size={14} />
				<span>{t('home.newLorebook')}</span>
			</button>
		</div>
	</Field>

	{#if creating}
		<form class="create-box" onsubmit={createAndBind}>
			<input
				type="text"
				bind:value={newName}
				placeholder={t('char.createLorebookPlaceholder')}
				required
			/>
			<button type="submit" class="primary" disabled={saving}>{t('common.create')}</button>
			<button type="button" onclick={() => (creating = false)}>{t('common.cancel')}</button>
		</form>
	{/if}
</div>

<style>
	.lore-tab {
		display: flex;
		flex-direction: column;
		gap: 12px;
		max-width: 680px;
	}

	.select-row {
		display: flex;
		gap: 8px;
		align-items: center;
		flex-wrap: wrap;
	}

	.select-row select {
		flex: 1;
		min-width: 180px;
	}

	.create-box {
		display: flex;
		gap: 8px;
		align-items: center;
	}
</style>
