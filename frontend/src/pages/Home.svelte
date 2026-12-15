<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Icon from '../components/Icon.svelte';
	import ImportReportView, { type ZodStatus } from '../components/ImportReport.svelte';
	import Modal from '../components/Modal.svelte';
	import Tabs from '../components/Tabs.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { CharacterListItem, ImportResult, LorebookItem } from '../lib/types.ts';
	import { extractAndSaveZodSchema } from '../lib/zodExtract.ts';
	import { navigate } from '../router.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	let activeTab = $state<'cards' | 'lorebooks'>('cards');
	let searchQuery = $state('');
	let selectedTag = $state('');

	let characters = $state<CharacterListItem[]>([]);
	let lorebooks = $state<LorebookItem[]>([]);
	let loading = $state(true);

	let fileInput: HTMLInputElement | undefined = $state();
	let dragDepth = $state(0);
	let importing = $state(false);

	let reportModalOpen = $state(false);
	let activeImport = $state<ImportResult | null>(null);
	let activeImportHasScripts = $state(false);
	let activeZodStatus = $state<ZodStatus | null>(null);

	let creatingLorebook = $state(false);
	let newLorebookName = $state('');

	const tabItems = $derived([
		{ id: 'cards', label: t('home.tabCards'), count: characters.length },
		{ id: 'lorebooks', label: t('home.tabLorebooks'), count: lorebooks.length }
	]);

	const allTags = $derived.by(() => {
		const set = new Set<string>();
		for (const ch of characters) {
			for (const tag of ch.tags ?? []) {
				const trimmed = tag.trim();
				if (trimmed) set.add(trimmed);
			}
		}
		return Array.from(set);
	});

	const filteredCharacters = $derived.by(() => {
		const q = searchQuery.trim().toLowerCase();
		return characters.filter((ch) => {
			if (selectedTag && !(ch.tags ?? []).includes(selectedTag)) return false;
			if (q && !ch.name.toLowerCase().includes(q)) return false;
			return true;
		});
	});

	const filteredLorebooks = $derived.by(() => {
		const q = searchQuery.trim().toLowerCase();
		if (!q) return lorebooks;
		return lorebooks.filter((lb) => lb.name.toLowerCase().includes(q));
	});

	async function loadAll() {
		loading = true;
		try {
			const [chars, books] = await Promise.all([api.listCharacters(), api.listLorebooks()]);
			characters = chars;
			lorebooks = books;
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	async function processFiles(fileList: FileList | null) {
		if (!fileList || fileList.length === 0) return;
		const files = Array.from(fileList);
		importing = true;
		try {
			for (const file of files) {
				try {
					const res = await api.importFile(file);
					activeImport = res;
					activeImportHasScripts =
						(res.report.mvu?.zod_scripts?.length ?? 0) > 0 ||
						(res.report.mvu?.bundle_scripts?.length ?? 0) > 0;
					activeZodStatus = null;
					reportModalOpen = true;

					if (res.kind === 'card') {
						try {
							const scripts = await api.listCharacterScripts(res.id);
							if (scripts.length > 0) {
								activeImportHasScripts = true;
							}
						} catch {
							// ignore script check error
						}
						if ((res.report.mvu?.zod_scripts?.length ?? 0) > 0) {
							activeZodStatus = { state: 'parsing' };
							const zodRes = await extractAndSaveZodSchema(res.id);
							activeZodStatus = zodRes.ok
								? { state: 'ok', fieldCount: zodRes.fieldCount ?? 0 }
								: { state: 'error', error: zodRes.error || t('home.importFailed') };
						}
					}

					if (res.kind === 'lorebook') {
						activeTab = 'lorebooks';
					}
					await loadAll();
				} catch (err) {
					toast('error', err instanceof ApiError ? err.message : t('home.importFailed'));
				}
			}
		} finally {
			importing = false;
		}
	}

	function onFileChange(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		void processFiles(input.files);
		input.value = '';
	}

	function onWindowDragEnter(e: DragEvent) {
		if (!e.dataTransfer?.types?.includes('Files')) return;
		e.preventDefault();
		dragDepth += 1;
	}

	function onWindowDragOver(e: DragEvent) {
		if (!e.dataTransfer?.types?.includes('Files')) return;
		e.preventDefault();
	}

	function onWindowDragLeave(e: DragEvent) {
		if (!e.dataTransfer?.types?.includes('Files')) return;
		dragDepth = Math.max(0, dragDepth - 1);
	}

	function onWindowDrop(e: DragEvent) {
		if (!e.dataTransfer?.files?.length) {
			dragDepth = 0;
			return;
		}
		e.preventDefault();
		dragDepth = 0;
		void processFiles(e.dataTransfer.files);
	}

	async function createLorebook(e: SubmitEvent) {
		e.preventDefault();
		const name = newLorebookName.trim();
		if (!name) return;
		try {
			const created = await api.createLorebook(name);
			newLorebookName = '';
			creatingLorebook = false;
			navigate(`/lorebooks/${created.id}`);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

<svelte:window
	ondragenter={onWindowDragEnter}
	ondragover={onWindowDragOver}
	ondragleave={onWindowDragLeave}
	ondrop={onWindowDrop}
/>

<div class="page">
	<header class="topbar">
		<div class="tabs-wrap">
			<Tabs
				items={tabItems}
				active={activeTab}
				onchange={(id) => (activeTab = id === 'lorebooks' ? 'lorebooks' : 'cards')}
			/>
		</div>
		<div class="actions">
			<div class="search-box">
				<Icon name="search" size={14} />
				<input
					type="search"
					bind:value={searchQuery}
					placeholder={t('common.search')}
					aria-label={t('common.search')}
				/>
			</div>
			{#if activeTab === 'lorebooks'}
				<button type="button" onclick={() => (creatingLorebook = !creatingLorebook)}>
					<Icon name="plus" size={15} />
					<span>{t('home.newLorebook')}</span>
				</button>
			{/if}
			<button type="button" class="primary" disabled={importing} onclick={() => fileInput?.click()}>
				<Icon name="import" size={15} />
				<span>{importing ? t('home.importing') : t('home.import')}</span>
			</button>
			<input
				bind:this={fileInput}
				type="file"
				multiple
				accept=".png,.json"
				hidden
				onchange={onFileChange}
			/>
		</div>
	</header>

	{#if activeTab === 'cards'}
		{#if allTags.length > 0}
			<div class="tags-bar">
				<button
					type="button"
					class="tag-btn"
					class:active={selectedTag === ''}
					onclick={() => (selectedTag = '')}
				>
					{t('common.all')}
				</button>
				{#each allTags as tag (tag)}
					<button
						type="button"
						class="tag-btn"
						class:active={selectedTag === tag}
						onclick={() => (selectedTag = selectedTag === tag ? '' : tag)}
					>
						{tag}
					</button>
				{/each}
			</div>
		{/if}

		{#if loading && characters.length === 0}
			<p class="muted">{t('common.loading')}</p>
		{:else if characters.length === 0}
			<EmptyState
				title={t('home.emptyCards')}
				description={t('home.emptyCardsDesc')}
				actionLabel={t('home.import')}
				onaction={() => fileInput?.click()}
			/>
		{:else if filteredCharacters.length === 0}
			<EmptyState title={t('home.emptySearch')} />
		{:else}
			<div class="card-grid">
				{#each filteredCharacters as ch (ch.id)}
					<a href={`/characters/${ch.id}`} class="card-tile">
						<div class="thumb">
							{#if ch.avatar}
								<img src={ch.avatar} alt={ch.name} loading="lazy" />
							{:else}
								<div class="thumb-fallback">{ch.name.slice(0, 1).toUpperCase()}</div>
							{/if}
						</div>
						<div class="card-name" title={ch.name}>{ch.name}</div>
						<div class="card-meta muted">{t('home.chatCount', { count: ch.chat_count })}</div>
					</a>
				{/each}
			</div>
		{/if}
	{:else}
		{#if creatingLorebook}
			<form class="inline-create" onsubmit={createLorebook}>
				<input
					type="text"
					bind:value={newLorebookName}
					placeholder={t('home.newLorebookPlaceholder')}
					required
				/>
				<button type="submit" class="primary">{t('common.create')}</button>
				<button type="button" onclick={() => (creatingLorebook = false)}>
					{t('common.cancel')}
				</button>
			</form>
		{/if}

		{#if loading && lorebooks.length === 0}
			<p class="muted">{t('common.loading')}</p>
		{:else if lorebooks.length === 0}
			<EmptyState
				title={t('home.emptyLorebooks')}
				description={t('home.emptyLorebooksDesc')}
				actionLabel={t('home.import')}
				onaction={() => fileInput?.click()}
			/>
		{:else if filteredLorebooks.length === 0}
			<EmptyState title={t('home.emptySearch')} />
		{:else}
			<div class="lore-list">
				{#each filteredLorebooks as lb (lb.id)}
					<a href={`/lorebooks/${lb.id}`} class="lore-row">
						<span class="lore-name">{lb.name}</span>
						<span class="lore-stat muted">{t('home.entryCount', { count: lb.entry_count })}</span>
						<span class="lore-stat muted">
							{t('lorebook.usedByChats', { count: lb.chat_count })}
						</span>
					</a>
				{/each}
			</div>
		{/if}
	{/if}
</div>

{#if dragDepth > 0}
	<div class="drop-overlay" aria-hidden="true">
		<div class="drop-box">{t('home.dropHint')}</div>
	</div>
{/if}

<Modal
	open={reportModalOpen && activeImport !== null}
	title={t('home.importReportTitle')}
	onclose={() => (reportModalOpen = false)}
>
	{#if activeImport}
		<ImportReportView
			report={activeImport.report}
			hasScripts={activeImportHasScripts}
			zodStatus={activeZodStatus}
		/>
	{/if}
	{#snippet footer()}
		{#if activeImport?.kind === 'card'}
			<button
				type="button"
				class="primary"
				onclick={() => {
					const id = activeImport?.id;
					reportModalOpen = false;
					if (id) navigate(`/characters/${id}`);
				}}
			>
				{t('home.openCharacter')}
			</button>
		{/if}
		<button type="button" onclick={() => (reportModalOpen = false)}>{t('common.close')}</button>
	{/snippet}
</Modal>

<style>
	.page {
		max-width: 1120px;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}

	.topbar {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.tabs-wrap {
		min-width: 0;
	}

	.actions {
		display: flex;
		align-items: center;
		gap: 8px;
		margin-left: auto;
		flex-wrap: wrap;
	}

	.search-box {
		display: flex;
		align-items: center;
		gap: 6px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 0 8px;
		color: var(--muted);
		width: 190px;
	}

	.search-box input {
		border: none;
		background: transparent;
		padding: 5px 0;
		color: var(--text);
	}

	.tags-bar {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.tag-btn {
		padding: 2px 8px;
		font-size: 12px;
		color: var(--muted);
		border-color: var(--line);
	}

	.tag-btn.active {
		color: var(--accent);
		border-color: var(--accent);
		background: var(--accent-soft);
	}

	.card-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(140px, 1fr));
		gap: 14px;
	}

	.card-tile {
		display: flex;
		flex-direction: column;
		gap: 5px;
		min-width: 0;
		transform-origin: center;
	}

	@media (hover: hover) and (pointer: fine) and (prefers-reduced-motion: no-preference) {
		.card-tile {
			transition: transform 160ms cubic-bezier(0.2, 0, 0, 1);
		}

		.card-tile:hover {
			transform: scale(1.02);
		}
	}

	.thumb {
		aspect-ratio: 2 / 3;
		background: var(--surface-2);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		overflow: hidden;
		display: flex;
		align-items: center;
		justify-content: center;
	}

	.card-tile:hover .thumb {
		border-color: var(--accent);
	}

	.thumb img {
		width: 100%;
		height: 100%;
		object-fit: cover;
		display: block;
	}

	.thumb-fallback {
		font-size: 28px;
		font-weight: 600;
		color: var(--muted);
	}

	.card-name {
		font-weight: 500;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}

	.card-meta {
		font-size: 12px;
	}

	.inline-create {
		display: flex;
		gap: 8px;
		align-items: center;
		max-width: 460px;
	}

	.lore-list {
		display: flex;
		flex-direction: column;
		border-top: 1px solid var(--line);
	}

	.lore-row {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 10px 4px;
		border-bottom: 1px solid var(--line);
	}

	.lore-row:hover {
		background: var(--surface);
	}

	.lore-name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.lore-stat {
		font-size: 12.5px;
		flex-shrink: 0;
	}

	.drop-overlay {
		position: fixed;
		inset: 0;
		background: rgba(18, 20, 28, 0.8);
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 24px;
		z-index: 90;
		pointer-events: none;
	}

	.drop-box {
		border: 2px dashed var(--accent);
		background: var(--surface);
		color: var(--text);
		border-radius: var(--radius);
		padding: 28px 36px;
		font-size: 15px;
		font-weight: 500;
	}

	@media (max-width: 767px) {
		.search-box {
			width: 140px;
		}
	}
</style>
