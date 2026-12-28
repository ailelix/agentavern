import type { TokenUsage } from './lib/types.ts';

export function formatDuration(ms: number): string {
	const safe = Math.max(0, ms);
	if (safe < 1000) {
		return `${Math.round(safe)}ms`;
	}
	return `${(safe / 1000).toFixed(1)}s`;
}

export function formatTps(n: number): string {
	return `${Math.round(Math.max(0, n))} tok/s`;
}

export function formatCostUSD(n: number): string {
	const safe = Math.max(0, n);
	if (safe < 0.01) {
		return `$${safe.toFixed(4)}`;
	}
	return `$${safe.toFixed(2)}`;
}

// Formats a USD cost, prefixing "约" when the cost is estimated/mixed (or legacy empty source).
export function formatCostWithSource(n: number, source?: string): string {
	const formatted = formatCostUSD(n);
	return source === 'upstream' ? formatted : `约 ${formatted}`;
}

export function cacheRate(u: TokenUsage): number | null {
	const denom = u.input + u.cache_read + u.cache_write;
	if (denom <= 0) return null;
	return u.cache_read / denom;
}

export function formatPercent(r: number): string {
	return `${Math.round(r * 100)}%`;
}
