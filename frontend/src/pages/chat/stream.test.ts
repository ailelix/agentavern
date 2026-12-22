import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { ApiError } from '../../lib/apiError.ts';
import { consumeChatSSE, type SSEEvent, type StreamHandlers } from './stream.ts';

function makeHandlers() {
	const calls: Array<{ name: string; args: unknown[] }> = [];
	const handlers: StreamHandlers = {
		onDelta: (step, text) => calls.push({ name: 'delta', args: [step, text] }),
		onScratch: (step, text) => calls.push({ name: 'scratch', args: [step, text] }),
		onToolCall: (step, name, summary) => calls.push({ name: 'tool_call', args: [step, name, summary] }),
		onToolResult: (step, name, summary) =>
			calls.push({ name: 'tool_result', args: [step, name, summary] }),
		onDraftEdit: (oldText, newText) => calls.push({ name: 'draft_edit', args: [oldText, newText] }),
		onDone: (saved) => {
			calls.push({ name: 'done', args: [saved] });
		},
		onError: (msg, receivedAnyEvent, status, code) => {
			calls.push({ name: 'error', args: [msg, receivedAnyEvent, status, code] });
		},
		onDisconnect: (receivedAnyEvent) => {
			calls.push({ name: 'disconnect', args: [receivedAnyEvent] });
		},
		onAbort: (receivedAnyEvent) => {
			calls.push({ name: 'abort', args: [receivedAnyEvent] });
		}
	};
	return { calls, handlers };
}

async function* yieldEvents(events: SSEEvent[]): AsyncGenerator<SSEEvent> {
	for (const ev of events) {
		yield ev;
	}
}

async function* throwAfter(events: SSEEvent[], err: unknown): AsyncGenerator<SSEEvent> {
	for (const ev of events) {
		yield ev;
	}
	throw err;
}

describe('consumeChatSSE', () => {
	it('calls onDone when stream ends with done event', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();
		const saved = { id: 42, role: 'assistant', content: 'hi' };

		await consumeChatSSE(
			yieldEvents([
				{ event: 'delta', data: { step: 1, text: 'hi' } },
				{ event: 'done', data: { message: saved } }
			]),
			ctrl.signal,
			handlers
		);

		assert.equal(calls.length, 2);
		assert.deepEqual(calls[0], { name: 'delta', args: [1, 'hi'] });
		assert.deepEqual(calls[1], { name: 'done', args: [saved] });
	});

	it('calls onError with status and code on ApiError', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(
			throwAfter([], new ApiError(409, 'busy', '当前聊天正在生成回复')),
			ctrl.signal,
			handlers
		);

		assert.deepEqual(calls, [{ name: 'error', args: ['当前聊天正在生成回复', false, 409, 'busy'] }]);
	});

	it('calls onError without status on server SSE error event', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(
			yieldEvents([
				{ event: 'delta', data: { step: 1, text: 'partial' } },
				{ event: 'error', data: { error: 'upstream boom' } }
			]),
			ctrl.signal,
			handlers
		);

		assert.deepEqual(calls, [
			{ name: 'delta', args: [1, 'partial'] },
			{ name: 'error', args: ['upstream boom', true, undefined, undefined] }
		]);
	});

	it('calls onDisconnect on plain TypeError', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(
			throwAfter([{ event: 'delta', data: { step: 1, text: 'a' } }], new TypeError('Failed to fetch')),
			ctrl.signal,
			handlers
		);

		assert.deepEqual(calls, [
			{ name: 'delta', args: [1, 'a'] },
			{ name: 'disconnect', args: [true] }
		]);
	});

	it('calls onDisconnect when stream ends without done or error', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(yieldEvents([{ event: 'delta', data: { step: 1, text: 'a' } }]), ctrl.signal, handlers);

		assert.deepEqual(calls, [
			{ name: 'delta', args: [1, 'a'] },
			{ name: 'disconnect', args: [true] }
		]);
	});

	it('calls onAbort on AbortError', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(
			throwAfter([], new DOMException('Aborted', 'AbortError')),
			ctrl.signal,
			handlers
		);

		assert.deepEqual(calls, [{ name: 'abort', args: [false] }]);
	});

	it('waits patiently with no events during prep without calling onDisconnect', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		async function* delayedDone(): AsyncGenerator<SSEEvent> {
			await new Promise((r) => setTimeout(r, 80));
			yield { event: 'done', data: { message: { id: 7, role: 'assistant', content: 'ready' } } };
		}

		await consumeChatSSE(delayedDone(), ctrl.signal, handlers);

		assert.equal(calls.length, 1);
		assert.equal(calls[0].name, 'done');
	});
});
