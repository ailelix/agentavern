<script lang="ts">
	import Field from '../../components/Field.svelte';
	import Modal from '../../components/Modal.svelte';
	import Sheet from '../../components/Sheet.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { Provider, ProviderType } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		provider: Provider | null;
		catalogSources: string[];
		onclose: () => void;
		onsaved: (prov: Provider) => void;
		ondeleted: (id: number) => void;
	}

	let { open, provider, catalogSources, onclose, onsaved, ondeleted }: Props = $props();

	const DEFAULT_SOURCES = ['deepseek', 'openai', 'anthropic', 'google', 'openrouter'];

	let name = $state('');
	let type = $state<ProviderType>('openai_chat');
	let source = $state('');
	let baseUrl = $state('');
	let apiKey = $state('');
	let keyError = $state('');
	let saving = $state(false);
	let deleteConfirmOpen = $state(false);

	let sourceOptions = $derived.by(() => {
		const set = new Set([...DEFAULT_SOURCES, ...catalogSources]);
		if (source && !set.has(source)) set.add(source);
		return Array.from(set).sort();
	});

	$effect(() => {
		if (!open) return;
		keyError = '';
		apiKey = '';
		if (provider) {
			name = provider.name;
			type = provider.type;
			source = provider.source;
			baseUrl = provider.base_url;
		} else {
			name = '';
			type = 'openai_chat';
			source = '';
			baseUrl = '';
		}
	});

	async function handleSave(e: SubmitEvent) {
		e.preventDefault();
		keyError = '';
		if (!name.trim()) return;

		if (provider) {
			const urlChanged = baseUrl.trim() !== provider.base_url.trim();
			if (urlChanged && apiKey.trim() === '') {
				keyError = t('models.keyRequiredOnUrlChange');
				return;
			}
		}

		saving = true;
		try {
			if (provider) {
				const updated = await api.patchProvider(provider.id, {
					name: name.trim(),
					type,
					source,
					base_url: baseUrl.trim(),
					...(apiKey !== '' ? { api_key: apiKey } : {})
				});
				onsaved(updated);
			} else {
				const created = await api.createProvider({
					name: name.trim(),
					type,
					source,
					base_url: baseUrl.trim(),
					api_key: apiKey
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

<Sheet
	{open}
	title={provider ? t('models.editProvider') : t('models.newProvider')}
	{onclose}
>
	<form id="provider-sheet-form" onsubmit={handleSave}>
		<Field label={t('models.providerName')}>
			<input type="text" bind:value={name} required />
		</Field>

		<Field label={t('models.providerType')}>
			<select bind:value={type}>
				<option value="openai_chat">openai_chat</option>
				<option value="openai_responses">openai_responses</option>
				<option value="anthropic">anthropic</option>
				<option value="gemini">gemini</option>
			</select>
		</Field>

		<Field label={t('models.providerSource')}>
			<select bind:value={source}>
				<option value="">{t('models.sourceCustom')}</option>
				{#each sourceOptions as s (s)}
					<option value={s}>{s}</option>
				{/each}
			</select>
		</Field>

		<Field label={t('models.providerBaseUrl')}>
			<input type="text" bind:value={baseUrl} placeholder="https://api.openai.com/v1" />
		</Field>

		<Field label={t('models.providerKey')} error={keyError || undefined}>
			<input
				type="password"
				bind:value={apiKey}
				autocomplete="new-password"
				placeholder={provider?.has_key ? t('models.keySetPlaceholder') : t('models.keyEmptyPlaceholder')}
			/>
		</Field>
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
		<button type="button" class="danger" onclick={confirmDelete}>{t('common.confirmDelete')}</button>
	{/snippet}
</Modal>

<style>
	.delete-btn {
		margin-right: auto;
	}
</style>
