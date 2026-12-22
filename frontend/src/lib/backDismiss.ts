/**
 * Lets the browser/phone "back" action close an open overlay instead of leaving the page.
 * Opening pushes a marker entry onto the session history; back pops it and closes the overlay,
 * and closing the overlay any other way removes the entry again.
 */

export interface HistoryLike {
	readonly state: unknown;
	pushState(state: unknown, unused: string): void;
	back(): void;
}

const MARKER = 'agentavernOverlay';

export interface BackDismiss {
	/** Registers an open overlay. Call the returned function once it is closed, however that happened. */
	open(close: () => void): () => void;
	/** Must run on every popstate. */
	handlePop(): void;
	/** Whether the current history entry only exists for an overlay. */
	isOverlayEntry(): boolean;
}

export function createBackDismiss(history: HistoryLike): BackDismiss {
	let current: { close: () => void } | null = null;

	const isOverlayEntry = () =>
		typeof history.state === 'object' && history.state !== null && MARKER in history.state;

	return {
		open(close) {
			const entry = { close };
			current = entry;
			history.pushState({ [MARKER]: true }, '');
			return () => {
				if (current !== entry) return;
				current = null;
				if (isOverlayEntry()) history.back();
			};
		},
		handlePop() {
			if (!current || isOverlayEntry()) return;
			const { close } = current;
			current = null;
			close();
		},
		isOverlayEntry
	};
}

export const backDismiss: BackDismiss | null =
	typeof window === 'undefined' ? null : createBackDismiss(window.history);
