<script lang="ts">
	import {
		cacheRate,
		formatCostWithSource,
		formatDuration,
		formatPercent,
		formatTps
	} from '../../format.ts';
	import { formatNumber, t } from '../../i18n/index.ts';
	import type { MessageMetrics } from '../../lib/types.ts';
	import { appearance } from '../../stores/settings.svelte.ts';

	interface Props {
		metrics: MessageMetrics | null;
		charCount: number;
	}

	let { metrics, charCount }: Props = $props();

	let items = $derived.by(() => {
		if (!metrics) return [];
		const s = appearance.stats;
		const list: string[] = [];

		if (s.profile) {
			const label = metrics.profile_name || metrics.model;
			if (label) list.push(label);
		}
		if (s.chars) {
			list.push(t('chat.charsCount', { count: formatNumber(charCount) }));
		}
		if (s.duration && metrics.duration_ms > 0) {
			list.push(formatDuration(metrics.duration_ms));
		}
		if (s.ttft && metrics.ttft_ms !== null) {
			list.push(`TTFT ${formatDuration(metrics.ttft_ms)}`);
		}
		if (s.tps && metrics.tps !== null) {
			list.push(formatTps(metrics.tps));
		}
		if (s.cacheRate) {
			const rate = cacheRate(metrics.usage);
			if (rate !== null) {
				list.push(t('chat.cacheHitLabel', { rate: formatPercent(rate) }));
			}
		}
		if (s.cost && metrics.cost_usd !== null) {
			list.push(formatCostWithSource(metrics.cost_usd, metrics.cost_source));
		}
		return list;
	});
</script>

{#if items.length > 0}
	<span class="stats-line muted">{items.join(' · ')}</span>
{/if}

<style>
	.stats-line {
		font-size: 11.5px;
		line-height: 1.4;
		word-break: break-word;
	}
</style>
