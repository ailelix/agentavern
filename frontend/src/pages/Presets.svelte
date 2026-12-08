<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Icon from '../components/Icon.svelte';
	import ImportReportView from '../components/ImportReport.svelte';
	import Modal from '../components/Modal.svelte';
	import RegexList from '../components/RegexList.svelte';
	import Tabs from '../components/Tabs.svelte';
	import EntryList from './presets/EntryList.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { ImportResult, PresetEntry, PresetItem, RegexScript } from '../lib/types.ts';
	import { toast } from '../stores/toast.svelte.ts';

	let presets = $state<PresetItem[]>([]);
	let selectedId = $state<number | null>(null);
	let entries = $state<PresetEntry[]>([]);
	let regexScripts = $state<RegexScript[]>([]);
	let activeTab = $state<'entries' | 'regex'>('entries');
	let loading = $state(true);
	let loadingDetail = $state(false);

	let mobileListCollapsed = $state(false);
	let deleteConfirmOpen = $state(false);
	let fileInput: HTMLInputElement | undefined = $state();
	let importResult = $state<ImportResult | null>(null);
	let reportOpen = $state(false);

	let selectedPreset = $derived(presets.find((p) => p.id === selectedId) ?? null);

	async function loadPresets(keepId?: number | null) {
		loading = true;
		try {
			const list = await api.listPresets();
			presets = list;
			const target =
				(keepId && list.some((p) => p.id === keepId) ? keepId : null) ??
				(selectedId && list.some((p) => p.id === selectedId) ? selectedId : null) ??
				list[0]?.id ??
				null;
			if (target !== null) {
				await selectPreset(target, false);
			}
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	async function selectPreset(id: number, collapseMobile = true) {
		selectedId = id;
		if (collapseMobile) mobileListCollapsed = true;
		loadingDetail = true;
		try {
			const [entList, rxList] = await Promise.all([
				api.listPresetEntries(id),
				api.listRegex('preset', id)
			]);
			entries = entList;
			regexScripts = rxList;
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loadingDetail = false;
		}
	}

	onMount(() => {
		void loadPresets();
	});

	async function handleImport(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		try {
			const res = await api.importFile(file);
			importResult = res;
			reportOpen = true;
			await loadPresets(res.kind === 'preset' ? res.id : selectedId);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('home.importFailed'));
		}
	}

	async function copySelected() {
		if (!selectedPreset) return;
		try {
			const cp = await api.copyPreset(selectedPreset.id);
			await loadPresets(cp.id);
			toast('ok', t('common.copied'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function resetSelected() {
		if (!selectedPreset) return;
		try {
			await api.resetPreset(selectedPreset.id);
			await selectPreset(selectedPreset.id, false);
			toast('ok', t('presets.resetSuccess'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function confirmDelete() {
		if (!selectedPreset || selectedPreset.builtin) return;
		try {
			await api.deletePreset(selectedPreset.id);
			deleteConfirmOpen = false;
			selectedId = null;
			entries = [];
			regexScripts = [];
			mobileListCollapsed = false;
			await loadPresets();
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

<div class="presets-layout">
	<aside class="sidebar" class:collapsed={mobileListCollapsed && selectedPreset !== null}>
		<div class="side-head">
			<h2>{t('presets.title')}</h2>
			<button type="button" onclick={() => fileInput?.click()}>
				<Icon name="import" size={14} />
				<span>{t('home.import')}</span>
			</button>
			<input
				bind:this={fileInput}
				type="file"
				accept=".json"
				hidden
				onchange={handleImport}
			/>
		</div>

		{#if loading && presets.length === 0}
			<p class="muted">{t('common.loading')}</p>
		{:else if presets.length === 0}
			<EmptyState title={t('presets.empty')} description={t('presets.emptyDesc')} />
		{:else}
			<div class="preset-list">
				{#each presets as p (p.id)}
					<button
						type="button"
						class="preset-row"
						class:active={p.id === selectedId}
						onclick={() => selectPreset(p.id)}
					>
						<div class="preset-title">
							<span class="preset-name">{p.name}</span>
							{#if p.builtin}
								<span class="badge">{t('presets.builtin')}</span>
							{/if}
						</div>
						<div class="preset-sub muted">
							{p.profile_count > 0
								? t('presets.usedByProfiles', { count: p.profile_count })
								: t('presets.unused')}
						</div>
					</button>
				{/each}
			</div>
		{/if}
	</aside>

	<section class="detail">
		{#if selectedPreset}
			<header class="detail-head">
				<div class="detail-title">
					{#if mobileListCollapsed}
						<button
							type="button"
							class="mobile-switch"
							onclick={() => (mobileListCollapsed = false)}
						>
							{t('presets.switchPreset')}
						</button>
					{/if}
					<h1>{selectedPreset.name}</h1>
				</div>
				<div class="detail-actions">
					<button type="button" onclick={copySelected}>
						<Icon name="copy" size={14} />
						<span>{t('presets.copy')}</span>
					</button>
					{#if selectedPreset.kind === 'background'}
						<button type="button" onclick={resetSelected}>{t('presets.resetDefault')}</button>
					{/if}
					{#if !selectedPreset.builtin}
						<button type="button" class="danger" onclick={() => (deleteConfirmOpen = true)}>
							<Icon name="delete" size={14} />
							<span>{t('common.delete')}</span>
						</button>
					{/if}
				</div>
			</header>

			<Tabs
				items={[
					{ id: 'entries', label: t('presets.tabEntries'), count: entries.length },
					{ id: 'regex', label: t('presets.tabRegex'), count: regexScripts.length }
				]}
				active={activeTab}
				onchange={(id) => (activeTab = id === 'regex' ? 'regex' : 'entries')}
			/>

			<div class="detail-body">
				{#if loadingDetail}
					<p class="muted">{t('common.loading')}</p>
				{:else if activeTab === 'entries'}
					<EntryList
						presetId={selectedPreset.id}
						{entries}
						onchange={(next) => (entries = next)}
					/>
				{:else}
					<RegexList
						scope="preset"
						ownerId={selectedPreset.id}
						scripts={regexScripts}
						onchange={(next) => (regexScripts = next)}
					/>
				{/if}
			</div>
		{/if}
	</section>
</div>

<Modal
	open={deleteConfirmOpen && selectedPreset !== null}
	title={t('common.delete')}
	onclose={() => (deleteConfirmOpen = false)}
>
	{#if selectedPreset}
		<p>{t('presets.deleteConfirm', { name: selectedPreset.name })}</p>
	{/if}
	{#snippet footer()}
		<button type="button" onclick={() => (deleteConfirmOpen = false)}>{t('common.cancel')}</button>
		<button type="button" class="danger" onclick={confirmDelete}>{t('common.confirmDelete')}</button>
	{/snippet}
</Modal>

<Modal
	open={reportOpen && importResult !== null}
	title={t('home.importReportTitle')}
	onclose={() => (reportOpen = false)}
>
	{#if importResult}
		<ImportReportView report={importResult.report} />
	{/if}
	{#snippet footer()}
		<button type="button" onclick={() => (reportOpen = false)}>{t('common.close')}</button>
	{/snippet}
</Modal>

<style>
	.presets-layout {
		max-width: 1120px;
		margin: 0 auto;
		display: flex;
		gap: 20px;
		align-items: flex-start;
	}

	.sidebar {
		width: 240px;
		flex-shrink: 0;
		border-right: 1px solid var(--line);
		padding-right: 14px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.side-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.side-head h2 {
		margin: 0;
		font-size: 16px;
	}

	.preset-list {
		border-top: 1px solid var(--line);
	}

	.preset-row {
		width: 100%;
		border: none;
		border-bottom: 1px solid var(--line);
		border-left: 2px solid transparent;
		border-radius: 0;
		padding: 9px 8px;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 2px;
		text-align: left;
		background: transparent;
	}

	.preset-row.active {
		background: var(--surface);
		border-left-color: var(--accent);
	}

	.preset-title {
		display: flex;
		align-items: center;
		gap: 6px;
		width: 100%;
	}

	.preset-name {
		font-weight: 600;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.preset-sub {
		font-size: 12px;
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.detail {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.detail-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		flex-wrap: wrap;
	}

	.detail-title {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}

	.detail-title h1 {
		margin: 0;
		font-size: 18px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.detail-actions {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}

	.mobile-switch {
		display: none;
	}

	@media (max-width: 767px) {
		.presets-layout {
			flex-direction: column;
		}

		.sidebar {
			width: 100%;
			border-right: none;
			border-bottom: 1px solid var(--line);
			padding-right: 0;
			padding-bottom: 12px;
		}

		.sidebar.collapsed {
			display: none;
		}

		.mobile-switch {
			display: inline-flex;
		}

		.detail {
			width: 100%;
		}
	}
</style>
