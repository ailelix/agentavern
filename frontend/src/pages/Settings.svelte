<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Field from '../components/Field.svelte';
	import HelpTip from '../components/HelpTip.svelte';
	import Icon from '../components/Icon.svelte';
	import RegexList from '../components/RegexList.svelte';
	import Toggle from '../components/Toggle.svelte';
	import SkillsSection from './settings/SkillsSection.svelte';
	import UserProfileModal from './settings/UserProfileModal.svelte';
	import UserProfileScope from './settings/UserProfileScope.svelte';
	import WebSearchSection from './settings/WebSearchSection.svelte';
	import { formatDateTime, formatNumber, t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type {
		AppearanceStats,
		AppSettings,
		AuthStatus,
		CatalogStatus,
		ModelProfile,
		Persona,
		Provider,
		ProviderModelItem,
		RegexScript,
		WallpaperItem
	} from '../lib/types.ts';
	import { navigate } from '../router.svelte.ts';
	import { safeMode, setSafeMode } from '../stores/safeMode.svelte.ts';
	import {
		appearance,
		loadSettings,
		saveAppearance,
		settingsStore
	} from '../stores/settings.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';
	import { ACCENT_PRESETS } from '../theme.ts';

	interface Props {
		onlogout?: () => void;
	}

	let { onlogout }: Props = $props();

	let personas = $state<Persona[]>([]);
	let profiles = $state<ModelProfile[]>([]);
	let providers = $state<Provider[]>([]);
	let bgProviderModels = $state<ProviderModelItem[]>([]);
	let globalRegex = $state<RegexScript[]>([]);
	let catalogStatus = $state<CatalogStatus>({ updated_at: null, count: 0 });
	let authStatus = $state<AuthStatus>({ enabled: false, authenticated: true });
	let wallpapers = $state<WallpaperItem[]>([]);
	let loading = $state(true);

	// Agent & Memory form state
	let defaultProfileId = $state<string>('');
	let backgroundProviderId = $state<string>('');
	let backgroundModel = $state<string>('');
	let memoryUpdateMode = $state<'compaction' | 'every_reply'>('compaction');
	let renderDepth = $state(5);
	let compactRatio = $state(60);
	let keepRatio = $state(45);
	let userProfileEnabled = $state(false);
	let userProfileBatch = $state(20);
	let userProfileModalOpen = $state(false);
	let refreshingCatalog = $state(false);

	// Persona create / edit state
	let creatingPersona = $state(false);
	let newPersonaName = $state('');
	let newPersonaDesc = $state('');
	let newPersonaDefault = $state(false);
	let editingPersonaId = $state<number | null>(null);
	let editPersonaName = $state('');
	let editPersonaDesc = $state('');
	let uploadingPersonaAvatarId = $state<number | null>(null);

	const statItems: Array<{ key: keyof AppearanceStats; labelKey: string; noteKey?: string }> = [
		{ key: 'profile', labelKey: 'settings.statProfile' },
		{ key: 'chars', labelKey: 'settings.statChars' },
		{ key: 'duration', labelKey: 'settings.statDuration' },
		{ key: 'timestamp', labelKey: 'settings.statTimestamp' },
		{ key: 'floor', labelKey: 'settings.statFloor' },
		{ key: 'ttft', labelKey: 'settings.statTtft' },
		{ key: 'tps', labelKey: 'settings.statTps' },
		{ key: 'cacheRate', labelKey: 'settings.statCacheRate' },
		{ key: 'cost', labelKey: 'settings.statCost', noteKey: 'settings.costNote' }
	];

	const sections = [
		{ id: 'sec-appearance', labelKey: 'settings.secAppearance' },
		{ id: 'sec-personas', labelKey: 'settings.secPersonas' },
		{ id: 'sec-agent', labelKey: 'settings.secAgentMemory' },
		{ id: 'sec-web-search', labelKey: 'settings.secWebSearch' },
		{ id: 'sec-skills', labelKey: 'settings.secSkills' },
		{ id: 'sec-regex', labelKey: 'settings.secGlobalRegex' },
		{ id: 'sec-catalog', labelKey: 'settings.secCatalog' },
		{ id: 'sec-auth', labelKey: 'settings.secAuth' }
	];

	function syncSettingsFields() {
		const s = settingsStore.data;
		defaultProfileId = s.default_profile_id ? String(s.default_profile_id) : '';
		backgroundProviderId = s.background_provider_id ? String(s.background_provider_id) : '';
		backgroundModel = s.background_model || '';
		memoryUpdateMode = s.memory_update_mode;
		compactRatio = s.memory_compact_ratio;
		keepRatio = s.memory_keep_ratio;
		renderDepth = s.render_depth;
		userProfileEnabled = s.user_profile_enabled;
		userProfileBatch = s.user_profile_batch;
	}

	async function loadBgProviderModels(providerIdStr: string) {
		const pid = Number(providerIdStr);
		if (!pid || pid <= 0) {
			bgProviderModels = [];
			return;
		}
		try {
			const res = await api.listProviderModels(pid);
			if (Number(backgroundProviderId) === pid) {
				bgProviderModels = res ?? [];
			}
		} catch {
			if (Number(backgroundProviderId) === pid) {
				bgProviderModels = [];
			}
		}
	}

	async function onBgProviderChange() {
		if (!backgroundProviderId) {
			backgroundModel = '';
			bgProviderModels = [];
			await putSettings({ background_provider_id: null, background_model: '' });
			return;
		}
		await loadBgProviderModels(backgroundProviderId);
		const firstModel = bgProviderModels[0]?.id ?? '';
		if (bgProviderModels.length === 0) {
			if (Number(backgroundProviderId) !== settingsStore.data.background_provider_id) {
				backgroundModel = '';
			}
		} else if (!bgProviderModels.some((m) => m.id === backgroundModel)) {
			backgroundModel = firstModel;
		}
		if (backgroundModel.trim()) {
			await putSettings({
				background_provider_id: Number(backgroundProviderId),
				background_model: backgroundModel.trim()
			});
		}
	}

	function commitBgModel() {
		if (!backgroundProviderId) return;
		const trimmed = backgroundModel.trim();
		if (!trimmed) {
			syncSettingsFields();
			return;
		}
		if (
			Number(backgroundProviderId) === settingsStore.data.background_provider_id &&
			trimmed === settingsStore.data.background_model
		) {
			return;
		}
		void putSettings({
			background_provider_id: Number(backgroundProviderId),
			background_model: trimmed
		});
	}

	async function loadAll() {
		loading = true;
		try {
			const [, ps, profs, provs, rx, cat, auth] = await Promise.all([
				loadSettings(),
				api.listPersonas(),
				api.listProfiles(),
				api.listProviders(),
				api.listRegex('global', 0),
				api.getCatalogStatus(),
				api.authStatus()
			]);
			personas = ps;
			profiles = profs;
			providers = provs;
			globalRegex = rx;
			catalogStatus = cat;
			authStatus = auth;
			syncSettingsFields();
			if (backgroundProviderId) {
				void loadBgProviderModels(backgroundProviderId);
			}
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
		void loadWallpapers();
	});

	async function loadWallpapers() {
		try {
			wallpapers = await api.listWallpapers();
		} catch (err) {
			toast('error', err instanceof Error ? err.message : t('common.loadFailed'));
		}
	}

	async function uploadWallpaper(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		if (!file) return;
		try {
			const item = await api.uploadWallpaper(file);
			wallpapers = [item, ...wallpapers.filter((w) => w.path !== item.path)];
			saveAppearance({ wallpaper: item.path });
		} catch (err) {
			toast('error', err instanceof Error ? err.message : t('common.saveFailed'));
		} finally {
			input.value = '';
		}
	}

	async function deleteWallpaper(path: string) {
		if (!window.confirm(t('settings.wallpaperDeleteConfirm'))) return;
		try {
			await api.deleteWallpaper(path);
			wallpapers = wallpapers.filter((item) => item.path !== path);
			if (appearance.wallpaper === path) {
				saveAppearance({ wallpaper: '' });
			}
		} catch (err) {
			toast('error', err instanceof Error ? err.message : t('common.saveFailed'));
		}
	}

	// Every setting saves as soon as it changes; on failure the form snaps back to the server value.
	async function putSettings(patch: Partial<AppSettings>) {
		try {
			settingsStore.data = await api.putSettings(patch);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
		syncSettingsFields();
	}

	// bind:value on a number input yields a number, or null once cleared.
	function commitRatio(key: 'memory_compact_ratio' | 'memory_keep_ratio', value: unknown) {
		const n = Math.round(Number(value));
		if (!Number.isFinite(n) || value === null || value === '' || n === settingsStore.data[key]) {
			syncSettingsFields();
			return;
		}
		void putSettings({ [key]: n });
	}

	function commitUserProfileBatch(value: unknown) {
		const n = Math.round(Number(value));
		if (
			!Number.isFinite(n) ||
			value === null ||
			value === '' ||
			n === settingsStore.data.user_profile_batch
		) {
			syncSettingsFields();
			return;
		}
		void putSettings({ user_profile_batch: n });
	}

	function commitRenderDepth() {
		const depth = Math.max(1, Math.min(9999, Math.round(renderDepth) || 5));
		if (depth === settingsStore.data.render_depth) {
			renderDepth = depth;
			return;
		}
		void putSettings({ render_depth: depth });
	}

	async function createPersona(e: SubmitEvent) {
		e.preventDefault();
		if (!newPersonaName.trim()) return;
		try {
			await api.createPersona({
				name: newPersonaName.trim(),
				description: newPersonaDesc,
				is_default: newPersonaDefault
			});
			personas = await api.listPersonas();
			newPersonaName = '';
			newPersonaDesc = '';
			newPersonaDefault = false;
			creatingPersona = false;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function savePersona(p: Persona) {
		const name = editPersonaName.trim();
		if (!name || (name === p.name && editPersonaDesc === p.description)) return;
		try {
			await api.patchPersona(p.id, { name, description: editPersonaDesc });
			personas = await api.listPersonas();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function setDefaultPersona(p: Persona) {
		try {
			await api.patchPersona(p.id, { is_default: true });
			personas = await api.listPersonas();
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function deletePersona(p: Persona) {
		try {
			await api.deletePersona(p.id);
			personas = personas.filter((x) => x.id !== p.id);
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function uploadPersonaAvatar(p: Persona, e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		uploadingPersonaAvatarId = p.id;
		try {
			await api.uploadPersonaAvatar(p.id, file);
			personas = await api.listPersonas();
			toast('ok', t('settings.personaAvatarUpdated'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			uploadingPersonaAvatarId = null;
		}
	}

	async function refreshCatalog() {
		refreshingCatalog = true;
		try {
			const res = await api.refreshCatalog();
			catalogStatus = { updated_at: res.updated_at, count: res.count };
			toast('ok', t('settings.catalogRefreshed', { count: res.count }));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			refreshingCatalog = false;
		}
	}

	async function logout() {
		if (onlogout) {
			onlogout();
		} else {
			await api.logout();
			navigate('/login', { replace: true });
		}
	}

	function scrollToSection(id: string) {
		document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
	}
</script>

<div class="settings-layout">
	<aside class="toc" aria-label={t('nav.settings')}>
		{#each sections as sec (sec.id)}
			<button type="button" class="toc-link" onclick={() => scrollToSection(sec.id)}>
				{t(sec.labelKey)}
			</button>
		{/each}
	</aside>

	<div class="content">
		{#if loading}
			<p class="muted">{t('common.loading')}</p>
		{:else}
			<section id="sec-appearance" class="group">
				<h2>{t('settings.secAppearance')}</h2>

				<Field label={t('settings.accent')}>
					<div class="swatches">
						<button
							type="button"
							class="swatch"
							class:active={appearance.accent.toUpperCase() === ACCENT_PRESETS.amber}
							onclick={() => saveAppearance({ accent: ACCENT_PRESETS.amber })}
						>
							<span class="dot" style={`background:${ACCENT_PRESETS.amber}`}></span>
							<span>{t('settings.accentAmber')}</span>
						</button>
						<button
							type="button"
							class="swatch"
							class:active={appearance.accent.toUpperCase() === ACCENT_PRESETS.mint}
							onclick={() => saveAppearance({ accent: ACCENT_PRESETS.mint })}
						>
							<span class="dot" style={`background:${ACCENT_PRESETS.mint}`}></span>
							<span>{t('settings.accentMint')}</span>
						</button>
						<button
							type="button"
							class="swatch"
							class:active={appearance.accent.toUpperCase() === ACCENT_PRESETS.mono}
							onclick={() => saveAppearance({ accent: ACCENT_PRESETS.mono })}
						>
							<span class="dot" style={`background:${ACCENT_PRESETS.mono}`}></span>
							<span>{t('settings.accentMono')}</span>
						</button>
						<label class="swatch custom-swatch">
							<input
								type="color"
								value={appearance.accent}
								oninput={(e) =>
									saveAppearance({ accent: (e.currentTarget as HTMLInputElement).value })}
							/>
							<span>{t('settings.accentCustom')}</span>
						</label>
					</div>
				</Field>

				<div class="grid-three">
					<Field label={`${t('settings.fontSize')} (${appearance.fontSize}px)`}>
						<input
							type="range"
							min="12"
							max="18"
							step="1"
							value={appearance.fontSize}
							oninput={(e) =>
								saveAppearance({ fontSize: Number((e.currentTarget as HTMLInputElement).value) })}
						/>
					</Field>

					<Field label={t('settings.avatarShape')}>
						<select
							value={appearance.avatarShape}
							onchange={(e) =>
								saveAppearance({
									avatarShape: (e.currentTarget as HTMLSelectElement).value as
										'circle' | 'square' | 'hidden'
								})}
						>
							<option value="circle">{t('settings.avatarCircle')}</option>
							<option value="square">{t('settings.avatarSquare')}</option>
							<option value="hidden">{t('settings.avatarHidden')}</option>
						</select>
					</Field>

					<Field label={`${t('settings.messageOpacity')} (${appearance.messageOpacity}%)`}>
						<input
							type="range"
							min="0"
							max="100"
							step="5"
							value={appearance.messageOpacity}
							oninput={(e) =>
								saveAppearance({
									messageOpacity: Number((e.currentTarget as HTMLInputElement).value)
								})}
						/>
					</Field>
				</div>

				<div class="grid-three">
					<Field label={t('settings.processDisplay')}>
						<select
							value={appearance.processDisplay}
							onchange={(e) =>
								saveAppearance({
									processDisplay: (e.currentTarget as HTMLSelectElement).value as
										'compact' | 'detailed'
								})}
						>
							<option value="compact">{t('settings.processCompact')}</option>
							<option value="detailed">{t('settings.processDetailed')}</option>
						</select>
					</Field>

					<Field label={t('settings.chatWidth')}>
						<select
							value={String(appearance.chatWidth)}
							onchange={(e) =>
								saveAppearance({ chatWidth: Number((e.currentTarget as HTMLSelectElement).value) })}
						>
							<option value="720">{t('settings.chatWidthNarrow')}</option>
							<option value="900">{t('settings.chatWidthMedium')}</option>
							<option value="1200">{t('settings.chatWidthWide')}</option>
							<option value="0">{t('settings.chatWidthFull')}</option>
						</select>
					</Field>

					<Field label={t('settings.renderDepth')}>
						<input
							type="number"
							min="1"
							max="9999"
							bind:value={renderDepth}
							onchange={commitRenderDepth}
						/>
					</Field>

					<Field label={t('settings.language')}>
						<select disabled>
							<option value="zh-CN">{t('settings.languageZhCN')}</option>
						</select>
					</Field>
				</div>

				<Field label={t('settings.wallpaper')}>
					<div class="wallpaper-gallery">
						<button
							type="button"
							class="wallpaper-tile"
							class:active={appearance.wallpaper === ''}
							onclick={() => saveAppearance({ wallpaper: '' })}
						>
							{t('settings.wallpaperNone')}
						</button>
						{#each wallpapers as item (item.path)}
							<div class="wallpaper-item">
								<button
									type="button"
									class="wallpaper-tile wallpaper-choice"
									class:active={appearance.wallpaper === item.path}
									aria-label={t('settings.wallpaperChoose')}
									onclick={() => saveAppearance({ wallpaper: item.path })}
								>
									<img src={item.url} alt="" />
								</button>
								<button
									type="button"
									class="wallpaper-delete"
									aria-label={t('common.delete')}
									title={t('common.delete')}
									onclick={() => deleteWallpaper(item.path)}
								>
									<Icon name="close" size={12} />
								</button>
							</div>
						{/each}
						<label class="wallpaper-tile wallpaper-upload">
							<input
								hidden
								type="file"
								accept="image/png,image/jpeg,image/webp,image/gif"
								onchange={uploadWallpaper}
							/>
							<Icon name="plus" size={16} />
							<span>{t('settings.wallpaperUpload')}</span>
						</label>
					</div>
				</Field>

				<div class="sub-block">
					<div class="stat-row">
						<div class="stat-text">
							<span>{t('settings.safeMode')}</span>
							<span class="muted note-inline">{t('settings.safeModeHint')}</span>
						</div>
						<Toggle checked={safeMode.on} onchange={(v) => setSafeMode(v)} />
					</div>
				</div>

				<div class="sub-block">
					<div class="sub-label muted">{t('settings.statsSwitches')}</div>
					<div class="stats-list">
						{#each statItems as item (item.key)}
							<div class="stat-row">
								<div class="stat-text">
									<span>{t(item.labelKey)}</span>
									{#if item.noteKey}
										<span class="muted note-inline">{t(item.noteKey)}</span>
									{/if}
								</div>
								<Toggle
									checked={appearance.stats[item.key]}
									onchange={(v) => saveAppearance({ stats: { [item.key]: v } })}
								/>
							</div>
						{/each}
					</div>
				</div>
			</section>

			<section id="sec-personas" class="group">
				<div class="group-head">
					<h2>{t('settings.secPersonas')}</h2>
					<button type="button" onclick={() => (creatingPersona = !creatingPersona)}>
						<Icon name="plus" size={14} />
						<span>{t('settings.newPersona')}</span>
					</button>
				</div>

				{#if creatingPersona}
					<form class="box-form" onsubmit={createPersona}>
						<Field label={t('settings.personaName')}>
							<input type="text" bind:value={newPersonaName} required />
						</Field>
						<Field label={t('settings.personaDesc')}>
							<textarea rows="3" bind:value={newPersonaDesc}></textarea>
						</Field>
						<div class="row-end">
							<label class="inline-toggle">
								<Toggle checked={newPersonaDefault} onchange={(v) => (newPersonaDefault = v)} />
								<span>{t('settings.setDefaultPersona')}</span>
							</label>
							<div class="btn-group">
								<button type="button" onclick={() => (creatingPersona = false)}>
									{t('common.cancel')}
								</button>
								<button type="submit" class="primary">{t('common.create')}</button>
							</div>
						</div>
					</form>
				{/if}

				{#if personas.length === 0}
					<EmptyState title={t('settings.emptyPersonas')} />
				{:else}
					<div class="persona-list">
						{#each personas as p (p.id)}
							<div class="persona-row">
								<button
									type="button"
									class="persona-avatar-btn"
									class:square={appearance.avatarShape === 'square'}
									disabled={uploadingPersonaAvatarId === p.id}
									title={t('settings.personaAvatarUpload')}
									aria-label={t('settings.personaAvatarUpload')}
									onclick={(e) =>
										(e.currentTarget.nextElementSibling as HTMLInputElement | null)?.click()}
								>
									{#if p.avatar}
										<img src={p.avatar} alt={p.name} />
									{:else}
										<span>{p.name.slice(0, 1).toUpperCase()}</span>
									{/if}
								</button>
								<input
									type="file"
									accept="image/png,image/jpeg,image/webp,image/gif"
									hidden
									onchange={(e) => uploadPersonaAvatar(p, e)}
								/>
								{#if editingPersonaId === p.id}
									<div class="persona-edit">
										<Field label={t('settings.personaName')}>
											<input
												type="text"
												bind:value={editPersonaName}
												onchange={() => savePersona(p)}
											/>
										</Field>
										<Field label={t('settings.personaDesc')}>
											<textarea
												rows="3"
												bind:value={editPersonaDesc}
												onchange={() => savePersona(p)}></textarea>
										</Field>
										<div class="btn-group">
											<button type="button" onclick={() => (editingPersonaId = null)}>
												{t('common.done')}
											</button>
										</div>
									</div>
								{:else}
									<div class="persona-info">
										<div class="persona-title">
											<strong>{p.name}</strong>
											{#if p.is_default}
												<span class="badge accent">{t('common.default')}</span>
											{/if}
										</div>
										{#if p.description}
											<div class="muted persona-desc">{p.description}</div>
										{/if}
									</div>
									<div class="persona-actions">
										{#if !p.is_default}
											<button type="button" onclick={() => setDefaultPersona(p)}>
												{t('settings.setDefaultPersona')}
											</button>
										{/if}
										<button
											type="button"
											onclick={() => {
												editingPersonaId = p.id;
												editPersonaName = p.name;
												editPersonaDesc = p.description;
											}}
										>
											{t('common.edit')}
										</button>
										<button type="button" class="danger" onclick={() => deletePersona(p)}>
											{t('common.delete')}
										</button>
									</div>
								{/if}
							</div>
						{/each}
					</div>
				{/if}
			</section>

			<section id="sec-agent" class="group">
				<h2>{t('settings.secAgentMemory')}</h2>
				<div class="grid-two">
					<Field label={t('settings.defaultProfile')}>
						<select
							bind:value={defaultProfileId}
							onchange={() =>
								putSettings({
									default_profile_id: defaultProfileId ? Number(defaultProfileId) : null
								})}
						>
							<option value="">{t('common.none')}</option>
							{#each profiles as prof (prof.id)}
								<option value={String(prof.id)}>{prof.name}</option>
							{/each}
						</select>
					</Field>
					<Field label={t('settings.backgroundProvider')} hint={t('settings.backgroundModelHint')}>
						<select bind:value={backgroundProviderId} onchange={onBgProviderChange}>
							<option value="">{t('settings.backgroundFollowChat')}</option>
							{#each providers as prov (prov.id)}
								<option value={String(prov.id)}>{prov.name}</option>
							{/each}
						</select>
					</Field>
				</div>
				{#if backgroundProviderId}
					<div class="grid-two">
						<Field label={t('settings.backgroundModel')}>
							<input
								type="text"
								list="bg-provider-models"
								placeholder={t('settings.backgroundModelPlaceholder')}
								bind:value={backgroundModel}
								onchange={commitBgModel}
								onblur={commitBgModel}
							/>
							<datalist id="bg-provider-models">
								{#each bgProviderModels as m (m.id)}
									<option value={m.id}></option>
								{/each}
							</datalist>
						</Field>
					</div>
				{/if}

				<div class="grid-two">
					<Field label={t('settings.memoryMode')}>
						<select
							bind:value={memoryUpdateMode}
							onchange={() => putSettings({ memory_update_mode: memoryUpdateMode })}
						>
							<option value="compaction">{t('settings.memoryModeCompaction')}</option>
							<option value="every_reply">{t('settings.memoryModeEveryReply')}</option>
						</select>
					</Field>
				</div>

				<div class="grid-two">
					<Field label={t('settings.compactRatio')} hint={t('settings.compactRatioHint')}>
						<input
							type="number"
							min="20"
							max="95"
							step="1"
							bind:value={compactRatio}
							onchange={() => commitRatio('memory_compact_ratio', compactRatio)}
						/>
					</Field>
					<Field label={t('settings.keepRatio')} hint={t('settings.keepRatioHint')}>
						<input
							type="number"
							min="10"
							max="90"
							step="1"
							bind:value={keepRatio}
							onchange={() => commitRatio('memory_keep_ratio', keepRatio)}
						/>
					</Field>
				</div>

				<div class="user-profile-block">
					<div class="user-profile-head">
						<div class="user-profile-title">
							<span>{t('settings.userProfileEnabled')}</span>
							<HelpTip text={t('settings.userProfileHelp')} />
						</div>
						<div class="user-profile-actions">
							<Toggle
								checked={userProfileEnabled}
								label={t('settings.userProfileEnabled')}
								onchange={(v) => putSettings({ user_profile_enabled: v })}
							/>
							<button type="button" onclick={() => (userProfileModalOpen = true)}>
								{t('settings.userProfileEdit')}
							</button>
						</div>
					</div>

					<div class="grid-two">
						<Field label={t('settings.userProfileBatch')} hint={t('settings.userProfileBatchHint')}>
							<input
								type="number"
								min="5"
								max="200"
								step="1"
								bind:value={userProfileBatch}
								onchange={() => commitUserProfileBatch(userProfileBatch)}
							/>
						</Field>
					</div>

					<div class="sub-block">
						<UserProfileScope
							enabled={userProfileEnabled}
							label={t('settings.userProfileScope')}
						/>
					</div>
				</div>
			</section>

			<WebSearchSection />

			<SkillsSection />

			<section id="sec-regex" class="group">
				<h2>{t('settings.secGlobalRegex')}</h2>
				<RegexList
					scope="global"
					ownerId={0}
					dividers={false}
					scripts={globalRegex}
					onchange={(next) => (globalRegex = next)}
				/>
			</section>

			<section id="sec-catalog" class="group">
				<h2>{t('settings.secCatalog')}</h2>
				<div class="catalog-box">
					<div class="kv">
						<span class="muted">{t('settings.catalogUpdatedAt')}</span>
						<span>
							{catalogStatus.updated_at
								? formatDateTime(catalogStatus.updated_at)
								: t('settings.catalogNever')}
						</span>
					</div>
					<div class="kv">
						<span class="muted">{t('settings.catalogCount')}</span>
						<span>{formatNumber(catalogStatus.count)}</span>
					</div>
					<div class="row-end">
						<button type="button" disabled={refreshingCatalog} onclick={refreshCatalog}>
							{refreshingCatalog ? t('settings.catalogRefreshing') : t('settings.catalogRefresh')}
						</button>
					</div>
				</div>
			</section>

			<section id="sec-auth" class="group">
				<h2>{t('settings.secAuth')}</h2>
				<div class="catalog-box">
					<div class="kv">
						<span class="muted">{t('settings.secAuth')}</span>
						<span>
							{authStatus.enabled ? t('settings.authEnabled') : t('settings.authDisabled')}
						</span>
					</div>
					<p class="muted note">{t('settings.authHint')}</p>
					{#if authStatus.enabled}
						<div class="row-end">
							<button type="button" class="danger" onclick={logout}>{t('nav.logout')}</button>
						</div>
					{/if}
				</div>
			</section>
		{/if}
	</div>
</div>

<UserProfileModal open={userProfileModalOpen} onclose={() => (userProfileModalOpen = false)} />

<style>
	.settings-layout {
		max-width: 1000px;
		margin: 0 auto;
		display: flex;
		gap: 28px;
		align-items: flex-start;
	}

	.toc {
		width: 150px;
		flex-shrink: 0;
		position: sticky;
		top: 0;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.toc-link {
		border: none;
		justify-content: flex-start;
		padding: 6px 8px;
		color: var(--muted);
		font-size: 13px;
		text-align: left;
	}

	.toc-link:hover {
		color: var(--text);
		background: var(--surface);
	}

	.content {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 28px;
		padding-bottom: 32px;
	}

	.group {
		border-top: 1px solid var(--line);
		padding-top: 18px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.group:first-child {
		border-top: none;
		padding-top: 0;
	}

	.group h2 {
		margin: 0 0 4px;
		font-size: 16px;
	}

	.group-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.swatches {
		display: flex;
		gap: 8px;
		flex-wrap: wrap;
	}

	.swatch {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 5px 10px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		font-size: 13px;
	}

	.swatch.active {
		border-color: var(--accent);
		background: var(--accent-soft);
	}

	.dot {
		width: 12px;
		height: 12px;
		border-radius: 50%;
		border: 1px solid var(--line);
	}

	.custom-swatch {
		cursor: pointer;
	}

	.custom-swatch input[type='color'] {
		width: 18px;
		height: 18px;
		padding: 0;
		border: none;
		background: none;
		cursor: pointer;
	}

	.grid-two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 12px;
	}

	.grid-three {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 12px;
	}

	.wallpaper-gallery {
		display: flex;
		flex-wrap: wrap;
		gap: 10px;
		padding: 4px 0;
	}

	.wallpaper-item {
		position: relative;
		width: 96px;
		height: 64px;
	}

	.wallpaper-tile {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 96px;
		height: 64px;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		overflow: hidden;
	}

	.wallpaper-tile.active {
		outline: 2px solid var(--accent);
		outline-offset: 2px;
	}

	.wallpaper-choice img {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}

	.wallpaper-upload {
		flex-direction: column;
		gap: 3px;
		border-style: dashed;
		color: var(--muted);
		cursor: pointer;
		font-size: 12px;
	}

	.wallpaper-delete {
		position: absolute;
		top: 4px;
		right: 4px;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 22px;
		height: 22px;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: 50%;
		background: var(--surface);
		opacity: 0;
	}

	.wallpaper-item:hover .wallpaper-delete,
	.wallpaper-delete:focus-visible {
		opacity: 1;
	}

	@media (hover: none) {
		.wallpaper-delete {
			opacity: 1;
		}
	}

	.sub-block {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.sub-label {
		font-size: 12.5px;
	}

	.stats-list {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		column-gap: 24px;
	}

	.stat-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		min-width: 0;
		padding: 7px 0;
	}

	.stat-text {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.note-inline {
		font-size: 12px;
	}

	.box-form {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 12px;
	}

	.persona-row {
		padding: 10px 0;
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.persona-info {
		flex: 1;
		min-width: 180px;
	}

	.persona-title {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.persona-desc {
		font-size: 12.5px;
		margin-top: 2px;
		white-space: pre-wrap;
	}

	.persona-actions {
		display: flex;
		gap: 6px;
		flex-wrap: wrap;
	}

	.persona-edit {
		flex: 1;
		min-width: 220px;
	}

	.persona-avatar-btn {
		width: 40px;
		height: 40px;
		padding: 0;
		border-radius: 50%;
		background: var(--surface-2);
		border: 1px solid var(--line);
		overflow: hidden;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		font-size: 14px;
		font-weight: 600;
		color: var(--muted);
		flex-shrink: 0;
		cursor: pointer;
	}

	.persona-avatar-btn.square {
		border-radius: var(--radius);
	}

	.persona-avatar-btn img {
		width: 100%;
		height: 100%;
		object-fit: cover;
		display: block;
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
	}

	.badge.accent {
		border-color: var(--accent);
		color: var(--accent);
	}

	.catalog-box {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 12px 14px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.kv {
		display: flex;
		justify-content: space-between;
		gap: 12px;
		font-size: 13px;
	}

	.note {
		margin: 0;
		font-size: 12.5px;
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
		gap: 8px;
	}

	.row-end > button:only-child {
		margin-left: auto;
	}

	.btn-group {
		display: flex;
		gap: 8px;
		margin-left: auto;
	}

	.user-profile-block {
		margin-top: 8px;
		padding-top: 14px;
		border-top: 1px solid var(--line);
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.user-profile-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		flex-wrap: wrap;
	}

	.user-profile-title {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		font-size: 13.5px;
		font-weight: 500;
	}

	.user-profile-actions {
		display: flex;
		align-items: center;
		gap: 10px;
	}

	@media (max-width: 767px) {
		.toc {
			display: none;
		}

		.grid-two,
		.grid-three,
		.stats-list {
			grid-template-columns: 1fr;
		}
	}
</style>
