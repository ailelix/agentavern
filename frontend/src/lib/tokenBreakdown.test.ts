import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { SECTION_KEYS, segments } from './tokenBreakdown.ts';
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
});
