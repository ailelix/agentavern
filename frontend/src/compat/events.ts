export const tavern_events = {
	APP_INITIALIZED: 'app_initialized',
	APP_READY: 'app_ready',
	MESSAGE_SWIPED: 'message_swiped',
	MESSAGE_SENT: 'message_sent',
	MESSAGE_RECEIVED: 'message_received',
	MESSAGE_EDITED: 'message_edited',
	MESSAGE_DELETED: 'message_deleted',
	MESSAGE_UPDATED: 'message_updated',
	CHAT_CHANGED: 'chat_id_changed',
	GENERATION_STARTED: 'generation_started',
	GENERATION_AFTER_COMMANDS: 'GENERATION_AFTER_COMMANDS',
	GENERATION_STOPPED: 'generation_stopped',
	GENERATION_ENDED: 'generation_ended',
	USER_MESSAGE_RENDERED: 'user_message_rendered',
	CHARACTER_MESSAGE_RENDERED: 'character_message_rendered',
	CHAT_CREATED: 'chat_created',
	STREAM_TOKEN_RECEIVED: 'stream_token_received',
	WORLDINFO_UPDATED: 'worldinfo_updated'
} as const;

export const iframe_events = {
	MESSAGE_IFRAME_RENDER_STARTED: 'message_iframe_render_started',
	MESSAGE_IFRAME_RENDER_ENDED: 'message_iframe_render_ended',
	GENERATION_REQUESTED: 'js_generation_requested',
	GENERATION_STARTED: 'js_generation_started',
	STREAM_TOKEN_RECEIVED_FULLY: 'js_stream_token_received_fully',
	STREAM_TOKEN_RECEIVED_INCREMENTALLY: 'js_stream_token_received_incrementally',
	STREAM_REASONING_RECEIVED_FULLY: 'js_stream_reasoning_received_fully',
	STREAM_REASONING_RECEIVED_INCREMENTALLY: 'js_stream_reasoning_received_incrementally',
	GENERATION_ENDED: 'js_generation_ended'
} as const;

const STICKY_GLOBAL_RE = /^global_.+_initialized$/;

/**
 * Only `APP_INITIALIZED`, `APP_READY`, and `global_*_initialized` events are
 * replayed asynchronously to late-registering listeners (C3).
 */
export function isStickyEvent(event: string): boolean {
	return (
		event === tavern_events.APP_INITIALIZED ||
		event === tavern_events.APP_READY ||
		STICKY_GLOBAL_RE.test(event)
	);
}

export type EventListenerFn = (...args: unknown[]) => unknown;

interface ListenerEntry {
	ownerId: string;
	fn: EventListenerFn;
	once: boolean;
}

export class CompatEventBus {
	private listeners = new Map<string, ListenerEntry[]>();
	private stickyPayloads = new Map<string, unknown[]>();

	private scheduleStickyReplay(event: string, entry: ListenerEntry): void {
		if (!isStickyEvent(event) || !this.stickyPayloads.has(event)) {
			return;
		}
		const args = [...(this.stickyPayloads.get(event) ?? [])];
		void Promise.resolve().then(async () => {
			const current = this.listeners.get(event);
			if (!current || !current.includes(entry)) {
				return;
			}
			if (entry.once) {
				const next = current.filter((e) => e !== entry);
				if (next.length === 0) this.listeners.delete(event);
				else this.listeners.set(event, next);
			}
			try {
				await entry.fn(...args);
			} catch (err) {
				console.warn('[AgenTavernCompat] sticky replay listener error:', event, err);
			}
		});
	}

	private recordSticky(event: string, args: unknown[]): void {
		if (isStickyEvent(event)) {
			this.stickyPayloads.set(event, [...args]);
		}
	}

