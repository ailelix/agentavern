<script lang="ts">
	import { onMount } from 'svelte';
	import EmptyState from '../components/EmptyState.svelte';
	import Field from '../components/Field.svelte';
	import Icon from '../components/Icon.svelte';
	import RegexList from '../components/RegexList.svelte';
	import Toggle from '../components/Toggle.svelte';
	import { formatDateTime, formatNumber, t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type {
		AppearanceStats,
		AuthStatus,
		CatalogStatus,
		ModelProfile,
		Persona,
		RegexScript
	} from '../lib/types.ts';
	import { navigate } from '../router.svelte.ts';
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
	let globalRegex = $state<RegexScript[]>([]);
	let catalogStatus = $state<CatalogStatus>({ updated_at: null, count: 0 });
	let authStatus = $state<AuthStatus>({ enabled: false, authenticated: true });
	let loading = $state(true);

	// Agent & Memory form state
	let defaultProfileId = $state<string>('');
	let backgroundProfileId = $state<string>('');
	let rawWindowTokens = $state(16000);
	let compactionChunkTokens = $state(6000);
	let memoryUpdateMode = $state<'compaction' | 'every_reply'>('compaction');
	let maxContextStr = $state('');
	let renderDepth = $state(5);
	let savingAgent = $state(false);
	let refreshingCatalog = $state(false);

	// Persona create / edit state
	let creatingPersona = $state(false);
	let newPersonaName = $state('');
	let newPersonaDesc = $state('');
	let newPersonaDefault = $state(false);
	let editingPersonaId = $state<number | null>(null);
	let editPersonaName = $state('');
	let editPersonaDesc = $state('');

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
		{ id: 'sec-regex', labelKey: 'settings.secGlobalRegex' },
		{ id: 'sec-catalog', labelKey: 'settings.secCatalog' },
		{ id: 'sec-auth', labelKey: 'settings.secAuth' }
	];

	function syncSettingsFields() {
		const s = settingsStore.data;
		defaultProfileId = s.default_profile_id ? String(s.default_profile_id) : '';
		backgroundProfileId = s.background_profile_id ? String(s.background_profile_id) : '';
		rawWindowTokens = s.raw_window_tokens;
		compactionChunkTokens = s.compaction_chunk_tokens;
		memoryUpdateMode = s.memory_update_mode;
		maxContextStr = s.max_context_tokens !== null ? String(s.max_context_tokens) : '';
		renderDepth = s.render_depth;
	}

	async function loadAll() {
		loading = true;
		try {
			const [, ps, profs, rx, cat, auth] = await Promise.all([
				loadSettings(),
				api.listPersonas(),
				api.listProfiles(),
				api.listRegex('global', 0),
				api.getCatalogStatus(),
				api.authStatus()
			]);
			personas = ps;
			profiles = profs;
			globalRegex = rx;
			catalogStatus = cat;
			authStatus = auth;
			syncSettingsFields();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	async function saveRenderDepth() {
		const depth = Math.max(1, Math.min(9999, Math.round(renderDepth) || 5));
		renderDepth = depth;
		try {
			const updated = await api.putSettings({ render_depth: depth });
			settingsStore.data = updated;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function saveAgentMemory(e: SubmitEvent) {
		e.preventDefault();
		savingAgent = true;
		try {
			const parsedMaxCtx = maxContextStr.trim() === '' ? null : Number(maxContextStr);
			const updated = await api.putSettings({
				default_profile_id: defaultProfileId ? Number(defaultProfileId) : null,
				background_profile_id: backgroundProfileId ? Number(backgroundProfileId) : null,
				raw_window_tokens: Number(rawWindowTokens),
				compaction_chunk_tokens: Number(compactionChunkTokens),
				memory_update_mode: memoryUpdateMode,
				max_context_tokens:
					parsedMaxCtx !== null && Number.isFinite(parsedMaxCtx) ? parsedMaxCtx : null
			});
			settingsStore.data = updated;
			syncSettingsFields();
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			savingAgent = false;
		}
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
		if (!editPersonaName.trim()) return;
		try {
			await api.patchPersona(p.id, {
				name: editPersonaName.trim(),
				description: editPersonaDesc
			});
			personas = await api.listPersonas();
			editingPersonaId = null;
			toast('ok', t('common.saved'));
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

				<div class="grid-two">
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
										| 'circle'
										| 'square'
										| 'hidden'
								})}
						>
							<option value="circle">{t('settings.avatarCircle')}</option>
							<option value="square">{t('settings.avatarSquare')}</option>
							<option value="hidden">{t('settings.avatarHidden')}</option>
						</select>
					</Field>
				</div>

				<div class="grid-three">
					<Field label={t('settings.processDisplay')}>
						<select
							value={appearance.processDisplay}
							onchange={(e) =>
								saveAppearance({
									processDisplay: (e.currentTarget as HTMLSelectElement).value as
										| 'compact'
										| 'detailed'
								})}
						>
							<option value="compact">{t('settings.processCompact')}</option>
							<option value="detailed">{t('settings.processDetailed')}</option>
						</select>
					</Field>

					<Field label={t('settings.renderDepth')}>
						<div class="inline-row">
							<input type="number" min="1" max="9999" bind:value={renderDepth} />
							<button type="button" onclick={saveRenderDepth}>{t('common.save')}</button>
						</div>
					</Field>

					<Field label={t('settings.language')}>
						<select disabled>
							<option value="zh-CN">{t('settings.languageZhCN')}</option>
						</select>
					</Field>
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
								{#if editingPersonaId === p.id}
									<div class="persona-edit">
										<Field label={t('settings.personaName')}>
											<input type="text" bind:value={editPersonaName} />
										</Field>
										<Field label={t('settings.personaDesc')}>
											<textarea rows="3" bind:value={editPersonaDesc}></textarea>
										</Field>
										<div class="btn-group">
											<button type="button" onclick={() => (editingPersonaId = null)}>
												{t('common.cancel')}
											</button>
											<button type="button" class="primary" onclick={() => savePersona(p)}>
												{t('common.save')}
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
				<form onsubmit={saveAgentMemory}>
					<div class="grid-two">
						<Field label={t('settings.defaultProfile')}>
							<select bind:value={defaultProfileId}>
								<option value="">{t('common.none')}</option>
								{#each profiles as prof (prof.id)}
									<option value={String(prof.id)}>{prof.name}</option>
								{/each}
							</select>
						</Field>
						<Field label={t('settings.backgroundProfile')}>
							<select bind:value={backgroundProfileId}>
								<option value="">{t('settings.noBackgroundProfile')}</option>
								{#each profiles as prof (prof.id)}
									<option value={String(prof.id)}>{prof.name}</option>
								{/each}
							</select>
						</Field>
					</div>

					<div class="grid-two">
						<Field label={t('settings.rawWindow')}>
							<input type="number" min="1000" max="500000" bind:value={rawWindowTokens} />
						</Field>
						<Field label={t('settings.compactionChunk')}>
							<input type="number" min="500" max="200000" bind:value={compactionChunkTokens} />
						</Field>
					</div>

					<div class="grid-two">
						<Field label={t('settings.memoryMode')}>
							<select bind:value={memoryUpdateMode}>
								<option value="compaction">{t('settings.memoryModeCompaction')}</option>
								<option value="every_reply">{t('settings.memoryModeEveryReply')}</option>
							</select>
						</Field>
						<Field label={t('settings.maxContext')}>
							<input
								type="number"
								min="2000"
								max="2000000"
								placeholder={t('settings.followModel')}
								bind:value={maxContextStr}
							/>
						</Field>
					</div>

					<div class="row-end">
						<button type="submit" class="primary" disabled={savingAgent}>
							{savingAgent ? t('common.saving') : t('common.save')}
						</button>
					</div>
				</form>
			</section>

			<section id="sec-regex" class="group">
				<h2>{t('settings.secGlobalRegex')}</h2>
				<RegexList
					scope="global"
					ownerId={0}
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
						<span>{authStatus.enabled ? t('settings.authEnabled') : t('settings.authDisabled')}</span>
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
		grid-template-columns: 1fr 1fr 1fr;
		gap: 12px;
	}

	.inline-row {
		display: flex;
		gap: 6px;
		align-items: center;
	}

	.inline-row input {
		flex: 1;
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
		border-top: 1px solid var(--line);
	}

	.stat-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 7px 2px;
		border-bottom: 1px solid var(--line);
	}

	.stat-text {
		display: flex;
		flex-direction: column;
		gap: 2px;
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

	.persona-list {
		border-top: 1px solid var(--line);
	}

	.persona-row {
		border-bottom: 1px solid var(--line);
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
		width: 100%;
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

	@media (max-width: 767px) {
		.toc {
			display: none;
		}

		.grid-two,
		.grid-three {
			grid-template-columns: 1fr;
		}
	}
</style>
