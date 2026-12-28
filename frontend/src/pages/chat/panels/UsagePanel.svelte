<script lang="ts">
	import BreakdownBar from '../../../components/BreakdownBar.svelte';
	import { formatCostWithSource, formatPercent } from '../../../format.ts';
	import { formatNumber, t } from '../../../i18n/index.ts';
	import { formatCompactTokens, sumTokenUsage } from '../../../lib/tokenBreakdown.ts';
	import type { ChatUsage } from '../../../lib/types.ts';

	interface Props {
		usageData: ChatUsage | null;
	}

	let { usageData }: Props = $props();

	function kindLabel(kind: string): string {
		switch (kind) {
			case 'turn':
				return t('usage.kind.turn');
			case 'polish':
				return t('usage.kind.polish');
			case 'fix':
				return t('usage.kind.fix');
			case 'compaction':
				return t('usage.kind.compaction');
			case 'memory_update':
				return t('usage.kind.memory_update');
			case 'state_extract':
				return t('usage.kind.state_extract');
			case 'user_profile':
				return t('usage.kind.user_profile');
			default:
				return kind || '—';
		}
	}
</script>

<div class="panel-inner">
	{#if !usageData || (usageData.totals.runs === 0 && !usageData.context)}
		<p class="muted empty">{t('usage.emptyChat')}</p>
	{:else}
		<section class="sec">
			<h4>{t('usage.currentContext')}</h4>
			{#if usageData.context}
				{@const ctx = usageData.context}
				{@const bd = ctx.breakdown}
				<div class="ctx-meta">
					<span class="ctx-floor muted">#{ctx.floor}</span>
					<span class="ctx-model">{ctx.model || '—'}</span>
					{#if !bd.exact}
						<span class="est-badge">{t('usage.estimated')}</span>
					{/if}
				</div>

				<BreakdownBar categories={bd.categories} />

				<div class="window-box">
					<div class="window-head">
						<span class="muted">{t('usage.windowUsage')}</span>
						<span class="mono">
							{#if ctx.context_window}
								{t('usage.windowKnown', {
									used: formatNumber(bd.prompt_tokens),
									window: formatNumber(ctx.context_window)
								})}
							{:else}
								{t('usage.windowUnknown', { used: formatNumber(bd.prompt_tokens) })}
							{/if}
						</span>
					</div>
					{#if ctx.context_window && ctx.context_window > 0}
						{@const pct = Math.min(100, (bd.prompt_tokens / ctx.context_window) * 100)}
						<div class="window-track" aria-hidden="true">
							<div class="window-fill" style="width: {pct.toFixed(1)}%;"></div>
						</div>
					{/if}
					{#if ctx.compaction_trigger && ctx.compaction_trigger > 0}
						{@const hist = bd.categories.history ?? 0}
						<p class="muted compact-note">
							{#if hist >= ctx.compaction_trigger}
								{t('usage.insightCompactionSoon')}
							{:else}
								{t('usage.insightCompactionDist', {
									n: formatCompactTokens(ctx.compaction_trigger - hist)
								})}
							{/if}
						</p>
					{/if}
				</div>
			{:else}
				<p class="muted empty">{t('usage.noContext')}</p>
			{/if}
		</section>

		<section class="sec">
			<div class="sec-head">
				<h4>{t('usage.chatTotals')}</h4>
				<span class="muted scope-note">{t('usage.totalsScope')}</span>
			</div>
			<div class="stat-grid">
				<div class="stat-item">
					<span class="stat-label muted">{t('usage.totalCost')}</span>
					<strong class="stat-val mono">
						{usageData.totals.cost_usd !== null
							? formatCostWithSource(usageData.totals.cost_usd, usageData.totals.cost_source)
							: '—'}
					</strong>
				</div>
				<div class="stat-item">
					<span class="stat-label muted">{t('usage.totalTokens')}</span>
					<strong class="stat-val mono">
						{formatNumber(sumTokenUsage(usageData.totals.usage))}
					</strong>
				</div>
				<div class="stat-item">
					<span class="stat-label muted">{t('usage.cacheHitRate')}</span>
					<strong class="stat-val mono">
						{usageData.totals.cache_hit_rate !== null
							? formatPercent(usageData.totals.cache_hit_rate)
							: '—'}
					</strong>
				</div>
				<div class="stat-item">
					<span class="stat-label muted">{t('usage.turnsCount')}</span>
					<strong class="stat-val mono">{formatNumber(usageData.totals.turns)}</strong>
				</div>
			</div>
		</section>

		{#if usageData.by_model.length > 0}
			<section class="sec">
				<h4>{t('usage.byModel')}</h4>
				<ul class="model-list">
					{#each usageData.by_model as m (m.model)}
						<li class="model-row">
							<div class="model-main">
								<span class="model-name">{m.model || '—'}</span>
								<span class="muted model-meta">
									{t('usage.modelMeta', {
										turns: formatNumber(m.turns),
										tokens: formatNumber(sumTokenUsage(m.usage))
									})}
								</span>
							</div>
							<span class="model-cost mono">
								{m.cost_usd !== null ? formatCostWithSource(m.cost_usd, m.cost_source) : '—'}
							</span>
						</li>
					{/each}
				</ul>
			</section>
		{/if}

		{#if usageData.by_kind.length > 0}
			<section class="sec">
				<h4>{t('usage.byKind')}</h4>
				<ul class="model-list">
					{#each usageData.by_kind as k (k.kind)}
						<li class="model-row">
							<div class="model-main">
								<span class="model-name">{kindLabel(k.kind)}</span>
								<span class="muted model-meta">
									{t('usage.kindMeta', {
										runs: formatNumber(k.runs),
										tokens: formatNumber(sumTokenUsage(k.usage))
									})}
								</span>
							</div>
							<span class="model-cost mono">
								{k.cost_usd !== null ? formatCostWithSource(k.cost_usd, k.cost_source) : '—'}
							</span>
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</div>

<style>
	.panel-inner {
		display: flex;
		flex-direction: column;
		gap: 16px;
		font-size: 12.5px;
	}

	.sec {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.sec-head {
		display: flex;
		align-items: baseline;
		justify-content: space-between;
		gap: 8px;
	}

	.sec h4 {
		margin: 0;
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}

	.scope-note {
		font-size: 11px;
	}

	.empty {
		margin: 0;
		font-size: 12.5px;
	}

	.ctx-meta {
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: 12px;
	}

	.ctx-model {
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.est-badge {
		font-size: 11px;
		padding: 0 5px;
		border-radius: var(--radius);
		border: 1px solid var(--line);
		color: var(--muted);
		flex-shrink: 0;
	}

	.window-box {
		display: flex;
		flex-direction: column;
		gap: 5px;
		margin-top: 2px;
	}

	.window-head {
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: 8px;
		font-size: 12px;
	}

	.window-track {
		height: 6px;
		border-radius: 999px;
		background: var(--surface);
		border: 1px solid var(--line);
		overflow: hidden;
	}

	.window-fill {
		height: 100%;
		border-radius: 999px;
		background: var(--accent);
	}

	.compact-note {
		margin: 0;
		font-size: 11.5px;
	}

	.stat-grid {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 8px;
	}

	.stat-item {
		padding: 8px 10px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
		display: flex;
		flex-direction: column;
		gap: 2px;
	}

	.stat-label {
		font-size: 11px;
	}

	.stat-val {
		font-size: 13px;
		color: var(--text);
	}

	.model-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.model-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 6px 8px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
	}

	.model-main {
		display: flex;
		flex-direction: column;
		min-width: 0;
	}

	.model-name {
		color: var(--text);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.model-meta {
		font-size: 11px;
	}

	.model-cost {
		color: var(--text);
		flex-shrink: 0;
	}

	.mono {
		font-family: var(--font-mono);
		font-variant-numeric: tabular-nums;
	}
</style>