	private add(
		ownerId: string,
		event: string,
		fn: EventListenerFn,
		opts: { once?: boolean; position?: 'first' | 'last' } = {}
	): { stop: () => void } {
		if (typeof fn !== 'function') {
			return { stop: () => {} };
		}
		const list = this.listeners.get(event) ?? [];
		const existingIdx = list.findIndex((e) => e.fn === fn && e.ownerId === ownerId);
		if (existingIdx !== -1) {
			if (!opts.position) {
				return { stop: () => this.remove(ownerId, event, fn) };
			}
			const [item] = list.splice(existingIdx, 1);
			if (opts.position === 'first') list.unshift(item);
			else list.push(item);
			this.listeners.set(event, list);
			return { stop: () => this.remove(ownerId, event, fn) };
		}

		const entry: ListenerEntry = { ownerId, fn, once: Boolean(opts.once) };
		if (opts.position === 'first') {
			list.unshift(entry);
		} else {
			list.push(entry);
		}
		this.listeners.set(event, list);
		this.scheduleStickyReplay(event, entry);
		return { stop: () => this.remove(ownerId, event, fn) };
	}

	on(ownerId: string, event: string, fn: EventListenerFn) {
		return this.add(ownerId, event, fn);
	}

	once(ownerId: string, event: string, fn: EventListenerFn) {
		return this.add(ownerId, event, fn, { once: true });
	}

	makeFirst(ownerId: string, event: string, fn: EventListenerFn) {
		return this.add(ownerId, event, fn, { position: 'first' });
	}

	makeLast(ownerId: string, event: string, fn: EventListenerFn) {
		return this.add(ownerId, event, fn, { position: 'last' });
	}

	remove(ownerId: string, event: string, fn: EventListenerFn) {
		const list = this.listeners.get(event);
		if (!list) return;
		const next = list.filter((e) => !(e.fn === fn && (ownerId === '*' || e.ownerId === ownerId)));
		if (next.length === 0) this.listeners.delete(event);
		else this.listeners.set(event, next);
	}

	clearEvent(ownerId: string, event: string) {
		const list = this.listeners.get(event);
		if (!list) return;
		const next = list.filter((e) => e.ownerId !== ownerId);
		if (next.length === 0) this.listeners.delete(event);
		else this.listeners.set(event, next);
	}

	clearListener(ownerId: string, fn: EventListenerFn) {
		for (const [ev, list] of this.listeners.entries()) {
			const next = list.filter((e) => !(e.ownerId === ownerId && e.fn === fn));
			if (next.length === 0) this.listeners.delete(ev);
			else this.listeners.set(ev, next);
		}
	}

	clearOwner(ownerId: string) {
		for (const [ev, list] of this.listeners.entries()) {
			const next = list.filter((e) => e.ownerId !== ownerId);
			if (next.length === 0) this.listeners.delete(ev);
			else this.listeners.set(ev, next);
		}
	}

	emitSync(event: string, ...args: unknown[]): void {
		this.recordSticky(event, args);
		const list = this.listeners.get(event);
		if (!list || list.length === 0) return;

		const snapshot = [...list];
		const remaining = list.filter((e) => !e.once);
		if (remaining.length === 0) this.listeners.delete(event);
		else this.listeners.set(event, remaining);

		for (const entry of snapshot) {
			try {
				entry.fn(...args);
			} catch (err) {
				console.warn('[AgenTavernCompat] event listener error:', event, err);
			}
		}
	}

	async emit(event: string, ...args: unknown[]): Promise<void> {
		this.recordSticky(event, args);
		const list = this.listeners.get(event);
		if (!list || list.length === 0) return;

		const snapshot = [...list];
		const remaining = list.filter((e) => !e.once);
		if (remaining.length === 0) this.listeners.delete(event);
		else this.listeners.set(event, remaining);

		for (const entry of snapshot) {
			try {
				await entry.fn(...args);
			} catch (err) {
				console.warn('[AgenTavernCompat] event listener error:', event, err);
			}
		}
	}

	/**
	 * Emits a sticky event (only `app_initialized`, `app_ready`, and
	 * `/^global_.+_initialized$/` are actually retained for replay).
	 */
	async emitSticky(event: string, ...args: unknown[]): Promise<void> {
		return this.emit(event, ...args);
	}
}
