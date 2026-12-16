import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { nextFollowBottom } from './followBottom.ts';

const view = (scrollTop: number, scrollHeight = 5000, clientHeight = 800) => ({
	scrollTop,
	scrollHeight,
	clientHeight
});

describe('nextFollowBottom', () => {
	it('follows once the view reaches the bottom', () => {
		assert.equal(nextFollowBottom(false, 3000, view(4200)), true);
		assert.equal(nextFollowBottom(false, 3000, view(4195)), true, 'sub-pixel / rounding slack');
	});

	it('stops following as soon as the user scrolls up, even by a few pixels', () => {
		assert.equal(nextFollowBottom(true, 4200, view(4197)), false);
		assert.equal(nextFollowBottom(true, 4200, view(3900)), false);
	});

	it('keeps not following while scrolling down short of the bottom', () => {
		assert.equal(nextFollowBottom(false, 1000, view(2000)), false);
	});

	it('keeps following when the view moves down without reaching the bottom (scroll anchoring)', () => {
		assert.equal(nextFollowBottom(true, 4000, view(4100)), true);
	});

	it('follows when shrinking content clamps the view to the bottom', () => {
		assert.equal(nextFollowBottom(false, 4200, view(3700, 4500)), true);
	});
});
