import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { cacheRate, formatCostUSD, formatCostWithSource, formatDuration, formatPercent, formatTps } from './format.ts';

describe('formatters', () => {
	it('formats duration in ms under 1000 and s at/above 1000', () => {
		assert.equal(formatDuration(0), '0ms');
		assert.equal(formatDuration(850), '850ms');
		assert.equal(formatDuration(999), '999ms');
		assert.equal(formatDuration(1000), '1.0s');
		assert.equal(formatDuration(3120), '3.1s');
	});

	it('formats TPS', () => {
		assert.equal(formatTps(0), '0 tok/s');
		assert.equal(formatTps(42.4), '42 tok/s');
	});

	it('formats USD cost with 4 decimals below 0.01 and 2 decimals at/above', () => {
		assert.equal(formatCostUSD(0), '$0.0000');
		assert.equal(formatCostUSD(0.0017), '$0.0017');
		assert.equal(formatCostUSD(0.0099), '$0.0099');
		assert.equal(formatCostUSD(0.01), '$0.01');
		assert.equal(formatCostUSD(0.123), '$0.12');
	});

	it('prefixes non-upstream costs with approx marker', () => {
		assert.equal(formatCostWithSource(0.0017, 'upstream'), '$0.0017');
		assert.equal(formatCostWithSource(0.0017, 'estimated'), '约 $0.0017');
		assert.equal(formatCostWithSource(0.02, 'mixed'), '约 $0.02');
		assert.equal(formatCostWithSource(0.02, ''), '约 $0.02');
		assert.equal(formatCostWithSource(0.02), '约 $0.02');
	});

	it('computes cache hit rate and handles zero denominator', () => {
		assert.equal(
			cacheRate({ input: 0, output: 100, cache_read: 0, cache_write: 0, reasoning: 0 }),
			null
		);
		assert.equal(
			cacheRate({ input: 150, output: 50, cache_read: 850, cache_write: 0, reasoning: 0 }),
			0.85
		);
		assert.equal(
			cacheRate({ input: 100, output: 10, cache_read: 0, cache_write: 100, reasoning: 0 }),
			0
		);
	});

	it('formats percentages', () => {
		assert.equal(formatPercent(0), '0%');
		assert.equal(formatPercent(0.854), '85%');
		assert.equal(formatPercent(1), '100%');
	});
});
