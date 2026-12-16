import { formatNumber, t } from '../i18n/index.ts';
import type { TokenUsage } from './types.ts';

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
	return (
		(u.input ?? 0) +
		(u.output ?? 0) +
		(u.cache_read ?? 0) +
		(u.cache_write ?? 0) +
		(u.reasoning ?? 0)
	);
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
