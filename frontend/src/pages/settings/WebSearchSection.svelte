<script lang="ts">
	import Field from '../../components/Field.svelte';
	import Icon from '../../components/Icon.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { AppSettings, WikiSite } from '../../lib/types.ts';
	import { settingsStore } from '../../stores/settings.svelte.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	let contact = $state(settingsStore.data.web_contact ?? '');
	let adding = $state(false);
	let newName = $state('');
	let newURL = $state('');
	let saving = $state(false);

	let enabled = $derived(settingsStore.data.web_search_enabled);
	let sites = $derived(settingsStore.data.wiki_sites ?? []);
	let builtinSites = $derived(sites.filter((s) => s.builtin));
	let customSites = $derived(sites.filter((s) => !s.builtin));

	$effect(() => {
		contact = settingsStore.data.web_contact ?? '';
	});

	async function savePatch(patch: Partial<AppSettings>): Promise<boolean> {
		saving = true;
		try {
			settingsStore.data = await api.putSettings(patch);
			return true;
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
			contact = settingsStore.data.web_contact ?? '';
			return false;
		} finally {
			saving = false;
		}
	}

	function commitContact() {
		const trimmed = contact.trim();
		if (trimmed === (settingsStore.data.web_contact ?? '')) {
			contact = trimmed;
			return;
		}
		void savePatch({ web_contact: trimmed });
	}

	function toggleSite(site: WikiSite, nextEnabled: boolean) {
		const next = sites.map((s) => (s.id === site.id ? { ...s, enabled: nextEnabled } : s));
		void savePatch({ wiki_sites: next });
	}

	function removeSite(site: WikiSite) {
		const next = sites.filter((s) => s.id !== site.id);
		void savePatch({ wiki_sites: next });
	}

	function validateCustomSite(name: string, rawURL: string): string | null {
		if (!name) return t('settings.webSiteNameRequired');
		let parsed: URL;
		try {
			parsed = new URL(rawURL);
		} catch {
			return t('settings.webSiteUrlInvalid');
		}
		if (parsed.protocol !== 'https:') {
			return t('settings.webSiteUrlHttps');
		}
		if (!parsed.pathname.toLowerCase().endsWith('api.php')) {
			return t('settings.webSiteUrlApiPhp');
		}
		return null;
	}

	async function addSite(e: SubmitEvent) {
		e.preventDefault();
		const name = newName.trim();
		const apiURL = newURL.trim();
		const errMsg = validateCustomSite(name, apiURL);
		if (errMsg) {
			toast('error', errMsg);
			return;
		}
		const next: WikiSite[] = [
			...sites,
			{
				id: '',
				name,
				api_url: apiURL,
				enabled: true,
				builtin: false
			}
		];
		const ok = await savePatch({ wiki_sites: next });
		if (ok) {
			newName = '';
			newURL = '';
			adding = false;
			toast('ok', t('common.saved'));
		}
	}
</script>

<section id="sec-web-search" class="group">
	<h2>{t('settings.secWebSearch')}</h2>

	<div class="switch-row">
		<div class="switch-text">
			<span class="switch-label">{t('settings.webSearchEnabled')}</span>
			<p class="muted note">{t('settings.webSearchDesc')}</p>
		</div>
		<Toggle
			checked={enabled}
			label={t('settings.webSearchEnabled')}
			onchange={(v) => savePatch({ web_search_enabled: v })}
		/>
	</div>

	<Field label={t('settings.webContact')}>
		<input
			type="text"
			maxlength="200"
			placeholder={t('settings.webContactPlaceholder')}
			bind:value={contact}
			onchange={commitContact}
		/>
	</Field>

	<div class="sub-block">
		<div class="group-head">
			<span class="sub-label muted">{t('settings.wikiSites')}</span>
			<button type="button" onclick={() => (adding = !adding)}>
				<Icon name="plus" size={14} />
				<span>{t('settings.addWikiSite')}</span>
			</button>
		</div>

		{#if adding}
			<form class="box-form" onsubmit={addSite}>
				<div class="add-grid">
					<Field label={t('settings.wikiSiteName')}>
						<input
							type="text"
							placeholder={t('settings.wikiSiteNamePlaceholder')}
							bind:value={newName}
							required
						/>
					</Field>
					<Field label={t('settings.wikiSiteUrl')}>
						<input
							type="url"
							placeholder={t('settings.wikiSiteUrlPlaceholder')}
							bind:value={newURL}
							required
						/>
					</Field>
				</div>
				<div class="btn-group row-end">
					<button type="button" onclick={() => (adding = false)}>
						{t('common.cancel')}
					</button>
					<button type="submit" class="primary" disabled={saving}>
						{t('common.create')}
					</button>
				</div>
			</form>
		{/if}

		<div class="site-list">
			{#each builtinSites as site (site.id)}
				<div class="site-row">
					<div class="site-info">
						<strong>{site.name}</strong>
						<span class="muted site-url">{site.api_url}</span>
					</div>
					<Toggle
						checked={site.enabled}
						label={site.name}
						onchange={(v) => toggleSite(site, v)}
					/>
				</div>
			{/each}

			{#each customSites as site (site.id)}
				<div class="site-row">
					<div class="site-info">
						<div class="site-title">
							<strong>{site.name}</strong>
							<span class="badge">{t('settings.wikiSiteCustomBadge')}</span>
						</div>
						<span class="muted site-url">{site.api_url}</span>
					</div>
					<div class="site-actions">
						<Toggle
							checked={site.enabled}
							label={site.name}
							onchange={(v) => toggleSite(site, v)}
						/>
						<button type="button" class="danger" onclick={() => removeSite(site)}>
							{t('common.delete')}
						</button>
					</div>
				</div>
			{/each}
		</div>
	</div>
</section>

<style>
	.group {
		border-top: 1px solid var(--line);
		padding-top: 18px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.group h2 {
		margin: 0 0 2px;
		font-size: 16px;
	}

	.switch-row {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		gap: 12px;
	}

	.switch-text {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}

	.switch-label {
		font-weight: 500;
	}

	.note {
		margin: 0;
		font-size: 12px;
	}

	.sub-block {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.group-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.sub-label {
		font-size: 13px;
		font-weight: 500;
	}

	.box-form {
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 12px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--bg-soft);
	}

	.add-grid {
		display: grid;
		grid-template-columns: minmax(140px, 1fr) minmax(240px, 2fr);
		gap: 10px;
	}

	.row-end {
		display: flex;
		justify-content: flex-end;
	}

	.btn-group {
		display: flex;
		gap: 8px;
	}

	.site-list {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.site-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 10px 12px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--bg-soft);
	}

	.site-info {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
		flex: 1;
	}

	.site-title {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.badge {
		font-size: 11px;
		color: var(--muted);
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: 999px;
	}

	.site-url {
		font-size: 12px;
		font-family: var(--font-mono);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.site-actions {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-shrink: 0;
	}

	@media (max-width: 767px) {
		.add-grid {
			grid-template-columns: 1fr;
		}
	}
</style>
