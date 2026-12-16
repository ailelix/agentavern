<script lang="ts">
	import Field from '../../components/Field.svelte';
	import Modal from '../../components/Modal.svelte';
	import Sheet from '../../components/Sheet.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import {
		baseUrlAfterSourceChange,
		clearableSecretFields,
		CUSTOM_PROVIDER_SOURCES,
		getProviderSourceMeta,
		isCustomSource,
		NAMED_PROVIDER_SOURCES,
		sourceAllowsBaseUrl
	} from '../../lib/providerSources.ts';
	import type {
		Provider,
		ProviderConfig,
		ProviderSecretsInput,
		ProviderSource
	} from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		provider: Provider | null;
		onclose: () => void;
		onsaved: (prov: Provider) => void;
		ondeleted: (id: number) => void;
	}

	let { open, provider, onclose, onsaved, ondeleted }: Props = $props();

	const SINGLE_KEY_NAMED_SOURCES = new Set<ProviderSource>([
		'mistral',
		'xai',
		'deepseek',
		'cohere',
		'groq',
		'perplexity',
		'openrouter'
	]);

	let name = $state('');
	let source = $state<ProviderSource>('custom_openai_chat');
	let baseUrl = $state('');

	// Secret inputs (never pre-populated from server)
	let apiKey = $state('');
	let secretAccessKey = $state('');
	let sessionToken = $state('');
	let bearerToken = $state('');
	let serviceAccountJson = $state('');

	// Per-source config fields
	let station = $state<'intl' | 'cn'>('intl');
	let bedrockRegion = $state('us-east-1');
	let bedrockAuthMode = $state<'iam' | 'bearer'>('iam');
	let accessKeyId = $state('');
	let deploymentUrls = $state(false);
	let apiVersion = $state('2025-03-01-preview');
	let vertexProject = $state('');
	let vertexLocation = $state('us-central1');
	let vertexAuthMode = $state<'service_account' | 'adc'>('service_account');
	let cfAccountId = $state('');

	// Saved optional secrets the user asked to remove on save (see clearableSecretFields).
	let clearFields = $state<string[]>([]);

	let credError = $state('');
	let baseUrlError = $state('');
	let saving = $state(false);
	let deleteConfirmOpen = $state(false);

	let currentSourceMeta = $derived(getProviderSourceMeta(source));

	function clearSecrets() {
		apiKey = '';
		secretAccessKey = '';
		sessionToken = '';
		bearerToken = '';
		serviceAccountJson = '';
	}

	function resetConfigDefaults() {
		station = 'intl';
		bedrockRegion = 'us-east-1';
		bedrockAuthMode = 'iam';
		accessKeyId = '';
		deploymentUrls = false;
		apiVersion = '2025-03-01-preview';
		vertexProject = '';
		vertexLocation = 'us-central1';
		vertexAuthMode = 'service_account';
		cfAccountId = '';
	}

	$effect(() => {
		if (!open) return;
		credError = '';
		baseUrlError = '';
		clearSecrets();
		clearFields = [];

		if (provider) {
			name = provider.name;
			source = provider.source;
			baseUrl = provider.base_url;
			const cfg = provider.config ?? {};
			station = cfg.station === 'cn' ? 'cn' : 'intl';
			bedrockRegion = cfg.region || 'us-east-1';
			bedrockAuthMode = cfg.auth_mode === 'bearer' ? 'bearer' : 'iam';
			accessKeyId = cfg.access_key_id || '';
			deploymentUrls = Boolean(cfg.deployment_urls);
			apiVersion = cfg.api_version || '2025-03-01-preview';
			vertexProject = cfg.project || '';
			vertexLocation = cfg.location || 'us-central1';
			vertexAuthMode = cfg.auth_mode === 'adc' ? 'adc' : 'service_account';
			cfAccountId = cfg.account_id || '';
		} else {
			name = '';
			source = 'custom_openai_chat';
			baseUrl = getProviderSourceMeta('custom_openai_chat').defaultBaseUrl ?? '';
			resetConfigDefaults();
		}
	});

	function handleSourceChange(nextSource: ProviderSource) {
		baseUrl = baseUrlAfterSourceChange(source, nextSource, baseUrl);
		source = nextSource;
		credError = '';
		baseUrlError = '';
		clearFields = [];
		resetConfigDefaults();
	}

	function hasSavedSecret(field: string): boolean {
		return (
			provider !== null && provider.source === source && provider.secret_fields.includes(field)
		);
	}

	function canClear(field: string): boolean {
		return hasSavedSecret(field) && clearableSecretFields(source, buildConfig()).includes(field);
	}

	function toggleClear(field: string) {
		if (clearFields.includes(field)) {
			clearFields = clearFields.filter((f) => f !== field);
			return;
		}
		clearFields = [...clearFields, field];
		if (field === 'api_key') apiKey = '';
		if (field === 'session_token') sessionToken = '';
	}

	function savedSecretPlaceholder(field: string, emptyPlaceholder: string): string {
		if (clearFields.includes(field)) return t('models.secretWillClear');
		return hasSavedSecret(field) ? t('models.keySetPlaceholder') : emptyPlaceholder;
	}

	function hasRequiredSecretInput(): boolean {
		if (source === 'vertex') {
			return vertexAuthMode === 'adc' || serviceAccountJson.trim() !== '';
		}
		if (source === 'bedrock') {
			return bedrockAuthMode === 'bearer' ? bearerToken !== '' : secretAccessKey !== '';
		}
		return apiKey !== '';
	}

	function buildConfig(): ProviderConfig {
		switch (source) {
			case 'minimax':
				return { station };
			case 'bedrock':
				if (bedrockAuthMode === 'bearer') {
					return {
						region: bedrockRegion.trim() || 'us-east-1',
						auth_mode: 'bearer'
					};
				}
				return {
					region: bedrockRegion.trim() || 'us-east-1',
					auth_mode: 'iam',
					access_key_id: accessKeyId.trim()
				};
			case 'azure':
				return {
					deployment_urls: deploymentUrls,
					...(deploymentUrls ? { api_version: apiVersion.trim() || '2025-03-01-preview' } : {})
				};
			case 'vertex':
				return {
					project: vertexProject.trim(),
					location: vertexLocation.trim() || 'us-central1',
					auth_mode: vertexAuthMode
				};
			case 'cloudflare':
				return {
					account_id: cfAccountId.trim()
				};
			default:
				return {};
		}
	}

	function buildSecrets(): ProviderSecretsInput {
		if (source === 'vertex') {
			if (vertexAuthMode === 'service_account' && serviceAccountJson.trim() !== '') {
				return { service_account_json: serviceAccountJson.trim() };
			}
			return {};
		}
		if (source === 'bedrock') {
			if (bedrockAuthMode === 'bearer') {
				return bearerToken !== '' ? { bearer_token: bearerToken } : {};
			}
			const out: ProviderSecretsInput = {};
			if (secretAccessKey !== '') out.secret_access_key = secretAccessKey;
			if (sessionToken !== '') out.session_token = sessionToken;
			return out;
		}
		return apiKey !== '' ? { api_key: apiKey } : {};
	}

	async function handleSave(e: SubmitEvent) {
		e.preventDefault();
		credError = '';
		baseUrlError = '';

		const trimmedName = name.trim();
		if (!trimmedName) return;

		const trimmedBaseUrl = sourceAllowsBaseUrl(source) ? baseUrl.trim() : '';

		if ((isCustomSource(source) || source === 'azure') && trimmedBaseUrl === '') {
			baseUrlError = t('models.baseUrlRequired');
			return;
		}
		if (source === 'cloudflare' && cfAccountId.trim() === '' && trimmedBaseUrl === '') {
			baseUrlError = t('models.cfEndpointRequired');
			return;
		}
		if (source === 'bedrock' && bedrockAuthMode === 'iam' && accessKeyId.trim() === '') {
			return;
		}
		if (source === 'vertex' && vertexProject.trim() === '') {
			return;
		}

		if (source === 'vertex' && vertexAuthMode === 'service_account') {
			const trimmedSa = serviceAccountJson.trim();
			if (trimmedSa !== '') {
				try {
					const parsed = JSON.parse(trimmedSa) as { type?: unknown };
					if (!parsed || typeof parsed !== 'object' || parsed.type !== 'service_account') {
						credError = t('models.vertexSaInvalid');
						return;
					}
				} catch {
					credError = t('models.vertexSaInvalid');
					return;
				}
			}
		}

		const needsSecret = !(source === 'vertex' && vertexAuthMode === 'adc');
		// Clearing a custom relay's key is an explicit "no key" answer (keyless endpoint).
		const secretProvided =
			hasRequiredSecretInput() || (isCustomSource(source) && clearFields.includes('api_key'));

		if (provider) {
			const sourceChanged = source !== provider.source;
			const urlChanged = trimmedBaseUrl !== (provider.base_url || '').trim();
			const stationChanged =
				source === 'minimax' && station !== (provider.config?.station === 'cn' ? 'cn' : 'intl');
			const authModeChanged =
				(source === 'bedrock' &&
					bedrockAuthMode !== (provider.config?.auth_mode === 'bearer' ? 'bearer' : 'iam')) ||
				(source === 'vertex' &&
					vertexAuthMode !== (provider.config?.auth_mode === 'adc' ? 'adc' : 'service_account'));
			const sensitiveChanged = sourceChanged || urlChanged || stationChanged || authModeChanged;

			if (
				sensitiveChanged &&
				needsSecret &&
				(provider.has_secrets || authModeChanged || (sourceChanged && !isCustomSource(source))) &&
				!secretProvided
			) {
				credError = t('models.credentialsRequiredOnChange');
				return;
			}
		} else if (needsSecret && !isCustomSource(source) && !secretProvided) {
			credError = t('models.credentialsRequired');
			return;
		}

		const config = buildConfig();
		const secrets = buildSecrets();
		const hasEnteredSecrets = Object.keys(secrets).length > 0;
		const clearList = clearFields.filter((f) => clearableSecretFields(source, config).includes(f));

		saving = true;
		try {
			if (provider) {
				const updated = await api.patchProvider(provider.id, {
					name: trimmedName,
					source,
					...(sourceAllowsBaseUrl(source) ? { base_url: trimmedBaseUrl } : {}),
					config,
					...(hasEnteredSecrets ? { secrets } : {}),
					...(clearList.length > 0 ? { clear_secrets: clearList } : {})
				});
				onsaved(updated);
			} else {
				const created = await api.createProvider({
					name: trimmedName,
					source,
					...(sourceAllowsBaseUrl(source) ? { base_url: trimmedBaseUrl } : {}),
					config,
					...(hasEnteredSecrets ? { secrets } : {})
				});
				onsaved(created);
			}
			toast('ok', t('common.saved'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function confirmDelete() {
		if (!provider) return;
		try {
			await api.deleteProvider(provider.id);
			const id = provider.id;
			deleteConfirmOpen = false;
			ondeleted(id);
			toast('ok', t('common.deleted'));
			onclose();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

{#snippet clearButton(field: string)}
	{#if canClear(field)}
		<button type="button" class="clear-secret" onclick={() => toggleClear(field)}>
			{clearFields.includes(field) ? t('models.undoClearSecret') : t('models.clearSecret')}
		</button>
	{/if}
{/snippet}

<Sheet {open} title={provider ? t('models.editProvider') : t('models.newProvider')} {onclose}>
	<form id="provider-sheet-form" onsubmit={handleSave}>
		<Field label={t('models.providerName')}>
			<input type="text" bind:value={name} required />
		</Field>

		<Field label={t('models.providerSource')}>
			<select
				value={source}
				onchange={(e) =>
					handleSourceChange((e.currentTarget as HTMLSelectElement).value as ProviderSource)}
			>
				<optgroup label={t('models.sourceGroupCustom')}>
					{#each CUSTOM_PROVIDER_SOURCES as opt (opt.id)}
						<option value={opt.id}>{opt.label}</option>
					{/each}
				</optgroup>
				<optgroup label={t('models.sourceGroupNamed')}>
					{#each NAMED_PROVIDER_SOURCES as opt (opt.id)}
						<option value={opt.id}>{opt.label}</option>
					{/each}
				</optgroup>
			</select>
		</Field>

		{#if isCustomSource(source)}
			<Field label={t('models.providerBaseUrl')} error={baseUrlError || undefined}>
				<input
					type="text"
					bind:value={baseUrl}
					placeholder={currentSourceMeta.defaultBaseUrl ?? ''}
					required
				/>
			</Field>
			<Field
				label={t('models.providerKey')}
				hint={source === 'custom_openai_chat' ? t('models.customKeyOptionalHint') : undefined}
				error={credError || undefined}
			>
				<div class="secret-row">
					<input
						type="password"
						bind:value={apiKey}
						autocomplete="new-password"
						disabled={clearFields.includes('api_key')}
						placeholder={savedSecretPlaceholder('api_key', t('models.keyEmptyPlaceholder'))}
					/>
					{@render clearButton('api_key')}
				</div>
			</Field>
		{:else if SINGLE_KEY_NAMED_SOURCES.has(source)}
			<Field label={t('models.providerKey')} error={credError || undefined}>
				<input
					type="password"
					bind:value={apiKey}
					autocomplete="new-password"
					required={!provider}
					placeholder={hasSavedSecret('api_key')
						? t('models.keySetPlaceholder')
						: t('models.keyEmptyPlaceholder')}
				/>
			</Field>
		{:else if source === 'minimax'}
			<Field label={t('models.minimaxStation')}>
				<div class="pill-switch" role="radiogroup" aria-label={t('models.minimaxStation')}>
					<button
						type="button"
						role="radio"
						aria-checked={station === 'intl'}
						class="pill-option"
						class:active={station === 'intl'}
						onclick={() => {
							station = 'intl';
							credError = '';
						}}
					>
						{t('models.stationIntl')}
					</button>
					<button
						type="button"
						role="radio"
						aria-checked={station === 'cn'}
						class="pill-option"
						class:active={station === 'cn'}
						onclick={() => {
							station = 'cn';
							credError = '';
						}}
					>
						{t('models.stationCn')}
					</button>
				</div>
			</Field>
			<Field label={t('models.providerKey')} error={credError || undefined}>
				<input
					type="password"
					bind:value={apiKey}
					autocomplete="new-password"
					required={!provider}
					placeholder={hasSavedSecret('api_key')
						? t('models.keySetPlaceholder')
						: t('models.keyEmptyPlaceholder')}
				/>
			</Field>
		{:else if source === 'bedrock'}
			<Field label={t('models.authMode')}>
				<div class="pill-switch" role="radiogroup" aria-label={t('models.authMode')}>
					<button
						type="button"
						role="radio"
						aria-checked={bedrockAuthMode === 'iam'}
						class="pill-option"
						class:active={bedrockAuthMode === 'iam'}
						onclick={() => {
							bedrockAuthMode = 'iam';
							credError = '';
						}}
					>
						{t('models.bedrockAuthIam')}
					</button>
					<button
						type="button"
						role="radio"
						aria-checked={bedrockAuthMode === 'bearer'}
						class="pill-option"
						class:active={bedrockAuthMode === 'bearer'}
						onclick={() => {
							bedrockAuthMode = 'bearer';
							credError = '';
						}}
					>
						{t('models.bedrockAuthBearer')}
					</button>
				</div>
			</Field>
			<Field label={t('models.awsRegion')}>
				<input type="text" bind:value={bedrockRegion} placeholder="us-east-1" />
			</Field>
			{#if bedrockAuthMode === 'iam'}
				<Field label={t('models.awsAccessKeyId')}>
					<input type="text" bind:value={accessKeyId} required />
				</Field>
				<Field label={t('models.awsSecretAccessKey')} error={credError || undefined}>
					<input
						type="password"
						bind:value={secretAccessKey}
						autocomplete="new-password"
						required={!provider}
						placeholder={hasSavedSecret('secret_access_key')
							? t('models.keySetPlaceholder')
							: t('models.awsSecretEmptyPlaceholder')}
					/>
				</Field>
				<Field label={t('models.awsSessionToken')}>
					<div class="secret-row">
						<input
							type="password"
							bind:value={sessionToken}
							autocomplete="new-password"
							disabled={clearFields.includes('session_token')}
							placeholder={savedSecretPlaceholder('session_token', '')}
						/>
						{@render clearButton('session_token')}
					</div>
				</Field>
			{:else}
				<Field label={t('models.bedrockBearerToken')} error={credError || undefined}>
					<input
						type="password"
						bind:value={bearerToken}
						autocomplete="new-password"
						required={!provider}
						placeholder={hasSavedSecret('bearer_token')
							? t('models.keySetPlaceholder')
							: t('models.bedrockBearerEmptyPlaceholder')}
					/>
				</Field>
			{/if}
			<Field label={t('models.baseUrlOptional')} error={baseUrlError || undefined}>
				<input type="text" bind:value={baseUrl} />
			</Field>
		{:else if source === 'azure'}
			<Field label={t('models.azureEndpoint')} error={baseUrlError || undefined}>
				<input
					type="text"
					bind:value={baseUrl}
					placeholder="https://your-resource.openai.azure.com"
					required
				/>
			</Field>
			<Field label={t('models.providerKey')} error={credError || undefined}>
				<input
					type="password"
					bind:value={apiKey}
					autocomplete="new-password"
					required={!provider}
					placeholder={hasSavedSecret('api_key')
						? t('models.keySetPlaceholder')
						: t('models.keyEmptyPlaceholder')}
				/>
			</Field>
			<div class="toggle-row">
				<span>{t('models.azureDeploymentUrls')}</span>
				<Toggle
					checked={deploymentUrls}
					label={t('models.azureDeploymentUrls')}
					onchange={(v) => (deploymentUrls = v)}
				/>
			</div>
			{#if deploymentUrls}
				<Field label={t('models.azureApiVersion')}>
					<input type="text" bind:value={apiVersion} placeholder="2025-03-01-preview" />
				</Field>
			{/if}
		{:else if source === 'vertex'}
			<Field label={t('models.vertexProject')}>
				<input type="text" bind:value={vertexProject} required />
			</Field>
			<Field label={t('models.vertexLocation')}>
				<input type="text" bind:value={vertexLocation} placeholder="us-central1 / global" />
			</Field>
			<Field label={t('models.authMode')}>
				<div class="pill-switch" role="radiogroup" aria-label={t('models.authMode')}>
					<button
						type="button"
						role="radio"
						aria-checked={vertexAuthMode === 'service_account'}
						class="pill-option"
						class:active={vertexAuthMode === 'service_account'}
						onclick={() => {
							vertexAuthMode = 'service_account';
							credError = '';
						}}
					>
						{t('models.vertexAuthSa')}
					</button>
					<button
						type="button"
						role="radio"
						aria-checked={vertexAuthMode === 'adc'}
						class="pill-option"
						class:active={vertexAuthMode === 'adc'}
						onclick={() => {
							vertexAuthMode = 'adc';
							credError = '';
						}}
					>
						{t('models.vertexAuthAdc')}
					</button>
				</div>
			</Field>
			{#if vertexAuthMode === 'service_account'}
				<Field label={t('models.vertexSaJson')} error={credError || undefined}>
					<textarea
						rows="5"
						class="mono-textarea"
						bind:value={serviceAccountJson}
						required={!provider}
						placeholder={hasSavedSecret('service_account_json')
							? t('models.keySetPlaceholder')
							: t('models.vertexSaPlaceholder')}></textarea>
				</Field>
			{:else}
				<p class="adc-hint">{t('models.vertexAdcHint')}</p>
			{/if}
			<Field label={t('models.baseUrlOptional')} error={baseUrlError || undefined}>
				<input type="text" bind:value={baseUrl} />
			</Field>
		{:else if source === 'cloudflare'}
			<Field label={t('models.cfApiToken')} error={credError || undefined}>
				<input
					type="password"
					bind:value={apiKey}
					autocomplete="new-password"
					required={!provider}
					placeholder={hasSavedSecret('api_key')
						? t('models.keySetPlaceholder')
						: t('models.cfTokenEmptyPlaceholder')}
				/>
			</Field>
			<Field label={t('models.cfAccountId')}>
				<input type="text" bind:value={cfAccountId} />
			</Field>
			<Field
				label={t('models.baseUrlOptional')}
				hint={t('models.cfBaseUrlHint')}
				error={baseUrlError || undefined}
			>
				<input type="text" bind:value={baseUrl} />
			</Field>
		{/if}
	</form>

	{#snippet footer()}
		{#if provider}
			<button type="button" class="danger delete-btn" onclick={() => (deleteConfirmOpen = true)}>
				{t('common.delete')}
			</button>
		{/if}
		<button type="button" onclick={onclose}>{t('common.cancel')}</button>
		<button type="submit" form="provider-sheet-form" class="primary" disabled={saving}>
			{saving ? t('common.saving') : t('common.save')}
		</button>
	{/snippet}
</Sheet>

<Modal
	open={deleteConfirmOpen && provider !== null}
	title={t('common.delete')}
	onclose={() => (deleteConfirmOpen = false)}
>
	{#if provider}
		<p>{t('models.deleteProviderConfirm', { name: provider.name })}</p>
	{/if}
	{#snippet footer()}
		<button type="button" onclick={() => (deleteConfirmOpen = false)}>{t('common.cancel')}</button>
		<button type="button" class="danger" onclick={confirmDelete}>
			{t('common.confirmDelete')}
		</button>
	{/snippet}
</Modal>

<style>
	.pill-switch {
		display: inline-flex;
		align-items: center;
		padding: 2px;
		border: 1px solid var(--line);
		border-radius: 999px;
		background: var(--surface);
		gap: 2px;
	}

	.pill-option {
		border: none;
		border-radius: 999px;
		padding: 4px 12px;
		font-size: 12.5px;
		color: var(--muted);
		background: transparent;
	}

	.pill-option:hover:not(:disabled) {
		border-color: transparent;
		background: var(--surface-2);
		color: var(--text);
	}

	.pill-option.active {
		background: var(--accent);
		color: var(--on-accent);
		font-weight: 600;
	}

	.pill-option.active:hover:not(:disabled) {
		background: var(--accent-hover);
		color: var(--on-accent);
	}

	.toggle-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 8px 0;
		margin-bottom: 12px;
		border-bottom: 1px solid var(--line);
		font-size: 13px;
	}

	.secret-row {
		display: flex;
		gap: 6px;
	}

	.secret-row input {
		flex: 1;
		min-width: 0;
	}

	.clear-secret {
		flex-shrink: 0;
		font-size: 12.5px;
	}

	.mono-textarea {
		font-family: var(--font-mono);
		font-size: 12.5px;
		line-height: 1.45;
	}

	.adc-hint {
		margin: -4px 0 12px;
		font-size: 12px;
		color: var(--muted);
	}

	.delete-btn {
		margin-right: auto;
	}
</style>
