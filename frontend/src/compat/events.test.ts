import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { CompatEventBus, iframe_events, tavern_events } from './events.ts';

describe('tavern_events and iframe_events contracts', () => {
	it('uses uppercase GENERATION_AFTER_COMMANDS matching upstream SillyTavern', () => {
		assert.equal(tavern_events.GENERATION_AFTER_COMMANDS, 'GENERATION_AFTER_COMMANDS');
		assert.equal(iframe_events.MESSAGE_IFRAME_RENDER_STARTED, 'message_iframe_render_started');
		assert.equal(iframe_events.MESSAGE_IFRAME_RENDER_ENDED, 'message_iframe_render_ended');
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
