import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { ApiError } from '../../lib/apiError.ts';
import {
	consumeChatSSE,
	formatToolEventLine,
	isDraftTool,
	processSummary,
	revisionLines,
	type SSEEvent,
	type StreamHandlers
} from './stream.ts';

function makeHandlers() {
	const calls: Array<{ name: string; args: unknown[] }> = [];
	const handlers: StreamHandlers = {
		onDelta: (step, text) => calls.push({ name: 'delta', args: [step, text] }),
		onScratch: (step, text) => calls.push({ name: 'scratch', args: [step, text] }),
		onToolCall: (step, name, summary) => calls.push({ name: 'tool_call', args: [step, name, summary] }),
		onToolResult: (step, name, summary) =>
			calls.push({ name: 'tool_result', args: [step, name, summary] }),
		onDraftEdit: (oldText, newText) => calls.push({ name: 'draft_edit', args: [oldText, newText] }),
		onCompacting: (chunk, total) => calls.push({ name: 'compacting', args: [chunk, total] }),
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

	it('forwards compacting progress events', async () => {
		const { calls, handlers } = makeHandlers();
		const ctrl = new AbortController();

		await consumeChatSSE(
			yieldEvents([
				{ event: 'compacting', data: { chunk: 2, total: 3 } },
				{ event: 'done', data: { message: { id: 9, role: 'assistant', content: 'ok' } } }
			]),
			ctrl.signal,
			handlers
		);

		assert.equal(calls.length, 2);
		assert.deepEqual(calls[0], { name: 'compacting', args: [2, 3] });
		assert.equal(calls[1].name, 'done');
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

describe('processSummary and revisionLines', () => {
	it('formats combined summary matching spec example', () => {
		const revs = [
			{
				kind: 'fix' as const,
				instruction: '她不该叫我老师',
				edit_count: 2,
				rewrite: false,
				tool_steps: [{ name: 'state_patch', summary: '理.好感度 -2' }],
				created_at: '2026-12-26T00:00:00Z'
			}
		];
		assert.equal(processSummary(2, revs), '工具调用（2） · 修正 1');
		assert.equal(processSummary(0, [{ ...revs[0], kind: 'polish' }]), '润色 1');
		assert.equal(processSummary(1, [{ ...revs[0], kind: 'polish' }, revs[0]]), '工具调用（1） · 润色 1 · 修正 1');
		assert.equal(processSummary(0, []), '过程');
	});

	it('formats revision lines for fix, legacy polish, and rewrite', () => {
		const fix = revisionLines({
			kind: 'fix',
			instruction: '她不该叫我老师',
			edit_count: 2,
			rewrite: false,
			tool_steps: [
				{ name: 'read_draft', summary: '' },
				{ name: 'state_patch', summary: '理.好感度 -2' }
			],
			created_at: '2026-12-26T00:00:00Z'
		});
		assert.equal(fix.title, '修正「她不该叫我老师」');
		assert.deepEqual(fix.items, ['更新状态：理.好感度 -2', '修改正文 2 处']);

		const legacy = revisionLines({
			kind: 'polish',
			instruction: '',
			edit_count: 0,
			rewrite: false,
			tool_steps: [],
			created_at: '2026-12-26T00:00:00Z'
		});
		assert.equal(legacy.title, '润色');
		assert.deepEqual(legacy.items, []);

		const rewrite = revisionLines({
			kind: 'polish',
			instruction: '更抒情一点',
			edit_count: 1,
			rewrite: true,
			tool_steps: [],
			created_at: '2026-12-26T00:00:00Z'
		});
		assert.equal(rewrite.title, '润色「更抒情一点」');
		assert.deepEqual(rewrite.items, ['重写全文']);
	});

	it('formats tool event lines without trailing colon when summary is empty', () => {
		assert.equal(formatToolEventLine('lore_read', '学院设定 · 理、图书馆'), '查阅世界书：学院设定 · 理、图书馆');
		assert.equal(formatToolEventLine('state_patch', '理.好感度 +5、理.心情'), '更新状态：理.好感度 +5、理.心情');
		assert.equal(formatToolEventLine('lore_read', ''), '查阅世界书');
		assert.equal(isDraftTool('read_draft'), true);
		assert.equal(isDraftTool('edit_draft'), true);
		assert.equal(isDraftTool('commit_draft'), true);
		assert.equal(isDraftTool('lore_read'), false);
	});
});
