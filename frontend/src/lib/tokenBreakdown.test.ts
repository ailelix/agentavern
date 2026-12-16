import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { SECTION_KEYS, segments, usageInsights } from './tokenBreakdown.ts';
import type { ChatUsage } from './types.ts';

describe('tokenBreakdown', () => {
	it('sorts segments descending, drops zeros, and binds fixed palette colors', () => {
		assert.deepEqual(SECTION_KEYS, [
			'system',
			'character',
			'lore',
			'memory',
			'history',
			'state',
			'tools',
			'other'
		]);

		const res = segments({ history: 60, lore: 30, state: 0, system: 10 });
		assert.deepEqual(
			res.map((s) => s.key),
			['history', 'lore', 'system']
		);
		assert.deepEqual(
			res.map((s) => s.share),
			[0.6, 0.3, 0.1]
		);
		assert.equal(res[0].color, 'var(--chart-5)');
		assert.equal(res[1].color, 'var(--chart-3)');
		assert.equal(res[2].color, 'var(--chart-1)');
	});

	it('generates up to 3 prioritized insights and returns empty when none apply', () => {
		const sample: ChatUsage = {
			context: {
				message_id: 10,
				floor: 3,
				model: 'gpt-4o',
				breakdown: {
					prompt_tokens: 1000,
					exact: true,
					categories: {
						system: 100,
						character: 100,
						lore: 100,
						memory: 0,
						history: 700,
						state: 0,
						tools: 0,
						other: 0
					},
					requests: 1,
					review_usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, reasoning: 0 }
				},
				context_window: 128000,
				compaction_trigger: null
			},
			totals: {
				turns: 3,
				runs: 3,
				usage: { input: 800, output: 100, cache_read: 200, cache_write: 0, reasoning: 0 },
				cost_usd: 0.25,
				unpriced_runs: 0,
				cache_hit_rate: 0.2
			},
			by_model: [
				{
					model: 'gpt-4o',
					turns: 2,
					runs: 2,
					usage: { input: 600, output: 80, cache_read: 200, cache_write: 0, reasoning: 0 },
					cost_usd: 0.2
				},
				{
					model: 'gpt-4o-mini',
					turns: 1,
					runs: 1,
					usage: { input: 200, output: 20, cache_read: 0, cache_write: 0, reasoning: 0 },
					cost_usd: 0.05
				}
			],
			by_kind: [
				{
					kind: 'turn',
					runs: 3,
					usage: { input: 800, output: 100, cache_read: 200, cache_write: 0, reasoning: 0 },
					cost_usd: 0.25
				}
			],
			review_usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, reasoning: 0 }
		};

		const list = usageInsights(sample);
		assert.equal(list.length, 3);
		assert.ok(list[0].includes('聊天历史'), `expected first insight to mention 聊天历史, got ${list[0]}`);

		const emptySample: ChatUsage = {
			context: null,
			totals: {
				turns: 1,
				runs: 1,
				usage: { input: 100, output: 50, cache_read: 900, cache_write: 0, reasoning: 0 },
				cost_usd: 0.01,
				unpriced_runs: 0,
				cache_hit_rate: 0.9
			},
			by_model: [
				{
					model: 'gpt-4o',
					turns: 1,
					runs: 1,
					usage: { input: 100, output: 50, cache_read: 900, cache_write: 0, reasoning: 0 },
					cost_usd: 0.01
				}
			],
			by_kind: [
				{
					kind: 'turn',
					runs: 1,
					usage: { input: 100, output: 50, cache_read: 900, cache_write: 0, reasoning: 0 },
					cost_usd: 0.01
				}
			],
			review_usage: { input: 0, output: 0, cache_read: 0, cache_write: 0, reasoning: 0 }
		};

		assert.deepEqual(usageInsights(emptySample), []);
	});
});
