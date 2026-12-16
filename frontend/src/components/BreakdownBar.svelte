<script lang="ts">
	import { formatNumber, t } from '../i18n/index.ts';
	import { categoryLabel, formatPct, segments } from '../lib/tokenBreakdown.ts';

	interface Props {
		categories: Record<string, number>;
	}

	let { categories }: Props = $props();

	let segs = $derived(segments(categories));
</script>

{#if segs.length === 0}
	<p class="empty-note">{t('usage.emptyBreakdown')}</p>
{:else}
	<div class="breakdown">
		<div class="bar" role="img" aria-label={segs.map((s) => categoryLabel(s.key)).join(' / ')}>
			{#each segs as seg (seg.key)}
				{@const label = t('usage.segmentTooltip', {
					name: categoryLabel(seg.key),
					tokens: formatNumber(seg.tokens),
					pct: formatPct(seg.share)
				})}
				<button
					type="button"
					class="seg"
					style="flex: {seg.tokens} 1 0%; background: {seg.color};"
					title={label}
					aria-label={label}
				></button>
			{/each}
		</div>

		<ul class="legend">
			{#each segs as seg (seg.key)}
				<li class="row">
					<span class="swatch" style="background: {seg.color};" aria-hidden="true"></span>
					<span class="name">{categoryLabel(seg.key)}</span>
					<span class="tokens">{formatNumber(seg.tokens)}</span>
					<span class="pct">{formatPct(seg.share)}</span>
				</li>
			{/each}
		</ul>
	</div>
{/if}

<style>
	.empty-note {
		margin: 0;
		font-size: 0.85em;
		color: var(--muted);
	}

	.breakdown {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.bar {
		display: flex;
		align-items: stretch;
		gap: 2px;
		height: 8px;
		width: 100%;
		border-radius: 999px;
		overflow: hidden;
		background: var(--surface);
	}

	.seg {
		min-width: 2px;
		height: 100%;
		padding: 0;
		border: none;
		border-radius: 0;
		cursor: default;
		outline: none;
	}

	.seg:hover:not(:disabled) {
		border: none;
	}

	.seg:focus-visible {
		box-shadow: inset 0 0 0 1px var(--text);
	}

	.legend {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 5px;
	}

	.row {
		display: grid;
		grid-template-columns: 8px 1fr auto 42px;
		align-items: center;
		gap: 8px;
		font-size: 0.85em;
		line-height: 1.4;
	}

	.swatch {
		width: 8px;
		height: 8px;
		border-radius: 2px;
	}

	.name {
		color: var(--text);
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.tokens {
		color: var(--text);
		font-family: var(--font-mono);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}

	.pct {
		color: var(--muted);
		font-family: var(--font-mono);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}
</style>
