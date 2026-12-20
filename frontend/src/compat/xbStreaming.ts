import type { GenerateResult, GenerateStreamHandle } from './types.ts';

export interface XbStreamStartOptions {
	id?: string;
	prompt?: string;
	originalPrompt?: string;
	nonstream?: boolean;
	[key: string]: unknown;
}

export interface XbStreamStatus {
	isStreaming: boolean;
	text: string;
	sessionId: string;
}

export interface XbStreamCompletedMessage {
	type: 'xiaobaix_streaming_completed';
	payload: {
		finalText: string;
		originalPrompt: string;
		sessionId: string;
	};
}

export interface XiaobaixStreamingManagerOptions {
	maxSessions?: number;
	targetWindow?: { postMessage: (message: unknown, targetOrigin: string) => void } | null;
	postMessage?: (message: XbStreamCompletedMessage, targetOrigin: string) => void;
	onBroadcast?: (message: XbStreamCompletedMessage) => void;
}

interface XbSessionRecord {
	sessionId: string;
	originalPrompt: string;
	isStreaming: boolean;
	cancelled: boolean;
	text: string;
	handle: GenerateStreamHandle;
	done: Promise<string>;
}

const DEFAULT_MAX_SESSIONS = 100;

function extractResultText(result: GenerateResult): string {
	if (typeof result === 'string') return result;
	return typeof result?.text === 'string' ? result.text : '';
}

/**
 * Tracks LittleWhiteBox (Xiaobaix) streaming generation sessions and exposes
 * the `window.xiaobaixStreamingGeneration`-compatible query/cancel surface.
 */
export class XiaobaixStreamingManager {
	private readonly maxSessions: number;
	private readonly options: XiaobaixStreamingManagerOptions;
	private readonly sessions = new Map<string, XbSessionRecord>();
	private lastSessionId = '';
	private seq = 0;

	constructor(options: XiaobaixStreamingManagerOptions = {}) {
		this.options = options;
		this.maxSessions = Math.max(1, options.maxSessions ?? DEFAULT_MAX_SESSIONS);
	}

	start(
		opts: XbStreamStartOptions,
		startHandle: () => GenerateStreamHandle
	): { sessionId: string; done: Promise<string> } {
		const providedId = typeof opts.id === 'string' ? opts.id.trim() : '';
		const sessionId = providedId || this.generateSessionId();
		const originalPrompt = opts.originalPrompt ?? opts.prompt ?? '';
		const handle = startHandle();

		const record: XbSessionRecord = {
			sessionId,
			originalPrompt,
			isStreaming: true,
			cancelled: false,
			text: '',
			handle,
			done: Promise.resolve('')
		};

		if (this.sessions.has(sessionId)) {
			this.sessions.delete(sessionId);
		}
		this.sessions.set(sessionId, record);
		this.evictIfNeeded();
		this.lastSessionId = sessionId;

		const done = this.consumeSession(record);
		record.done = done;
		// Prevent unhandled rejection when caller uses fire-and-forget streaming mode,
		// while preserving rejection for callers that explicitly await `done`.
		void done.catch(() => {});

		return { sessionId, done };
	}

	getStatus(id?: string): XbStreamStatus | null {
		const targetId = id ?? this.lastSessionId;
		if (!targetId) return null;
		const record = this.sessions.get(targetId);
		if (!record) return null;
		return {
			isStreaming: record.isStreaming,
			text: record.text,
			sessionId: record.sessionId
		};
	}

	getLastGeneration(id?: string): string {
		const targetId = id ?? this.lastSessionId;
		if (!targetId) return '';
		return this.sessions.get(targetId)?.text ?? '';
	}

	getLastSessionId(): string {
		return this.lastSessionId;
	}

	cancel(id?: string): boolean {
		const targetId = id ?? this.lastSessionId;
		if (!targetId) return false;
		const record = this.sessions.get(targetId);
		if (!record || !record.isStreaming) return false;

		record.cancelled = true;
		record.isStreaming = false;
		try {
			record.handle.cancel();
		} catch {
			// Ignore cancel errors from the underlying stream handle.
		}
		return true;
	}

	private generateSessionId(): string {
		this.seq += 1;
		return `xb_${Date.now()}_${this.seq}`;
	}

	private evictIfNeeded(): void {
		while (this.sessions.size > this.maxSessions) {
			const oldest = this.sessions.keys().next().value;
			if (oldest === undefined) break;
			this.sessions.delete(oldest);
		}
	}

	private async consumeSession(record: XbSessionRecord): Promise<string> {
		let completedNormally = false;
		try {
			for await (const chunk of record.handle.stream) {
				if (record.cancelled) break;
				if (typeof chunk.full === 'string' && chunk.full.length > 0) {
					record.text = chunk.full;
				} else if (typeof chunk.delta === 'string') {
					record.text += chunk.delta;
				}
			}

			if (!record.cancelled) {
				const result = await record.handle.done;
				if (!record.cancelled) {
					const finalText = extractResultText(result);
					if (finalText.length > 0 || record.text.length === 0) {
						record.text = finalText;
					}
					completedNormally = true;
				}
			}
		} catch (err) {
			if (!record.cancelled) {
				throw err;
			}
		} finally {
			record.isStreaming = false;
		}

		if (completedNormally) {
			this.emitCompleted({
				finalText: record.text,
				originalPrompt: record.originalPrompt,
				sessionId: record.sessionId
			});
		}

		return record.text;
	}

	private emitCompleted(payload: XbStreamCompletedMessage['payload']): void {
		const message: XbStreamCompletedMessage = {
			type: 'xiaobaix_streaming_completed',
			payload
		};

		if (this.options.postMessage) {
			this.options.postMessage(message, '*');
		} else if (this.options.targetWindow) {
			this.options.targetWindow.postMessage(message, '*');
		} else if (
			typeof globalThis.window !== 'undefined' &&
			typeof globalThis.window.postMessage === 'function'
		) {
			globalThis.window.postMessage(message, '*');
		}

		if (this.options.onBroadcast) {
			try {
				this.options.onBroadcast(message);
			} catch {
				// Ignore broadcast failures from detached or cross-origin iframes.
			}
		}
	}
}
