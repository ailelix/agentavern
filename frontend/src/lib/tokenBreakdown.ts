import { formatNumber, t } from '../i18n/index.ts';
import type { ChatUsage, TokenUsage } from './types.ts';

export const SECTION_KEYS = [
	'system',
	'character',
	'lore',
	'memory',
	'history',
	'state',
	'tools',
	'other'
] as const;

export interface BreakdownSegment {
	key: string;
	tokens: number;
	share: number;
	color: string;
}

export function categoryLabel(key: string): string {
	return t(`usage.cat.${key}`);
}

export function segments(categories: Record<string, number>): BreakdownSegment[] {
	const entries: Array<{ key: string; tokens: number; color: string }> = [];
	let total = 0;

	for (const [key, raw] of Object.entries(categories ?? {})) {
		const val = Number(raw);
		if (!Number.isFinite(val) || val <= 0) continue;
		const idx = (SECTION_KEYS as readonly string[]).indexOf(key);
		const colorIdx = idx >= 0 ? idx + 1 : SECTION_KEYS.length;
		total += val;
		entries.push({ key, tokens: val, color: `var(--chart-${colorIdx})` });
	}

	if (total <= 0) return [];

	entries.sort((a, b) => {
		if (b.tokens !== a.tokens) return b.tokens - a.tokens;
		return (
			(SECTION_KEYS as readonly string[]).indexOf(a.key) -
			(SECTION_KEYS as readonly string[]).indexOf(b.key)
		);
	});

	return entries.map((e) => ({
		key: e.key,
		tokens: e.tokens,
		share: e.tokens / total,
		color: e.color
	}));
}

export function sumTokenUsage(u: TokenUsage | null | undefined): number {
	if (!u) return 0;
	return (u.input ?? 0) + (u.output ?? 0) + (u.cache_read ?? 0) + (u.cache_write ?? 0) + (u.reasoning ?? 0);
}

export function formatCompactTokens(n: number): string {
	if (!Number.isFinite(n) || n <= 0) return '0';
	if (n >= 1000) {
		const k = n / 1000;
		const rounded = k >= 10 ? Math.round(k).toString() : k.toFixed(1).replace(/\.0$/, '');
		return `${rounded}k`;
	}
	return formatNumber(Math.round(n));
}

export function formatPct(ratio: number): string {
	return `${Math.round(ratio * 100)}%`;
}

export function usageInsights(u: ChatUsage): string[] {
	const insights: string[] = [];

	if (u.context) {
		const segs = segments(u.context.breakdown.categories);
		if (segs.length > 0 && segs[0].share >= 0.4) {
			insights.push(
				t('usage.insightTopCategory', {
					name: categoryLabel(segs[0].key),
					pct: formatPct(segs[0].share)
				})
			);
		}

		const trigger = u.context.compaction_trigger;
		if (trigger != null && trigger > 0) {
			const historyTokens = u.context.breakdown.categories.history ?? 0;
			if (historyTokens >= trigger) {
				insights.push(t('usage.insightCompactionSoon'));
			} else {
				insights.push(
					t('usage.insightCompactionDist', {
						n: formatCompactTokens(trigger - historyTokens)
					})
				);
			}
		}
	}

	const reviewTotal = sumTokenUsage(u.review_usage);
	const turnKind = u.by_kind.find((k) => k.kind === 'turn');
	const turnTotal = sumTokenUsage(turnKind?.usage);
	if (turnTotal > 0 && reviewTotal / turnTotal >= 0.3) {
		insights.push(
			t('usage.insightReview', {
				pct: formatPct(reviewTotal / turnTotal)
			})
		);
	}

	if (u.totals.cache_hit_rate != null && u.totals.cache_hit_rate < 0.3) {
		insights.push(
			t('usage.insightLowCache', {
				pct: formatPct(u.totals.cache_hit_rate)
			})
		);
	}

	if (u.by_model.length >= 2) {
		insights.push(
			t('usage.insightModels', {
				n: u.by_model.length,
				model: u.by_model[0].model
			})
		);
	}

	return insights.slice(0, 3);
}
