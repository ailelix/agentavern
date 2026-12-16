export interface EditFrame {
	before: string;
	text: string;
	after: string;
	phase: 'cover' | 'reveal';
	fadeMs: number;
}

export interface DraftEditPlayerOptions {
	getText: () => string;
	apply: (oldText: string, newText: string) => void;
	onframe: (frame: EditFrame | null) => void;
}

const NORMAL_HOLD_MS = 250;
const NORMAL_FADE_MS = 700;
const FAST_HOLD_MS = 120;
const FAST_FADE_MS = 350;

/** Queues draft text replacements and plays a sequential cover-and-reveal animation for each match. */
export class DraftEditPlayer {
	private readonly opts: DraftEditPlayerOptions;
	private queue: Array<{ oldText: string; newText: string }> = [];
	private playing = false;
	private timer: ReturnType<typeof setTimeout> | null = null;
	private generation = 0;
	private idleResolvers: Array<() => void> = [];

	constructor(opts: DraftEditPlayerOptions) {
		this.opts = opts;
	}

	/** Enqueues a draft edit; starts playing immediately if idle. */
	enqueue(oldText: string, newText: string): void {
		this.queue.push({ oldText, newText });
		if (!this.playing) {
			this.pump();
		}
	}

	/** Resolves immediately when idle, or once all queued edits finish or clear() is called. */
	whenIdle(): Promise<void> {
		if (!this.playing && this.queue.length === 0) {
			return Promise.resolve();
		}
		return new Promise<void>((resolve) => {
			this.idleResolvers.push(resolve);
		});
	}

	/** Discards pending edits, cancels active timers, clears the frame, and resolves all whenIdle waiters. */
	clear(): void {
		this.generation += 1;
		if (this.timer !== null) {
			clearTimeout(this.timer);
			this.timer = null;
		}
		this.queue = [];
		this.playing = false;
		this.opts.onframe(null);
		this.resolveIdle();
	}

	private resolveIdle(): void {
		if (this.idleResolvers.length === 0) return;
		const resolvers = this.idleResolvers;
		this.idleResolvers = [];
		for (const resolve of resolvers) {
			resolve();
		}
	}

	private pump(): void {
		while (this.queue.length > 0) {
			const next = this.queue.shift()!;
			const source = this.opts.getText();
			const idx = next.oldText ? source.indexOf(next.oldText) : -1;
			if (idx === -1) {
				this.opts.apply(next.oldText, next.newText);
				continue;
			}

			this.playing = true;
			const before = source.slice(0, idx);
			const after = source.slice(idx + next.oldText.length);
			const fastStart = this.queue.length >= 2;
			const holdMs = fastStart ? FAST_HOLD_MS : NORMAL_HOLD_MS;
			const initialFadeMs = fastStart ? FAST_FADE_MS : NORMAL_FADE_MS;
			const gen = this.generation;

			this.opts.onframe({
				before,
				text: next.oldText,
				after,
				phase: 'cover',
				fadeMs: initialFadeMs
			});
			if (gen !== this.generation) return;

			this.timer = setTimeout(() => {
				this.timer = null;
				if (gen !== this.generation) return;

				this.opts.apply(next.oldText, next.newText);
				if (gen !== this.generation) return;

				const fadeMs = this.queue.length >= 2 ? FAST_FADE_MS : NORMAL_FADE_MS;
				this.opts.onframe({
					before,
					text: next.newText,
					after,
					phase: 'reveal',
					fadeMs
				});
				if (gen !== this.generation) return;

				this.timer = setTimeout(() => {
					this.timer = null;
					if (gen !== this.generation) return;

					this.opts.onframe(null);
					if (gen !== this.generation) return;

					this.playing = false;
					this.pump();
				}, fadeMs);
			}, holdMs);
			return;
		}

		this.playing = false;
		this.resolveIdle();
	}
}
