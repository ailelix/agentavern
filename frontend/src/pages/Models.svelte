<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Icon from '../components/Icon.svelte';
	import Tabs from '../components/Tabs.svelte';
	import ProfileSheet from './models/ProfileSheet.svelte';
	import ProviderSheet from './models/ProviderSheet.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { ModelProfile, PresetItem, Provider, ProviderTestResult } from '../lib/types.ts';
	import { loadSettings, settingsStore } from '../stores/settings.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	let activeTab = $state<'profiles' | 'providers'>('profiles');
	let profiles = $state<ModelProfile[]>([]);
	let providers = $state<Provider[]>([]);
	let presets = $state<PresetItem[]>([]);
	let catalogSources = $state<string[]>([]);
	let loading = $state(true);

	let profileSheetOpen = $state(false);
	let editingProfile = $state<ModelProfile | null>(null);

	let providerSheetOpen = $state(false);
	let editingProvider = $state<Provider | null>(null);

	let testingIds = $state<Record<number, boolean>>({});
	let testResults = $state<Record<number, ProviderTestResult>>({});

	const tabItems = $derived([
		{ id: 'profiles', label: t('models.tabProfiles'), count: profiles.length },
		{ id: 'providers', label: t('models.tabProviders'), count: providers.length }
	]);

	async function loadAll() {
		loading = true;
		try {
			const [profs, provs, presetList, catModels] = await Promise.all([
				api.listProfiles(),
				api.listProviders(),
				api.listPresets(),
				api.searchCatalogModels('').catch(() => [])
			]);
			profiles = profs;
			providers = provs;
			presets = presetList;
			const srcSet = new Set<string>();
			for (const m of catModels) {
				if (m.provider_id) srcSet.add(m.provider_id);
			}
			catalogSources = Array.from(srcSet);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	function openCreate() {
		if (activeTab === 'profiles') {
			editingProfile = null;
			profileSheetOpen = true;
		} else {
			editingProvider = null;
			providerSheetOpen = true;
		}
	}

	async function testProvider(prov: Provider) {
		testingIds = { ...testingIds, [prov.id]: true };
		try {
			const res = await api.testProvider(prov.id);
			testResults = { ...testResults, [prov.id]: res };
		} catch (err) {
			testResults = {
				...testResults,
				[prov.id]: {
					ok: false,
					latency_ms: 0,
					error: err instanceof ApiError ? err.message : t('common.loadFailed')
				}
			};
		} finally {
			testingIds = { ...testingIds, [prov.id]: false };
		}
	}
</script>

<div class="page">
	<header class="topbar">
		<Tabs
			items={tabItems}
			active={activeTab}
			onchange={(id) => (activeTab = id === 'providers' ? 'providers' : 'profiles')}
		/>
		<button type="button" class="primary" onclick={openCreate}>
			<Icon name="plus" size={15} />
			<span>{activeTab === 'profiles' ? t('models.newProfile') : t('models.newProvider')}</span>
		</button>
	</header>

	{#if loading && profiles.length === 0 && providers.length === 0}
		<p class="muted">{t('common.loading')}</p>
	{:else if activeTab === 'profiles'}
		{#if profiles.length === 0}
			<EmptyState
				title={t('models.emptyProfiles')}
				description={t('models.emptyProfilesDesc')}
				actionLabel={providers.length > 0 ? t('models.newProfile') : t('models.newProvider')}
				onaction={() => {
					if (providers.length > 0) {
						editingProfile = null;
						profileSheetOpen = true;
					} else {
						activeTab = 'providers';
						editingProvider = null;
						providerSheetOpen = true;
					}
				}}
			/>
		{:else}
			<div class="list">
				{#each profiles as prof (prof.id)}
					{@const isDef = settingsStore.data.default_profile_id === prof.id}
					{@const isBg = settingsStore.data.background_profile_id === prof.id}
					<button
						type="button"
						class="list-row"
						onclick={() => {
							editingProfile = prof;
							profileSheetOpen = true;
						}}
					>
						<div class="row-main">
							<div class="row-title">
								<span class="name">{prof.name}</span>
								{#if isDef}
									<span class="badge accent">{t('models.badgeDefault')}</span>
								{/if}
								{#if isBg}
									<span class="badge">{t('models.badgeBackground')}</span>
								{/if}
							</div>
							<div class="row-sub muted">
								{prof.provider_name} · {prof.model_id}{prof.preset_name
									? ` · ${prof.preset_name}`
									: ''}
							</div>
						</div>
					</button>
				{/each}
			</div>
		{/if}
	{:else if providers.length === 0}
		<EmptyState
			title={t('models.emptyProviders')}
			description={t('models.emptyProvidersDesc')}
			actionLabel={t('models.newProvider')}
			onaction={() => {
				editingProvider = null;
				providerSheetOpen = true;
			}}
		/>
	{:else}
		<div class="list">
			{#each providers as prov (prov.id)}
				{@const tr = testResults[prov.id]}
				<div class="prov-row">
					<button
						type="button"
						class="prov-main"
						onclick={() => {
							editingProvider = prov;
							providerSheetOpen = true;
						}}
					>
						<div class="row-title">
							<span class="name">{prov.name}</span>
							<span class="badge">{prov.type}</span>
							<span class="badge">{prov.source || t('models.sourceCustom')}</span>
							<span class="badge" class:ok-badge={prov.has_key}>
								{prov.has_key ? t('models.keySet') : t('models.keyUnset')}
							</span>
						</div>
						<div class="row-sub muted">{prov.base_url || '—'}</div>
						{#if tr}
							<div class="test-res" class:ok={tr.ok} class:err={!tr.ok}>
								{tr.ok ? t('models.testOk', { ms: tr.latency_ms }) : tr.error}
							</div>
						{/if}
					</button>
					<button
						type="button"
						disabled={testingIds[prov.id]}
						onclick={() => testProvider(prov)}
					>
						{testingIds[prov.id] ? t('models.testing') : t('models.test')}
					</button>
				</div>
			{/each}
		</div>
	{/if}
</div>

<ProfileSheet
	open={profileSheetOpen}
	profile={editingProfile}
	{providers}
	{presets}
	onclose={() => (profileSheetOpen = false)}
	onsaved={(saved, isNew) => {
		if (isNew) {
			profiles = [...profiles, saved];
			void loadSettings();
		} else {
			profiles = profiles.map((p) => (p.id === saved.id ? saved : p));
		}
	}}
	ondeleted={(id) => {
		profiles = profiles.filter((p) => p.id !== id);
		void loadSettings();
	}}
/>

<ProviderSheet
	open={providerSheetOpen}
	provider={editingProvider}
	{catalogSources}
	onclose={() => (providerSheetOpen = false)}
	onsaved={(saved) => {
		const idx = providers.findIndex((p) => p.id === saved.id);
		if (idx >= 0) {
			providers = providers.map((p) => (p.id === saved.id ? saved : p));
		} else {
			providers = [...providers, saved];
		}
	}}
	ondeleted={(id) => {
		providers = providers.filter((p) => p.id !== id);
	}}
/>

<style>
	.page {
		max-width: 960px;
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

	.list {
		border-top: 1px solid var(--line);
	}

	.list-row {
		width: 100%;
		border: none;
		border-bottom: 1px solid var(--line);
		border-radius: 0;
		padding: 10px 4px;
		justify-content: flex-start;
		text-align: left;
		background: transparent;
	}

	.list-row:hover {
		background: var(--surface);
	}

	.prov-row {
		display: flex;
		align-items: center;
		gap: 10px;
		border-bottom: 1px solid var(--line);
		padding: 4px 0;
	}

	.prov-main {
		flex: 1;
		min-width: 0;
		border: none;
		border-radius: 0;
		padding: 6px 4px;
		justify-content: flex-start;
		text-align: left;
		background: transparent;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 3px;
	}

	.prov-main:hover {
		background: var(--surface);
	}

	.row-main {
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.row-title {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.name {
		font-weight: 600;
	}

	.row-sub {
		font-size: 12.5px;
		word-break: break-all;
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.badge.accent {
		border-color: var(--accent);
		color: var(--accent);
	}

	.badge.ok-badge {
		border-color: var(--ok);
		color: var(--ok);
	}

	.test-res {
		font-size: 12px;
	}

	.test-res.ok {
		color: var(--ok);
	}

	.test-res.err {
		color: var(--danger);
	}
</style>
