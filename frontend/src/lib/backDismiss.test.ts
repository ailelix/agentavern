import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { createBackDismiss, type HistoryLike } from './backDismiss.ts';

/** Minimal session history: back() is applied when the test calls settle(), like the async browser one. */
class FakeHistory implements HistoryLike {
	entries: unknown[] = ['before', null];
	index = 1;
	pendingBack = 0;
	get state(): unknown {
		return this.entries[this.index];
	}
	pushState(state: unknown): void {
		this.entries = [...this.entries.slice(0, this.index + 1), state];
		this.index += 1;
	}
	back(): void {
		this.pendingBack += 1;
	}
	settle(onPop: () => void): void {
		while (this.pendingBack > 0) {
			this.pendingBack -= 1;
			this.index -= 1;
			onPop();
		}
	}
}

function setup() {
	const history = new FakeHistory();
	const dismiss = createBackDismiss(history);
	let closed = 0;
	return { history, dismiss, close: () => (closed += 1), closedCount: () => closed };
}

describe('backDismiss', () => {
	it('back closes the overlay and stays on the page', () => {
		const { history, dismiss, close, closedCount } = setup();
		const release = dismiss.open(close);
		assert.equal(history.index, 2);

		history.back();
		history.settle(dismiss.handlePop);
		assert.equal(closedCount(), 1);
		assert.equal(history.index, 1);

		// The owner reacts to being closed by releasing; that must not go back a second time.
		release();
		assert.equal(history.pendingBack, 0);
	});

	it('closing from the UI removes the history entry without calling close again', () => {
		const { history, dismiss, close, closedCount } = setup();
		const release = dismiss.open(close);
		release();
		history.settle(dismiss.handlePop);
		assert.equal(history.index, 1);
		assert.equal(closedCount(), 0);
	});

	it('does not go back when the page was navigated away from', () => {
		const { history, dismiss, close } = setup();
		const release = dismiss.open(close);
		// navigate() replaces the overlay entry with the new page.
		assert.equal(dismiss.isOverlayEntry(), true);
		history.entries[history.index] = null;
		release();
		assert.equal(history.pendingBack, 0);
	});

	it('can be opened again after a dismissal', () => {
		const { history, dismiss, close, closedCount } = setup();
		dismiss.open(close)();
		history.settle(dismiss.handlePop);
		dismiss.open(close);
		history.back();
		history.settle(dismiss.handlePop);
		assert.equal(closedCount(), 1);
		assert.equal(history.index, 1);
	});
});
