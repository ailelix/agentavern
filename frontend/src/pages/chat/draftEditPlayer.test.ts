import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { DraftEditPlayer, type EditFrame } from './draftEditPlayer.ts';

function createHarness(initialText: string) {
	let text = initialText;
	let applyCount = 0;
	const frames: Array<EditFrame | null> = [];
	const player = new DraftEditPlayer({
		getText: () => text,
		apply: (oldText, newText) => {
			applyCount += 1;
			if (oldText && text.includes(oldText)) {
				text = text.replace(oldText, newText);
			}
		},
		onframe: (frame) => {
			frames.push(frame);
		}
	});
	return {
		player,
		frames,
		getText: () => text,
		getApplyCount: () => applyCount
	};
}

describe('DraftEditPlayer', () => {
	it('plays cover then reveal then clears', async (t) => {
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const h = createHarness('甲乙丙');

		h.player.enqueue('乙', '丁');
		assert.deepEqual(
			{
				before: h.frames[0]?.before,
				text: h.frames[0]?.text,
				after: h.frames[0]?.after,
				phase: h.frames[0]?.phase
			},
			{ before: '甲', text: '乙', after: '丙', phase: 'cover' }
		);

		t.mock.timers.tick(250);
		assert.equal(h.getText(), '甲丁丙');
		const lastAfterHold = h.frames[h.frames.length - 1];
		assert.deepEqual(lastAfterHold, {
			before: '甲',
			text: '丁',
			after: '丙',
			phase: 'reveal',
			fadeMs: 700
		});

		t.mock.timers.tick(700);
		assert.equal(h.frames[h.frames.length - 1], null);
		await h.player.whenIdle();
	});

	it('applies unmatched edits immediately', async () => {
		const h = createHarness('不含目标词');
		h.player.enqueue('无', '有');

		assert.equal(h.getApplyCount(), 1);
		assert.equal(h.frames.length, 0);
		await h.player.whenIdle();
	});

	it('locates each edit after the previous one applied', async (t) => {
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const h = createHarness('AB');

		h.player.enqueue('A', 'X');
		h.player.enqueue('XB', 'Y');

		t.mock.timers.tick(250);
		t.mock.timers.tick(700);
		const secondCover = h.frames[h.frames.length - 1];
		assert.deepEqual(
			{
				before: secondCover?.before,
				text: secondCover?.text,
				after: secondCover?.after,
				phase: secondCover?.phase
			},
			{ before: '', text: 'XB', after: '', phase: 'cover' }
		);

		t.mock.timers.tick(250);
		t.mock.timers.tick(700);
		assert.equal(h.getText(), 'Y');
		assert.equal(h.frames[h.frames.length - 1], null);
		await h.player.whenIdle();
	});

	it('uses fast timing when two or more edits wait', async (t) => {
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const h = createHarness('一二三');

		h.player.enqueue('一', '壹');
		h.player.enqueue('二', '贰');
		h.player.enqueue('三', '叁');

		t.mock.timers.tick(250);
		const firstReveal = h.frames.find((f) => f?.phase === 'reveal');
		assert.ok(firstReveal);
		assert.equal(firstReveal.fadeMs, 350);

		t.mock.timers.tick(350);
		t.mock.timers.tick(250);
		t.mock.timers.tick(700);
		t.mock.timers.tick(250);
		t.mock.timers.tick(700);
		assert.equal(h.getText(), '壹贰叁');
		await h.player.whenIdle();
	});

	it('whenIdle resolves on clear', async (t) => {
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const h = createHarness('甲乙丙');

		h.player.enqueue('乙', '丁');
		const idlePromise = h.player.whenIdle();
		h.player.clear();
		await idlePromise;
		assert.equal(h.frames[h.frames.length - 1], null);
	});

	it('clear cancels pending timers', (t) => {
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const h = createHarness('甲乙丙');

		h.player.enqueue('乙', '丁');
		h.player.clear();
		const framesAfterClear = h.frames.length;

		t.mock.timers.tick(2000);
		assert.equal(h.getApplyCount(), 0);
		assert.equal(h.frames.length, framesAfterClear);
	});
});
