<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Icon from '../components/Icon.svelte';
	import Tabs from '../components/Tabs.svelte';
	import ProfileSheet from './models/ProfileSheet.svelte';
	import ProviderModels from './models/ProviderModels.svelte';
	import ProviderSheet from './models/ProviderSheet.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import {
		formatProviderSummary,
		getProviderSourceMeta,
		sourceSupportsRemoteModels
	} from '../lib/providerSources.ts';
	import type { ModelProfile, PresetItem, Provider, ProviderModelItem } from '../lib/types.ts';
	import { loadSettings, settingsStore } from '../stores/settings.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	let activeTab = $state<'profiles' | 'providers'>('profiles');
	let profiles = $state<ModelProfile[]>([]);
	let providers = $state<Provider[]>([]);
	let presets = $state<PresetItem[]>([]);
	let loading = $state(true);

	let profileSheetOpen = $state(false);
	let editingProfile = $state<ModelProfile | null>(null);

	let providerSheetOpen = $state(false);
	let editingProvider = $state<Provider | null>(null);

	let refreshingIds = $state<Record<number, boolean>>({});
	let providerModels = $state<Record<number, ProviderModelItem[]>>({});
	let expandedProv = $state<number | null>(null);

	const tabItems = $derived([
		{ id: 'profiles', label: t('models.tabProfiles'), count: profiles.length },
		{ id: 'providers', label: t('models.tabProviders'), count: providers.length }
	]);

	async function loadAll() {
		loading = true;
		try {
			const [profs, provs, presetList] = await Promise.all([
				api.listProfiles(),
				api.listProviders(),
				api.listPresets()
			]);
			profiles = profs;
			providers = provs;
			presets = presetList;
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

	async function loadProviderModels(provId: number) {
		try {
			providerModels = { ...providerModels, [provId]: await api.listProviderModels(provId) };
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		}
	}

	function toggleProvider(provId: number) {
		expandedProv = expandedProv === provId ? null : provId;
		if (expandedProv !== null && !providerModels[provId]) void loadProviderModels(provId);
	}

	async function refreshModels(prov: Provider) {
		refreshingIds = { ...refreshingIds, [prov.id]: true };
		try {
			const list = await api.refreshProviderModels(prov.id);
			providerModels = { ...providerModels, [prov.id]: list };
			toast('ok', t('models.refreshedModels', { count: list.length }));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			refreshingIds = { ...refreshingIds, [prov.id]: false };
		}
	}

	function updateModel(provId: number, next: ProviderModelItem) {
		const list = providerModels[provId] ?? [];
		providerModels = {
			...providerModels,
			[provId]: list.map((m) => (m.id === next.id ? next : m))
		};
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
				{@const models = providerModels[prov.id]}
				<div class="prov-block">
					<div class="prov-row">
						<button
							type="button"
							class="expand-btn"
							aria-expanded={expandedProv === prov.id}
							aria-label={prov.name}
							onclick={() => toggleProvider(prov.id)}
						>
							<Icon name={expandedProv === prov.id ? 'chevron-down' : 'chevron-right'} size={14} />
						</button>
						<button type="button" class="prov-main" onclick={() => toggleProvider(prov.id)}>
							<div class="row-title">
								<span class="name">{prov.name}</span>
								<span class="badge">{getProviderSourceMeta(prov.source).label}</span>
								{#if prov.source === 'vertex' && prov.config?.auth_mode === 'adc'}
									<span class="badge ok-badge">{t('models.credentialsAdc')}</span>
								{:else if prov.has_secrets}
									<span class="badge ok-badge">{t('models.credentialsSet')}</span>
								{:else}
									<span class="badge">{t('models.credentialsUnset')}</span>
								{/if}
								{#if models}
									<span class="muted count">
										{t('models.modelCount', { count: models.length })}
									</span>
								{/if}
							</div>
							<div class="row-sub muted">
								{formatProviderSummary(prov, {
									intl: t('models.stationIntl'),
									cn: t('models.stationCn'),
									official: ''
								})}
							</div>
						</button>
						<button
							type="button"
							class="icon-btn"
							title={sourceSupportsRemoteModels(prov.source)
								? t('models.refreshModels')
								: t('models.syncCatalogModels')}
							disabled={refreshingIds[prov.id]}
							onclick={() => refreshModels(prov)}
						>
							<span class:spin={refreshingIds[prov.id]}><Icon name="regenerate" size={15} /></span>
						</button>
						<button
							type="button"
							class="icon-btn"
							title={t('models.editProvider')}
							onclick={() => {
								editingProvider = prov;
								providerSheetOpen = true;
							}}
						>
							<Icon name="edit" size={15} />
						</button>
					</div>
					{#if expandedProv === prov.id}
						{#if models}
							<ProviderModels
								providerId={prov.id}
								{models}
								onchange={(next) => updateModel(prov.id, next)}
							/>
						{:else}
							<p class="muted loading-models">{t('common.loading')}</p>
						{/if}
					{/if}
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
	onclose={() => (providerSheetOpen = false)}
	onsaved={(saved) => {
		const idx = providers.findIndex((p) => p.id === saved.id);
		if (idx >= 0) {
			providers = providers.map((p) => (p.id === saved.id ? saved : p));
		} else {
			providers = [...providers, saved];
			expandedProv = saved.id;
			void refreshModels(saved);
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

	.prov-block {
		border-bottom: 1px solid var(--line);
	}

	.prov-row {
		display: flex;
		align-items: center;
		gap: 4px;
		padding: 4px 0;
	}

	.expand-btn,
	.icon-btn {
		border-color: transparent;
		background: transparent;
		color: var(--muted);
		padding: 5px;
		flex-shrink: 0;
	}

	.icon-btn:hover,
	.expand-btn:hover {
		color: var(--text);
	}

	.spin {
		display: inline-flex;
		animation: spin 0.9s linear infinite;
	}

	@keyframes spin {
		to {
			transform: rotate(360deg);
		}
	}

	.count {
		font-size: 12px;
	}

	.loading-models {
		margin: 0 0 10px 30px;
		font-size: 12.5px;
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
</style>
