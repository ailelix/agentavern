<script lang="ts">
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { ProviderModelItem, ProviderModelOverrides } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		providerId: number;
		models: ProviderModelItem[];
		onchange: (next: ProviderModelItem) => void;
	}

	let { providerId, models, onchange }: Props = $props();

	type FieldKey = keyof ProviderModelOverrides;
	const FIELDS: Array<{ key: FieldKey; label: string; int: boolean }> = [
		{ key: 'context', label: 'models.ctxWindow', int: true },
		{ key: 'output', label: 'models.maxOutputCap', int: true },
		{ key: 'cost_input', label: 'models.priceInput', int: false },
		{ key: 'cost_output', label: 'models.priceOutput', int: false },
		{ key: 'cost_cache_read', label: 'models.priceCacheRead', int: false },
		{ key: 'cost_cache_write', label: 'models.priceCacheWrite', int: false }
	];

	let filter = $state('');
	let openId = $state<string | null>(null);

	let shown = $derived.by(() => {
		const q = filter.trim().toLowerCase();
		return q ? models.filter((m) => m.id.toLowerCase().includes(q)) : models;
	});

	function isOverridden(m: ProviderModelItem): boolean {
		return Boolean(m.overrides && Object.values(m.overrides).some((v) => v !== null));
	}

	function formatCtx(n: number): string {
		if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(1)}M`;
		if (n >= 1000) return `${Math.round(n / 1000)}K`;
		return String(n);
	}

	async function save(m: ProviderModelItem, patch: Partial<ProviderModelOverrides>) {
		try {
			onchange(await api.patchProviderModel(providerId, m.id, patch));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function commitField(m: ProviderModelItem, key: FieldKey, int: boolean, raw: string) {
		const trimmed = raw.trim();
		const current = m.overrides?.[key] ?? null;
		let next: number | null = null;
		if (trimmed !== '') {
			const n = Number(trimmed);
			if (!Number.isFinite(n) || n < 0) return;
			next = int ? Math.round(n) : n;
		}
		if (next === current) return;
		void save(m, { [key]: next });
	}

	function resetAll(m: ProviderModelItem) {
		const patch: Partial<ProviderModelOverrides> = {};
		for (const f of FIELDS) patch[f.key] = null;
		void save(m, patch);
	}
</script>

<div class="pm">
	{#if models.length === 0}
		<p class="muted empty">{t('models.noModelsCached')}</p>
	{:else}
		{#if models.length > 8}
			<input
				class="filter"
				type="search"
				placeholder={t('models.filterModels')}
				bind:value={filter}
			/>
		{/if}
		<ul class="pm-list">
			{#each shown as m (m.id)}
				<li class="pm-item" class:open={openId === m.id}>
					<button
						type="button"
						class="pm-row"
						onclick={() => (openId = openId === m.id ? null : m.id)}
					>
						<span class="pm-id">{m.id}</span>
						{#if isOverridden(m)}
							<span class="badge accent">{t('models.overridden')}</span>
						{/if}
						{#if m.catalog?.context}
							<span class="muted pm-ctx">
								{t('models.capContext', { ctx: formatCtx(m.catalog.context) })}
							</span>
						{/if}
					</button>
					{#if openId === m.id}
						<div class="pm-edit">
							<div class="grid">
								{#each FIELDS as f (f.key)}
									<label class="cell">
										<span class="muted lbl">{t(f.label)}</span>
										<input
											type="number"
											min="0"
											step={f.int ? '1' : 'any'}
											placeholder={t('common.omitDefault')}
											value={m.overrides?.[f.key] ?? ''}
											onchange={(e) =>
												commitField(m, f.key, f.int, (e.currentTarget as HTMLInputElement).value)}
										/>
									</label>
								{/each}
							</div>
							{#if isOverridden(m)}
								<div class="pm-foot">
									<button type="button" class="mini" onclick={() => resetAll(m)}>
										{t('models.resetModel')}
									</button>
								</div>
							{/if}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</div>

<style>
	.pm {
		padding: 4px 0 10px 22px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.empty {
		margin: 0;
		font-size: 12.5px;
	}

	.filter {
		max-width: 320px;
		padding: 4px 8px;
		font-size: 12.5px;
	}

	.pm-list {
		list-style: none;
		margin: 0;
		padding: 0;
		max-height: 420px;
		overflow-y: auto;
		border-left: 1px solid var(--line);
	}

	.pm-row {
		width: 100%;
		border: none;
		border-radius: 0;
		background: transparent;
		justify-content: flex-start;
		gap: 8px;
		padding: 5px 10px;
		font-size: 12.5px;
		text-align: left;
	}

	.pm-row:hover,
	.pm-item.open .pm-row {
		background: var(--surface);
	}

	.pm-id {
		font-family: var(--mono, monospace);
		word-break: break-all;
	}

	.pm-ctx {
		margin-left: auto;
		white-space: nowrap;
		font-size: 11.5px;
	}

	.pm-edit {
		padding: 8px 10px 12px;
		background: var(--surface);
	}

	.grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(140px, 1fr));
		gap: 8px;
	}

	.cell {
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.lbl {
		font-size: 11.5px;
	}

	.cell input {
		padding: 4px 8px;
		font-size: 12.5px;
	}

	.pm-foot {
		margin-top: 8px;
		display: flex;
		justify-content: flex-end;
	}

	.mini {
		padding: 2px 8px;
		font-size: 11.5px;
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
</style>
