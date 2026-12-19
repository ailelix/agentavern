import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { CompatEventBus, iframe_events, isStickyEvent, tavern_events } from './events.ts';

describe('tavern_events and iframe_events contracts', () => {
	it('matches exact upstream SillyTavern and JS-Slash-Runner event constants', () => {
		const cases: Array<[string, string]> = [
			[tavern_events.APP_INITIALIZED, 'app_initialized'],
			[tavern_events.APP_READY, 'app_ready'],
			[tavern_events.GENERATION_AFTER_COMMANDS, 'GENERATION_AFTER_COMMANDS'],
			[iframe_events.MESSAGE_IFRAME_RENDER_STARTED, 'message_iframe_render_started'],
			[iframe_events.MESSAGE_IFRAME_RENDER_ENDED, 'message_iframe_render_ended'],
			[iframe_events.GENERATION_REQUESTED, 'js_generation_requested'],
			[iframe_events.GENERATION_STARTED, 'js_generation_started'],
			[iframe_events.STREAM_TOKEN_RECEIVED_FULLY, 'js_stream_token_received_fully'],
			[
				iframe_events.STREAM_TOKEN_RECEIVED_INCREMENTALLY,
				'js_stream_token_received_incrementally'
			],
			[iframe_events.STREAM_REASONING_RECEIVED_FULLY, 'js_stream_reasoning_received_fully'],
			[
				iframe_events.STREAM_REASONING_RECEIVED_INCREMENTALLY,
				'js_stream_reasoning_received_incrementally'
			],
			[iframe_events.GENERATION_ENDED, 'js_generation_ended']
		];
		for (const [actual, expected] of cases) {
			assert.equal(actual, expected);
		}
	});
});

describe('CompatEventBus sticky replay (C3)', () => {
	it('replays only APP_INITIALIZED, APP_READY, and global_*_initialized asynchronously', async () => {
		const cases: Array<{ event: string; shouldReplay: boolean; args: unknown[] }> = [
			{ event: tavern_events.APP_INITIALIZED, shouldReplay: true, args: ['init'] },
			{ event: tavern_events.APP_READY, shouldReplay: true, args: [{ ok: true }] },
			{ event: 'global_Mvu_initialized', shouldReplay: true, args: [{ version: 1 }] },
			{ event: 'global_MyPlugin_initialized', shouldReplay: true, args: ['payload', 2] },
			{ event: 'global__initialized', shouldReplay: false, args: ['bad'] },
			{ event: tavern_events.CHAT_CHANGED, shouldReplay: false, args: ['chat-1'] },
			{ event: tavern_events.MESSAGE_RECEIVED, shouldReplay: false, args: [0] },
			{ event: 'custom_event', shouldReplay: false, args: ['x'] }
		];

		for (const tc of cases) {
			assert.equal(isStickyEvent(tc.event), tc.shouldReplay, `isStickyEvent(${tc.event})`);
			const bus = new CompatEventBus();
			await bus.emitSticky(tc.event, ...tc.args);

			const seenOn: unknown[][] = [];
			const seenOnce: unknown[][] = [];
			const seenFirst: unknown[][] = [];
			const seenLast: unknown[][] = [];

			bus.on('owner-on', tc.event, (...a) => seenOn.push(a));
			bus.once('owner-once', tc.event, (...a) => seenOnce.push(a));
			bus.makeFirst('owner-first', tc.event, (...a) => seenFirst.push(a));
			bus.makeLast('owner-last', tc.event, (...a) => seenLast.push(a));

			// Must be asynchronous (never invoked synchronously inside registration).
			assert.equal(seenOn.length, 0, `${tc.event} replayed synchronously`);
			assert.equal(seenOnce.length, 0, `${tc.event} once replayed synchronously`);

			await Promise.resolve();
			await Promise.resolve();

			const expected = tc.shouldReplay ? [tc.args] : [];
			assert.deepEqual(seenOn, expected, `on replay mismatch for ${tc.event}`);
			assert.deepEqual(seenOnce, expected, `once replay mismatch for ${tc.event}`);
			assert.deepEqual(seenFirst, expected, `makeFirst replay mismatch for ${tc.event}`);
			assert.deepEqual(seenLast, expected, `makeLast replay mismatch for ${tc.event}`);

			// Re-emitting should fire `on` again, not `once`.
			if (tc.shouldReplay) {
				await bus.emit(tc.event, 'second');
				assert.equal(seenOn.length, 2);
				assert.equal(seenOnce.length, 1);
			}
		}
	});

	it('replays only the last emitted payload and respects stop() before microtask', async () => {
		const bus = new CompatEventBus();
		bus.emitSync('global_Mvu_initialized', 'first');
		await bus.emit('global_Mvu_initialized', 'latest');

		const kept: unknown[] = [];
		const stopped: unknown[] = [];

		bus.on('a', 'global_Mvu_initialized', (v) => kept.push(v));
		const sub = bus.once('b', 'global_Mvu_initialized', (v) => stopped.push(v));
		sub.stop();

		await Promise.resolve();
		await Promise.resolve();

		assert.deepEqual(kept, ['latest']);
		assert.deepEqual(stopped, []);
	});
});

describe('CompatEventBus.emitSync', () => {
	it('invokes listeners synchronously in order without awaiting returned Promises', async () => {
		const bus = new CompatEventBus();
		const trace: string[] = [];
		let asyncResolved = false;

		bus.on('owner-a', 'test', () => {
			trace.push('sync-1');
		});
		bus.on('owner-b', 'test', async () => {
			trace.push('async-start');
			await Promise.resolve();
			asyncResolved = true;
			trace.push('async-end');
		});
		bus.on('owner-c', 'test', (val) => {
			trace.push(`sync-2:${String(val)}`);
		});

		const ret = bus.emitSync('test', 42);
		assert.equal(ret, undefined);
		assert.deepEqual(trace, ['sync-1', 'async-start', 'sync-2:42']);
		assert.equal(asyncResolved, false);

		await Promise.resolve();
		assert.equal(asyncResolved, true);
		assert.deepEqual(trace, ['sync-1', 'async-start', 'sync-2:42', 'async-end']);
	});

	it('removes once listeners and respects makeFirst/makeLast', () => {
		const bus = new CompatEventBus();
		const calls: string[] = [];

		bus.on('a', 'ev', () => calls.push('second'));
		bus.makeFirst('b', 'ev', () => calls.push('first'));
		bus.once('c', 'ev', () => calls.push('once'));

		bus.emitSync('ev');
		bus.emitSync('ev');

		assert.deepEqual(calls, ['first', 'second', 'once', 'first', 'second']);
	});

	it('catches and warns on synchronous listener errors without blocking later listeners', () => {
		const bus = new CompatEventBus();
		const calls: string[] = [];
		const warnings: unknown[][] = [];
		const origWarn = console.warn;
		console.warn = (...args: unknown[]) => {
			warnings.push(args);
		};

		try {
			bus.on('a', 'boom', () => {
				calls.push('before');
				throw new Error('listener exploded');
			});
			bus.on('b', 'boom', () => {
				calls.push('after');
			});

			bus.emitSync('boom');
		} finally {
			console.warn = origWarn;
		}

		assert.deepEqual(calls, ['before', 'after']);
		assert.equal(warnings.length, 1);
	});
});
