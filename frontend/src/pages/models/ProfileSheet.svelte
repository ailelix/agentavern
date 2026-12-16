<script lang="ts">
	import { untrack } from 'svelte';
	import Field from '../../components/Field.svelte';
	import HelpTip from '../../components/HelpTip.svelte';
	import Modal from '../../components/Modal.svelte';
	import Sheet from '../../components/Sheet.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type {
		CatalogModel,
		ModelProfile,
		PresetItem,
		Provider,
		ProviderModelItem
	} from '../../lib/types.ts';
	import { settingsStore } from '../../stores/settings.svelte.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		profile: ModelProfile | null;
		providers: Provider[];
		presets: PresetItem[];
		onclose: () => void;
		onsaved: (prof: ModelProfile, isNew: boolean) => void;
		ondeleted: (id: number) => void;
	}

	let { open, profile, providers, presets, onclose, onsaved, ondeleted }: Props = $props();

	let name = $state('');
	let providerId = $state(0);
	// Azure routes by deployment name, which only matches the catalog model ID if unchanged.
	let isAzure = $derived(providers.find((p) => p.id === providerId)?.source === 'azure');
	let modelId = $state('');
	let presetId = $state<number | null>(null);
	let tempStr = $state('');
	let topPStr = $state('');
	let maxOutStr = $state('');
	let reasoningEffort = $state('');
	let maxSteps = $state(16);
	let reviewEnabled = $state(false);
	let stateExtractorEnabled = $state(true);
	let advancedOpen = $state(false);
	// Context override lives on the provider's model (shared by every profile using it).
	let ctxStr = $state('');
	let ctxDirty = false;

	let providerModels = $state<ProviderModelItem[]>([]);
	let catalogMatches = $state<CatalogModel[]>([]);
	let loadingModels = $state(false);
	let fallbackCatalog = $state(false);
	let showDropdown = $state(false);
	let saving = $state(false);
	let deleteConfirmOpen = $state(false);

	let isBackground = $derived(
		profile !== null && settingsStore.data.background_profile_id === profile.id
	);
	let isDefault = $derived(
		profile !== null && settingsStore.data.default_profile_id === profile.id
	);

	// Role buttons follow the saved preset, since the server checks the stored profile.
	let usesBackgroundPreset = $derived(
		profile?.preset_id != null &&
			presets.find((p) => p.id === profile?.preset_id)?.kind === 'background'
	);

	// A profile's kind follows its preset; the profiles holding the default / background role
	// are limited to presets of that kind.
	let writingPresets = $derived(isBackground ? [] : presets.filter((p) => p.kind !== 'background'));
	let backgroundPresets = $derived(isDefault ? [] : presets.filter((p) => p.kind === 'background'));

	$effect(() => {
		if (!open) return;
		if (profile) {
			name = profile.name;
			providerId = profile.provider_id;
			modelId = profile.model_id;
			presetId = profile.preset_id;
			tempStr = profile.temperature !== null ? String(profile.temperature) : '';
			topPStr = profile.top_p !== null ? String(profile.top_p) : '';
			maxOutStr = profile.max_output_tokens !== null ? String(profile.max_output_tokens) : '';
			reasoningEffort = profile.reasoning_effort || '';
			maxSteps = profile.max_steps || 16;
			reviewEnabled = profile.review_enabled;
			stateExtractorEnabled = profile.state_extractor_enabled;
		} else {
			name = '';
			providerId = providers[0]?.id ?? 0;
			modelId = '';
			const firstWriting = presets.find((p) => p.kind !== 'background');
			presetId = firstWriting?.id ?? null;
			tempStr = '';
			topPStr = '';
			maxOutStr = '';
			reasoningEffort = '';
			maxSteps = 16;
			reviewEnabled = false;
			stateExtractorEnabled = true;
		}
		showDropdown = false;
		advancedOpen = false;
		ctxDirty = false;
		// untrack: reading providerId here would make this reset effect re-run (and snap the
		// picker back to the first provider) whenever the user picks another provider.
		untrack(() => {
			if (providerId > 0) {
				void fetchModelsForProvider(providerId);
			} else {
				providerModels = [];
				fallbackCatalog = false;
			}
		});
	});

	async function fetchModelsForProvider(pid: number) {
		if (!pid) return;
		loadingModels = true;
		fallbackCatalog = false;
		try {
			let list = await api.listProviderModels(pid);
			if (list.length === 0) list = await api.refreshProviderModels(pid);
			providerModels = list;
			if (list.length === 0) {
				fallbackCatalog = true;
				void queryCatalog(modelId);
			}
		} catch {
			providerModels = [];
			fallbackCatalog = true;
			void queryCatalog(modelId);
		} finally {
			loadingModels = false;
		}
	}

	let catalogTimer: ReturnType<typeof setTimeout> | null = null;
	async function queryCatalog(q: string) {
		try {
			catalogMatches = await api.searchCatalogModels(q.trim());
		} catch {
			catalogMatches = [];
		}
	}

	function onModelInput() {
		showDropdown = true;
		if (fallbackCatalog || providerModels.length === 0) {
			if (catalogTimer) clearTimeout(catalogTimer);
			catalogTimer = setTimeout(() => {
				void queryCatalog(modelId);
			}, 250);
		}
	}

	let filteredOptions = $derived.by(() => {
		const q = modelId.trim().toLowerCase();
		if (!fallbackCatalog && providerModels.length > 0) {
			const list = q
				? providerModels.filter((m) => m.id.toLowerCase().includes(q))
				: providerModels;
			return list.slice(0, 50);
		}
		return catalogMatches.map((cm) => ({ id: cm.model_id, catalog: cm })).slice(0, 50);
	});

	let selectedCatalog = $derived.by<CatalogModel | null>(() => {
		const target = modelId.trim();
		if (!target) return null;
		const fromProv = providerModels.find((m) => m.id === target)?.catalog;
		if (fromProv) return fromProv;
		const fromCat = catalogMatches.find((m) => m.model_id === target);
		if (fromCat) return fromCat;
		if (profile && profile.model_id === target) return profile.catalog;
		return null;
	});

	let tempUnsupported = $derived(selectedCatalog !== null && selectedCatalog.temperature === false);

	let maxOutError = $derived.by(() => {
		if (!selectedCatalog || !selectedCatalog.output || fieldText(maxOutStr) === '') return '';
		const n = Number(maxOutStr);
		if (Number.isFinite(n) && n > selectedCatalog.output) {
			return t('models.maxOutputExceeded', { max: selectedCatalog.output });
		}
		return '';
	});

	let ctxOverride = $derived(
		providerModels.find((m) => m.id === modelId.trim())?.overrides?.context ?? null
	);

	$effect(() => {
		const v = ctxOverride;
		if (!ctxDirty) ctxStr = v !== null ? String(v) : '';
	});

	let ctxError = $derived.by(() => {
		if (fieldText(ctxStr) === '') return '';
		const n = Number(ctxStr);
		return Number.isFinite(n) && n >= 1 ? '' : t('models.ctxOverrideInvalid');
	});

	// Without catalog options any common effort can be set by hand; keep a saved odd value visible.
	let reasoningOptions = $derived.by(() => {
		const opts = selectedCatalog?.reasoning_options?.length
			? selectedCatalog.reasoning_options
			: ['low', 'medium', 'high'];
		return reasoningEffort && !opts.includes(reasoningEffort) ? [...opts, reasoningEffort] : opts;
	});

	function formatContext(ctx: number): string {
		if (ctx >= 1_000_000) {
			const m = ctx / 1_000_000;
			return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
		}
		if (ctx >= 1000) {
			return `${Math.round(ctx / 1000)}K`;
		}
		return String(ctx);
	}

	// bind:value on a number input yields a number, or null once cleared, not the string it starts as.
	function fieldText(v: unknown): string {
		return v == null ? '' : String(v).trim();
	}

	function parseOptFloat(s: unknown): number | null {
		const trimmed = fieldText(s);
		if (!trimmed) return null;
		const n = Number(trimmed);
		return Number.isFinite(n) ? n : null;
	}

	function parseOptInt(s: unknown): number | null {
		const trimmed = fieldText(s);
		if (!trimmed) return null;
		const n = Number(trimmed);
		return Number.isFinite(n) ? Math.round(n) : null;
	}

	async function handleSave(e: SubmitEvent) {
		e.preventDefault();
		if (!name.trim() || !providerId || !modelId.trim()) return;
		if (maxOutError || ctxError) {
			advancedOpen = true;
			return;
		}
		saving = true;
		try {
			const payload = {
				name: name.trim(),
				provider_id: providerId,
				model_id: modelId.trim(),
				preset_id: presetId,
				temperature: tempUnsupported ? null : parseOptFloat(tempStr),
				top_p: parseOptFloat(topPStr),
				max_output_tokens: parseOptInt(maxOutStr),
				reasoning_effort: reasoningEffort,
				max_steps: Math.max(1, Math.min(50, Math.round(maxSteps) || 16)),
				review_enabled: reviewEnabled,
				state_extractor_enabled: stateExtractorEnabled
			};
			const ctxValue = parseOptInt(ctxStr);
			if (ctxDirty && ctxValue !== ctxOverride) {
				await api.patchProviderModel(providerId, payload.model_id, { context: ctxValue });
			}
			if (profile) {
				const updated = await api.patchProfile(profile.id, payload);
				onsaved(updated, false);
			} else {
				const created = await api.createProfile(payload);
				onsaved(created, true);
			}
			toast('ok', t('common.saved'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function setRole(role: 'default' | 'background') {
		if (!profile) return;
		try {
			const patch =
				role === 'default'
					? { default_profile_id: profile.id }
					: { background_profile_id: profile.id };
			const updated = await api.putSettings(patch);
			settingsStore.data = updated;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function confirmDelete() {
		if (!profile) return;
		try {
			await api.deleteProfile(profile.id);
			const id = profile.id;
			deleteConfirmOpen = false;
			ondeleted(id);
			toast('ok', t('common.deleted'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

<Sheet {open} title={profile ? t('models.editProfile') : t('models.newProfile')} {onclose}>
	<form id="profile-sheet-form" onsubmit={handleSave}>
		<Field label={t('models.profileName')}>
			<input type="text" bind:value={name} required />
		</Field>

		<Field label={t('models.provider')}>
			<select
				bind:value={providerId}
				onchange={() => {
					void fetchModelsForProvider(providerId);
				}}
			>
				{#each providers as p (p.id)}
					<option value={p.id}>{p.name}</option>
				{/each}
			</select>
		</Field>

		<Field
			label={t('models.model')}
			hint={loadingModels
				? t('models.loadingModels')
				: isAzure
					? t('models.azureDeploymentHint')
					: fallbackCatalog
						? t('models.modelCatalogFallback')
						: undefined}
		>
			<div class="combo">
				<input
					type="text"
					bind:value={modelId}
					placeholder={t('models.modelPlaceholder')}
					onfocus={() => {
						showDropdown = true;
						if (fallbackCatalog || providerModels.length === 0) {
							void queryCatalog(modelId);
						}
					}}
					oninput={onModelInput}
					onblur={() => {
						setTimeout(() => {
							showDropdown = false;
						}, 150);
					}}
					required
				/>
				{#if showDropdown && filteredOptions.length > 0}
					<div class="combo-list">
						{#each filteredOptions as opt (opt.id)}
							<button
								type="button"
								class="combo-item"
								onpointerdown={(e) => {
									e.preventDefault();
									modelId = opt.id;
									showDropdown = false;
								}}
							>
								<span class="combo-id">{opt.id}</span>
								{#if opt.catalog?.context}
									<span class="muted combo-ctx">{formatContext(opt.catalog.context)}</span>
								{/if}
							</button>
						{/each}
					</div>
				{/if}
			</div>

			{#if selectedCatalog}
				<div class="caps">
					{#if selectedCatalog.reasoning}
						<span class="cap">{t('models.capReasoning')}</span>
					{/if}
					{#if selectedCatalog.tool_call}
						<span class="cap">{t('models.capTool')}</span>
					{/if}
					{#if selectedCatalog.context > 0}
						<span class="cap">
							{t('models.capContext', { ctx: formatContext(selectedCatalog.context) })}
						</span>
					{/if}
					{#if selectedCatalog.cost_input !== null || selectedCatalog.cost_output !== null}
						<span class="cap">
							{t('models.capPrice', {
								input: selectedCatalog.cost_input ?? 0,
								output: selectedCatalog.cost_output ?? 0
							})}
						</span>
					{/if}
				</div>
			{/if}
		</Field>

		<Field label={t('models.preset')}>
			<select
				value={presetId === null ? '' : String(presetId)}
				onchange={(e) => {
					const v = (e.currentTarget as HTMLSelectElement).value;
					presetId = v ? Number(v) : null;
				}}
			>
				<option value="">{t('models.noPreset')}</option>
				{#if writingPresets.length > 0}
					<optgroup label={t('models.writingPresets')}>
						{#each writingPresets as pr (pr.id)}
							<option value={String(pr.id)}>{pr.name}</option>
						{/each}
					</optgroup>
				{/if}
				{#if backgroundPresets.length > 0}
					<optgroup label={t('models.backgroundPresets')}>
						{#each backgroundPresets as pr (pr.id)}
							<option value={String(pr.id)}>{pr.name}</option>
						{/each}
					</optgroup>
				{/if}
			</select>
		</Field>

		<h4 class="sec-title">{t('models.sectionAgent')}</h4>
		<div class="toggle-row">
			<span class="toggle-label">
				{t('models.reviewEnabled')}
				<HelpTip text={t('models.reviewHelp')} />
			</span>
			<Toggle checked={reviewEnabled} onchange={(v) => (reviewEnabled = v)} />
		</div>
		<div class="toggle-row">
			<span>{t('models.stateExtractorEnabled')}</span>
			<Toggle checked={stateExtractorEnabled} onchange={(v) => (stateExtractorEnabled = v)} />
		</div>

		<details class="advanced" bind:open={advancedOpen}>
			<summary class="advanced-summary">{t('models.sectionAdvanced')}</summary>
			<div class="advanced-body">
				<Field label={t('models.maxSteps')}>
					<input type="number" min="1" max="50" bind:value={maxSteps} />
				</Field>

				<div class="grid-two">
					<Field
						label={t('models.temperature')}
						hint={tempUnsupported ? t('models.temperatureUnsupported') : undefined}
					>
						<input
							type="number"
							step="0.05"
							min="0"
							max="2"
							placeholder={t('common.omitDefault')}
							disabled={tempUnsupported}
							bind:value={tempStr}
						/>
					</Field>
					<Field label={t('models.topP')}>
						<input
							type="number"
							step="0.05"
							min="0.01"
							max="1"
							placeholder={t('common.omitDefault')}
							bind:value={topPStr}
						/>
					</Field>
				</div>

				<div class="grid-two">
					<Field label={t('models.maxOutput')} error={maxOutError || undefined}>
						<input
							type="number"
							min="1"
							max={selectedCatalog?.output || undefined}
							placeholder={t('common.omitDefault')}
							bind:value={maxOutStr}
						/>
					</Field>
					<Field label={t('models.reasoningEffort')}>
						<select bind:value={reasoningEffort}>
							<option value="">{t('common.omitDefault')}</option>
							{#each reasoningOptions as opt (opt)}
								<option value={opt}>{opt}</option>
							{/each}
						</select>
					</Field>
				</div>

				<Field
					label={t('models.ctxOverride')}
					hint={t('models.ctxOverrideHint')}
					error={ctxError || undefined}
				>
					<input
						type="number"
						min="1"
						placeholder={ctxOverride === null && selectedCatalog?.context
							? formatContext(selectedCatalog.context)
							: t('common.omitDefault')}
						bind:value={ctxStr}
						oninput={() => (ctxDirty = true)}
					/>
				</Field>
			</div>
		</details>

		{#if profile}
			<div class="role-actions">
				{#if !usesBackgroundPreset}
					<button type="button" disabled={isDefault} onclick={() => setRole('default')}>
						{isDefault ? t('models.isDefault') : t('models.setDefault')}
					</button>
				{:else}
					<button type="button" disabled={isBackground} onclick={() => setRole('background')}>
						{isBackground ? t('models.isBackground') : t('models.setBackground')}
					</button>
				{/if}
			</div>
		{/if}
	</form>

	{#snippet footer()}
		{#if profile}
			<button type="button" class="danger delete-btn" onclick={() => (deleteConfirmOpen = true)}>
				{t('common.delete')}
			</button>
		{/if}
		<button type="button" onclick={onclose}>{t('common.cancel')}</button>
		<button
			type="submit"
			form="profile-sheet-form"
			class="primary"
			disabled={saving || !!maxOutError}
		>
			{saving ? t('common.saving') : t('common.save')}
		</button>
	{/snippet}
</Sheet>

<Modal
	open={deleteConfirmOpen && profile !== null}
	title={t('common.delete')}
	onclose={() => (deleteConfirmOpen = false)}
>
	{#if profile}
		<p>{t('models.deleteProfileConfirm', { name: profile.name })}</p>
	{/if}
	{#snippet footer()}
		<button type="button" onclick={() => (deleteConfirmOpen = false)}>{t('common.cancel')}</button>
		<button type="button" class="danger" onclick={confirmDelete}>
			{t('common.confirmDelete')}
		</button>
	{/snippet}
</Modal>

<style>
	.combo {
		position: relative;
	}

	.combo-list {
		position: absolute;
		left: 0;
		right: 0;
		top: calc(100% + 2px);
		max-height: 220px;
		overflow-y: auto;
		background: var(--surface-2);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		z-index: 30;
		display: flex;
		flex-direction: column;
	}

	.combo-item {
		border: none;
		border-radius: 0;
		justify-content: space-between;
		padding: 6px 10px;
		font-size: 13px;
		text-align: left;
	}

	.combo-id {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.combo-ctx {
		font-size: 11.5px;
		flex-shrink: 0;
	}

	.caps {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		margin-top: 6px;
	}

	.cap {
		font-size: 11.5px;
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.sec-title {
		margin: 14px 0 8px;
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}

	.grid-two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 10px;
	}

	.toggle-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 6px 0;
		border-bottom: 1px solid var(--line);
	}

	.advanced {
		margin-top: 14px;
	}

	.advanced-summary {
		cursor: pointer;
		list-style: none;
		font-size: 12px;
		font-weight: 600;
		color: var(--muted);
	}

	.advanced-summary::-webkit-details-marker {
		display: none;
	}

	.advanced-summary::before {
		content: '▸ ';
	}

	.advanced[open] .advanced-summary::before {
		content: '▾ ';
	}

	.advanced-summary:hover {
		color: var(--text);
	}

	.advanced-body {
		display: flex;
		flex-direction: column;
		gap: 10px;
		margin-top: 10px;
	}

	.toggle-label {
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}

	.role-actions {
		display: flex;
		gap: 8px;
		margin-top: 14px;
		flex-wrap: wrap;
	}

	.delete-btn {
		margin-right: auto;
	}
</style>
