<script lang="ts">
	import { untrack } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Icon from '../components/Icon.svelte';
	import Modal from '../components/Modal.svelte';
	import Toggle from '../components/Toggle.svelte';
	import NotFound from './NotFound.svelte';
	import LoreEntryEditor from './lorebook/LoreEntryEditor.svelte';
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

	let entryEditorOpen = $state(false);
	let editingEntry = $state<LoreEntry | null>(null);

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
		entryEditorOpen = false;
		editingEntry = null;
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

	function openEntryEditor(entry: LoreEntry | null) {
		editingEntry = entry;
		entryEditorOpen = true;
	}

	async function toggleEnabled(entry: LoreEntry) {
		try {
			const updated = await api.patchLoreEntry(entry.id, { enabled: !entry.enabled });
			entries = entries.map((item) => (item.id === entry.id ? updated : item));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function handleEntrySaved(saved: LoreEntry) {
		entries = entries.some((item) => item.id === saved.id)
			? entries.map((item) => (item.id === saved.id ? saved : item))
			: [saved, ...entries];
	}

	function handleEntryDeleted(entryId: number) {
		entries = entries.filter((item) => item.id !== entryId);
	}
	function mvuRoleLabel(role: LoreEntry['mvu_role']): string {
		if (role === 'initvar') return t('lorebook.mvuInitVar');
		if (role === 'output_format') return t('lorebook.mvuOutputFormat');
		if (role === 'rule') return t('lorebook.mvuRule');
		return '';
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
				<button type="button" class="primary" onclick={() => openEntryEditor(null)}>
					<Icon name="plus" size={14} />
					<span>{t('lorebook.newEntry')}</span>
				</button>
				<button type="button" class="danger" onclick={() => (deleteConfirmOpen = true)}>
					<Icon name="delete" size={14} />
					<span>{t('common.delete')}</span>
				</button>
			</div>
		</header>

		{#if entries.length === 0}
			<EmptyState title={t('lorebook.emptyEntries')} />
		{:else}
			<div class="entry-list">
				{#each entries as entry (entry.id)}
					<div class="entry-wrap">
						<div class="entry-row">
							<button type="button" class="entry-toggle" onclick={() => openEntryEditor(entry)}>
								<span class="entry-title">{entry.title || t('lorebook.unnamedEntry')}</span>
								<span class="entry-keys muted">{(entry.keys ?? []).join(', ')}</span>
								{#if entry.mvu_role}
									<span class="mvu-badge">{mvuRoleLabel(entry.mvu_role)}</span>
								{/if}
								<span class="zone-badge">{entry.zone}</span>
							</button>
							<Toggle checked={entry.enabled} onchange={() => toggleEnabled(entry)} />
						</div>
					</div>
				{/each}
			</div>
		{/if}
	</div>

	<LoreEntryEditor
		open={entryEditorOpen}
		lorebookId={lorebook.id}
		entry={editingEntry}
		onsaved={handleEntrySaved}
		ondeleted={handleEntryDeleted}
		onclose={() => (entryEditorOpen = false)}
	/>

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
		background: var(--surface);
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

	.zone-badge,
	.mvu-badge {
		font-size: 11px;
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.mvu-badge {
		border-style: dashed;
	}
</style>
