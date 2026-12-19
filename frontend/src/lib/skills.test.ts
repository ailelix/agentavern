import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { formatTokens, isCandidates } from './skills.ts';

describe('skills helpers', () => {
	it('detects candidate responses with isCandidates', () => {
		assert.equal(isCandidates({ candidates: [] }), true);
		assert.equal(isCandidates({ skills: [] }), false);
	});

	it('formats token counts', () => {
		assert.equal(formatTokens(850), '约 850 token');
		assert.equal(formatTokens(5234), '约 5.2k token');
	});
});
