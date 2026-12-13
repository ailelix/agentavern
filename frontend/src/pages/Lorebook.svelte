<script lang="ts">
	import { untrack } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Field from '../components/Field.svelte';
	import Icon from '../components/Icon.svelte';
	import Modal from '../components/Modal.svelte';
	import Toggle from '../components/Toggle.svelte';
	import NotFound from './NotFound.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { LorebookItem, LoreEntry } from '../lib/types.ts';
	import { navigate } from '../router.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	interface Props {
		id: number;
	}

	let { id }: Props = $props();

	let lorebook = $state<LorebookItem | null>(null);
	let entries = $state<LoreEntry[]>([]);
	let loading = $state(true);
	let notFound = $state(false);

	let editingTitle = $state(false);
	let titleDraft = $state('');
	let deleteConfirmOpen = $state(false);

	let expandedId = $state<number | null>(null);
	let editTitle = $state('');
	let editContent = $state('');
	let editKeys = $state('');
	let editSecondaryKeys = $state('');
	let editConstant = $state(false);
	let editZone = $state<'prefix' | 'tail' | 'search'>('search');
	let editOrder = $state(0);
	let savingEntry = $state(false);

	let creatingEntry = $state(false);
	let newTitle = $state('');
	let newContent = $state('');
	let newKeys = $state('');
	let newSecondaryKeys = $state('');
	let newConstant = $state(false);
	let newZone = $state<'prefix' | 'tail' | 'search'>('search');
	let newOrder = $state(0);

	async function load(bookId: number) {
		loading = true;
		notFound = false;
		try {
			const [books, list] = await Promise.all([api.listLorebooks(), api.listLoreEntries(bookId)]);
			const found = books.find((b) => b.id === bookId) ?? null;
			if (!found) {
				notFound = true;
				return;
			}
			lorebook = found;
			titleDraft = found.name;
			entries = list;
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				notFound = true;
			} else {
				toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
			}
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		const targetId = id;
		expandedId = null;
		creatingEntry = false;
		untrack(() => void load(targetId));
	});

	async function saveTitle() {
		if (!lorebook) return;
		const trimmed = titleDraft.trim();
		if (!trimmed) return;
		try {
			const res = await api.patchLorebook(lorebook.id, trimmed);
			lorebook = { ...lorebook, name: res.name };
			editingTitle = false;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function confirmDeleteLorebook() {
		if (!lorebook) return;
		try {
			await api.deleteLorebook(lorebook.id);
			deleteConfirmOpen = false;
			toast('ok', t('common.deleted'));
			navigate('/');
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function parseKeys(raw: string): string[] {
		return raw
			.split(/[,，]/)
			.map((s) => s.trim())
			.filter(Boolean);
	}

	function toggleExpand(entry: LoreEntry) {
		if (expandedId === entry.id) {
			expandedId = null;
			return;
		}
		expandedId = entry.id;
		editTitle = entry.title;
		editContent = entry.content;
		editKeys = (entry.keys ?? []).join(', ');
		editSecondaryKeys = (entry.secondary_keys ?? []).join(', ');
		editConstant = entry.constant;
		editZone = entry.zone;
		editOrder = entry.order;
	}

	async function toggleEnabled(entry: LoreEntry) {
		try {
			const updated = await api.patchLoreEntry(entry.id, { enabled: !entry.enabled });
			entries = entries.map((item) => (item.id === entry.id ? updated : item));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function saveEntry(entry: LoreEntry) {
		savingEntry = true;
		try {
			const updated = await api.patchLoreEntry(entry.id, {
				title: editTitle,
				content: editContent,
				keys: parseKeys(editKeys),
				secondary_keys: parseKeys(editSecondaryKeys),
				constant: editConstant,
				zone: editZone,
				order: Number(editOrder) || 0
			});
			entries = entries.map((item) => (item.id === entry.id ? updated : item));
			expandedId = null;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			savingEntry = false;
		}
	}

	async function removeEntry(entry: LoreEntry) {
		try {
			await api.deleteLoreEntry(entry.id);
			entries = entries.filter((item) => item.id !== entry.id);
			if (expandedId === entry.id) expandedId = null;
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function createEntry(e: SubmitEvent) {
		e.preventDefault();
		if (!lorebook) return;
		try {
			const created = await api.createLoreEntry(lorebook.id, {
				title: newTitle.trim(),
				content: newContent,
				keys: parseKeys(newKeys),
				secondary_keys: parseKeys(newSecondaryKeys),
				constant: newConstant,
				zone: newZone,
				order: newOrder
			});
			entries = [...entries, created];
			creatingEntry = false;
			newTitle = '';
			newContent = '';
			newKeys = '';
			newSecondaryKeys = '';
			newConstant = false;
			newZone = 'search';
			newOrder = 0;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

{#if notFound}
	<NotFound />
{:else if loading}
	<p class="muted">{t('common.loading')}</p>
{:else if lorebook}
	<div class="page">
		<header class="head">
			<div class="head-left">
				<a href="/" class="back-btn" aria-label={t('common.back')}>
					<Icon name="back" size={18} />
				</a>
				{#if editingTitle}
					<form
						class="title-form"
						onsubmit={(e) => {
							e.preventDefault();
							void saveTitle();
						}}
					>
						<input type="text" bind:value={titleDraft} required />
						<button type="submit" class="primary">{t('common.save')}</button>
						<button type="button" onclick={() => (editingTitle = false)}>
							{t('common.cancel')}
						</button>
					</form>
				{:else}
					<div class="title-block">
						<h1>{lorebook.name}</h1>
						<span class="muted usage">
							{t('lorebook.usedByChats', { count: lorebook.chat_count })}
						</span>
					</div>
				{/if}
			</div>

			<div class="head-actions">
				{#if !editingTitle}
					<button type="button" onclick={() => (editingTitle = true)}>
						<Icon name="edit" size={14} />
						<span>{t('lorebook.rename')}</span>
					</button>
				{/if}
				<button type="button" class="primary" onclick={() => (creatingEntry = !creatingEntry)}>
					<Icon name="plus" size={14} />
					<span>{t('lorebook.newEntry')}</span>
				</button>
				<button type="button" class="danger" onclick={() => (deleteConfirmOpen = true)}>
					<Icon name="delete" size={14} />
					<span>{t('common.delete')}</span>
				</button>
			</div>
		</header>

		{#if creatingEntry}
			<form class="editor-card" onsubmit={createEntry}>
				<div class="grid-two">
					<Field label={t('lorebook.fieldTitle')}>
						<input type="text" bind:value={newTitle} />
					</Field>
					<Field label={t('lorebook.fieldZone')}>
						<select bind:value={newZone}>
							<option value="prefix">{t('lorebook.zonePrefix')}</option>
							<option value="tail">{t('lorebook.zoneTail')}</option>
							<option value="search">{t('lorebook.zoneSearch')}</option>
						</select>
					</Field>
				</div>
				<div class="grid-two">
					<Field label={t('lorebook.fieldKeys')}>
						<input type="text" bind:value={newKeys} />
					</Field>
					<Field label={t('lorebook.fieldSecondaryKeys')}>
						<input type="text" bind:value={newSecondaryKeys} />
					</Field>
				</div>
				<Field label={t('lorebook.fieldOrder')}>
					<input type="number" bind:value={newOrder} />
				</Field>
				<Field label={t('lorebook.fieldContent')}>
					<textarea rows="5" bind:value={newContent}></textarea>
				</Field>
				<div class="row-end">
					<label class="inline-toggle">
						<Toggle checked={newConstant} onchange={(v) => (newConstant = v)} />
						<span>{t('lorebook.fieldConstant')}</span>
					</label>
					<div class="btn-group">
						<button type="button" onclick={() => (creatingEntry = false)}>
							{t('common.cancel')}
						</button>
						<button type="submit" class="primary">{t('common.create')}</button>
					</div>
				</div>
			</form>
		{/if}

		{#if entries.length === 0}
			<EmptyState title={t('lorebook.emptyEntries')} />
		{:else}
			<div class="entry-list">
				{#each entries as entry (entry.id)}
					<div class="entry-wrap">
						<div class="entry-row">
							<button type="button" class="entry-toggle" onclick={() => toggleExpand(entry)}>
								<span class="entry-title">{entry.title || t('lorebook.unnamedEntry')}</span>
								<span class="entry-keys muted">{(entry.keys ?? []).join(', ')}</span>
								<span class="zone-badge">{entry.zone}</span>
							</button>
							<Toggle checked={entry.enabled} onchange={() => toggleEnabled(entry)} />
						</div>

						{#if expandedId === entry.id}
							<div class="entry-editor">
								<div class="grid-two">
									<Field label={t('lorebook.fieldTitle')}>
										<input type="text" bind:value={editTitle} />
									</Field>
									<Field label={t('lorebook.fieldZone')}>
										<select bind:value={editZone}>
											<option value="prefix">{t('lorebook.zonePrefix')}</option>
											<option value="tail">{t('lorebook.zoneTail')}</option>
											<option value="search">{t('lorebook.zoneSearch')}</option>
										</select>
									</Field>
								</div>
								<div class="grid-two">
									<Field label={t('lorebook.fieldKeys')}>
										<input type="text" bind:value={editKeys} />
									</Field>
									<Field label={t('lorebook.fieldSecondaryKeys')}>
										<input type="text" bind:value={editSecondaryKeys} />
									</Field>
								</div>
								<div class="grid-two">
									<Field label={t('lorebook.fieldOrder')}>
										<input type="number" bind:value={editOrder} />
									</Field>
									<div class="const-wrap">
										<label class="inline-toggle">
											<Toggle checked={editConstant} onchange={(v) => (editConstant = v)} />
											<span>{t('lorebook.fieldConstant')}</span>
										</label>
									</div>
								</div>
								<Field label={t('lorebook.fieldContent')}>
									<textarea rows="6" bind:value={editContent}></textarea>
								</Field>
								<div class="row-end">
									<button type="button" class="danger" onclick={() => removeEntry(entry)}>
										{t('lorebook.deleteEntry')}
									</button>
									<div class="btn-group">
										<button type="button" onclick={() => (expandedId = null)}>
											{t('common.cancel')}
										</button>
										<button
											type="button"
											class="primary"
											disabled={savingEntry}
											onclick={() => saveEntry(entry)}
										>
											{savingEntry ? t('common.saving') : t('common.save')}
										</button>
									</div>
								</div>
							</div>
						{/if}
					</div>
				{/each}
			</div>
		{/if}
	</div>

	<Modal
		open={deleteConfirmOpen}
		title={t('lorebook.deleteTitle')}
		onclose={() => (deleteConfirmOpen = false)}
	>
		<p>{t('lorebook.deleteConfirm', { name: lorebook.name })}</p>
		{#snippet footer()}
			<button type="button" onclick={() => (deleteConfirmOpen = false)}>
				{t('common.cancel')}
			</button>
			<button type="button" class="danger" onclick={confirmDeleteLorebook}>
				{t('common.confirmDelete')}
			</button>
		{/snippet}
	</Modal>
{/if}

<style>
	.page {
		max-width: 960px;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}

	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
		border-bottom: 1px solid var(--line);
		padding-bottom: 12px;
	}

	.head-left {
		display: flex;
		align-items: center;
		gap: 10px;
		min-width: 0;
		flex: 1;
	}

	.back-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 30px;
		height: 30px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.back-btn:hover {
		color: var(--text);
		border-color: var(--muted);
	}

	.title-block {
		min-width: 0;
	}

	.title-block h1 {
		margin: 0;
		font-size: 18px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.usage {
		font-size: 12.5px;
	}

	.title-form {
		display: flex;
		gap: 6px;
		align-items: center;
		flex: 1;
		max-width: 420px;
	}

	.head-actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}

	.editor-card {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 14px;
	}

	.entry-list {
		border-top: 1px solid var(--line);
	}

	.entry-wrap {
		border-bottom: 1px solid var(--line);
	}

	.entry-row {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 8px 4px;
	}

	.entry-toggle {
		flex: 1;
		min-width: 0;
		border: none;
		padding: 2px 4px;
		justify-content: flex-start;
		text-align: left;
		background: transparent;
	}

	.entry-toggle:hover {
		background: transparent;
	}

	.entry-title {
		font-weight: 500;
		flex-shrink: 0;
		max-width: 45%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.entry-keys {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-size: 12.5px;
	}

	.zone-badge {
		font-size: 11px;
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.entry-editor {
		background: var(--surface);
		border-top: 1px solid var(--line);
		padding: 14px;
	}

	.grid-two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 12px;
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

	.row-end {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}

	.btn-group {
		display: flex;
		gap: 8px;
		margin-left: auto;
	}

	@media (max-width: 767px) {
		.grid-two {
			grid-template-columns: 1fr;
		}
	}
</style>
