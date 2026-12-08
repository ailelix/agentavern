import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { ACCENT_PRESETS, deriveAccent } from './theme.ts';

describe('deriveAccent', () => {
	it('chooses dark text on amber accent', () => {
		const res = deriveAccent('#D9A25B');
		assert.equal(res.onAccent, '#12141C');
		assert.equal(res.accentSoft, 'rgba(217, 162, 91, 0.18)');
	});

	it('chooses white text on dark blue accent', () => {
		const res = deriveAccent('#1F3A93');
		assert.equal(res.onAccent, '#FFFFFF');
	});

	it('falls back to amber preset on invalid hex', () => {
		assert.deepEqual(deriveAccent('zzz'), deriveAccent(ACCENT_PRESETS.amber));
	});
});
