import { before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import type { EjsEvalSlashOptions, SlashExecContext, XbGenSlashOptions } from './slash.ts';
import {
	XiaobaixStreamingManager,
	type XbStreamCompletedMessage
} from './xbStreaming.ts';
import type { GenerateResult, GenerateStreamChunk, GenerateStreamHandle } from './types.ts';

// router.svelte.ts uses Svelte 5 $state runes that Node cannot execute directly.
registerHooks({
	resolve(specifier, context, nextResolve) {
		if (specifier.endsWith('/router.svelte.ts') || specifier === '../router.svelte.ts') {
			return {
				url: 'data:text/javascript,export function navigate() {}; export const currentRoute = { name: "home", params: {} };',
				shortCircuit: true
			};
		}
		return nextResolve(specifier, context);
	}
});

let buildXbGenRequestOptions: typeof import('./slash.ts').buildXbGenRequestOptions;
let executeSlashCommand: typeof import('./slash.ts').executeSlashCommand;
let parseStage: typeof import('./slash.ts').parseStage;
let parseXbEdgePrompt: typeof import('./slash.ts').parseXbEdgePrompt;
let resolveXbAddonPlaceholders: typeof import('./slash.ts').resolveXbAddonPlaceholders;
let serializeToYaml: typeof import('./slash.ts').serializeToYaml;
let splitPipeline: typeof import('./slash.ts').splitPipeline;

before(async () => {
	const mod = await import('./slash.ts');
	buildXbGenRequestOptions = mod.buildXbGenRequestOptions;
	executeSlashCommand = mod.executeSlashCommand;
	parseStage = mod.parseStage;
	parseXbEdgePrompt = mod.parseXbEdgePrompt;
	resolveXbAddonPlaceholders = mod.resolveXbAddonPlaceholders;
	serializeToYaml = mod.serializeToYaml;
	splitPipeline = mod.splitPipeline;
});

function makeControlledStream(id = 'gen-1') {
	const waiters: Array<(res: IteratorResult<GenerateStreamChunk>) => void> = [];
	const queue: Array<IteratorResult<GenerateStreamChunk>> = [];
	let ended = false;
	let cancelled = false;
	let resolveDone!: (val: GenerateResult) => void;
	let rejectDone!: (err: unknown) => void;

	const done = new Promise<GenerateResult>((resolve, reject) => {
		resolveDone = resolve;
		rejectDone = reject;
	});
	// Prevent unhandled rejection in tests that deliberately test rejection paths.
	void done.catch(() => {});

	const pushResult = (res: IteratorResult<GenerateStreamChunk>) => {
		if (waiters.length > 0) {
			const w = waiters.shift()!;
			w(res);
		} else {
			queue.push(res);
		}
	};

	const stream: AsyncIterable<GenerateStreamChunk> = {
		[Symbol.asyncIterator]() {
			return {
				next() {
					if (queue.length > 0) {
						return Promise.resolve(queue.shift()!);
					}
					if (ended) {
						return Promise.resolve({ value: undefined, done: true });
					}
					return new Promise<IteratorResult<GenerateStreamChunk>>((resolve) => {
						waiters.push(resolve);
					});
				}
			};
		}
	};

	const handle: GenerateStreamHandle = {
		id,
		stream,
		done,
		cancel: () => {
			cancelled = true;
			ended = true;
			pushResult({ value: undefined, done: true });
		}
	};

	return {
		handle,
		isCancelled: () => cancelled,
		emit: (chunk: GenerateStreamChunk) => pushResult({ value: chunk, done: false }),
		finish: (finalResult: GenerateResult) => {
			ended = true;
			resolveDone(finalResult);
			pushResult({ value: undefined, done: true });
		},
		fail: (err: unknown) => {
			ended = true;
			rejectDone(err);
			pushResult({ value: undefined, done: true });
		}
	};
}

function makeHarness(overrides: Partial<SlashExecContext> = {}) {
	const chatVars: Record<string, unknown> = {};
	const globalVars: Record<string, unknown> = {};
	const msgVars: Record<string, unknown> = {};
	const echoed: string[] = [];
	const sent: string[] = [];
	const sentAs: Array<{ name: string; text: string }> = [];
	const unknowns: string[] = [];
	const xbGenCalls: XbGenSlashOptions[] = [];
	let triggers = 0;

	const ctx: SlashExecContext = {
		getVar: (scope, name) => (scope === 'global' ? globalVars : chatVars)[name],
		setVar: (scope, name, value) => {
			(scope === 'global' ? globalVars : chatVars)[name] = value;
		},
		getMessageVar: (path) => {
			const parts = path.split('.');
			let cur: unknown = msgVars;
			for (const p of parts) {
				if (!cur || typeof cur !== 'object') return undefined;
				cur = (cur as Record<string, unknown>)[p];
			}
			return cur;
		},
		setMessageVar: (path, value) => {
			const parts = path.split('.');
			let cur: Record<string, unknown> = msgVars;
			for (let i = 0; i < parts.length - 1; i++) {
				const p = parts[i];
				if (!cur[p] || typeof cur[p] !== 'object') cur[p] = {};
				cur = cur[p] as Record<string, unknown>;
			}
			cur[parts[parts.length - 1]] = value;
		},
		deleteMessageVar: (path) => {
			const parts = path.split('.');
			const leaf = parts.pop();
			let cur: unknown = msgVars;
			for (const part of parts) {
				if (!cur || typeof cur !== 'object') return;
				cur = (cur as Record<string, unknown>)[part];
			}
			if (leaf && cur && typeof cur === 'object' && !Array.isArray(cur)) {
				delete (cur as Record<string, unknown>)[leaf];
			}
		},
		echo: (text) => echoed.push(text),
		send: async (text) => {
			sent.push(text);
		},
		sendAs: async (name, text) => {
			sentAs.push({ name, text });
		},
		trigger: async () => {
			triggers++;
		},
		newChat: async () => {},
		gen: async (prompt) => `gen:${prompt}`,
		genraw: async (prompt) => `raw:${prompt}`,
		substitudeMacros: (text) =>
			text.replace(/\{\{char\}\}/gi, 'Alice').replace(/\{\{user\}\}/gi, 'Bob'),
		reportUnknown: (cmd) => unknowns.push(cmd),
		...overrides
	};

	return {
		ctx,
		chatVars,
		globalVars,
		msgVars,
		echoed,
		sent,
		sentAs,
		unknowns,
		xbGenCalls,
		getTriggers: () => triggers
	};
}

describe('splitPipeline and parseStage', () => {
	it('splits stages ignoring quoted pipes and escaped pipes', () => {
		const stages = splitPipeline('/setvar msg "a | b" | /echo {{pipe}} | /echo x\\|y');
		assert.deepEqual(stages, ['/setvar msg "a | b"', '/echo {{pipe}}', '/echo x\\|y']);

		const parsed = parseStage('/setvar key=hp scope=global "100"');
		assert.ok(parsed);
		assert.equal(parsed.command, 'setvar');
		assert.equal(parsed.tokens[0].key, 'key');
		assert.equal(parsed.tokens[0].val, 'hp');
		assert.equal(parsed.tokens[1].key, 'scope');
		assert.equal(parsed.tokens[1].val, 'global');
		assert.equal(parsed.tokens[2].value, '100');
		assert.equal(parsed.tokens[2].quoted, true);
	});

	it('keeps compact JSON values with spaces or pipes inside a single stage and token', () => {
		assert.deepEqual(splitPipeline('/setvar key=x ["a|b"]'), ['/setvar key=x ["a|b"]']);
		assert.deepEqual(splitPipeline('/ejs ctx={"name":"John Doe"} <%= name %>'), [
			'/ejs ctx={"name":"John Doe"} <%= name %>'
		]);
		assert.deepEqual(splitPipeline('/xbgenraw stop=["a b","c"] go'), [
			'/xbgenraw stop=["a b","c"] go'
		]);
	});
});

describe('executeSlashCommand', () => {
	it('runs setvar, getvar, addvar and pipes values through echo', async () => {
		const h = makeHarness();
		const res = await executeSlashCommand(
			'/setvar hp 10 | /addvar hp 5 | /getvar hp | /echo',
			h.ctx
		);
		assert.equal(h.chatVars.hp, 15);
		assert.equal(res, '15');
		assert.deepEqual(h.echoed, ['15']);
	});

	it('supports key=val, scope=global, and macro expansion', async () => {
		const h = makeHarness();
		await executeSlashCommand('/setvar key=greeting scope=global "Hi {{user}}"', h.ctx);
		assert.equal(h.globalVars.greeting, 'Hi Bob');

		await executeSlashCommand('/setvar hero {{char}}', h.ctx);
		const out = await executeSlashCommand('/echo "{{getvar::hero}} says {{pipe}}"', h.ctx);
		assert.equal(out, 'Alice says ');
		assert.deepEqual(h.echoed, ['Alice says ']);
	});

	it('reads and writes xb* variables in chat scope (not message scope) via fallback helpers', async () => {
		const h = makeHarness();
		const xbOut = await executeSlashCommand(
			'/xbsetvar player.gold 100 | /xbaddvar player.gold 25 | /xbgetvar player.gold | /xbgen "spend {{pipe}}"',
			h.ctx
		);
		assert.deepEqual(h.chatVars, { player: { gold: 125 } });
		assert.deepEqual(h.msgVars, {});
		// Without startXbGen, xbgen falls back to ctx.gen
		assert.equal(xbOut, 'gen:spend 125');

		const macroRead = await executeSlashCommand('/echo "{{xbgetvar::player.gold}}"', h.ctx);
		assert.equal(macroRead, '125');

		// Bracket notation fallback through cache.ts helpers
		await executeSlashCommand('/xbsetvar player.inventory[0] "药水"', h.ctx);
		const firstItem = await executeSlashCommand('/xbgetvar player.inventory[0]', h.ctx);
		assert.equal(firstItem, '药水');
		assert.deepEqual(h.chatVars.player, { gold: 125, inventory: ['药水'] });

		const rawOut = await executeSlashCommand('/xbgenraw "{{char}}" | /send {{pipe}} | /trigger', h.ctx);
		assert.equal(rawOut, 'raw:Alice');
		assert.deepEqual(h.sent, ['raw:Alice']);
		assert.equal(h.getTriggers(), 1);
	});

	it('prefers explicit getChatVarPath/setChatVarPath/deleteChatVarPath when provided', async () => {
		const store: Record<string, unknown> = { items: ['a'] };
		const ops: string[] = [];
		const h = makeHarness({
			getChatVarPath: (path) => {
				ops.push(`get:${path}`);
				return store[path];
			},
			setChatVarPath: (path, val) => {
				ops.push(`set:${path}`);
				store[path] = val;
			},
			deleteChatVarPath: (path) => {
				ops.push(`del:${path}`);
				delete store[path];
			}
		});

		const len = await executeSlashCommand('/xbpushvar items "b"', h.ctx);
		assert.equal(len, '2');
		assert.deepEqual(store.items, ['a', 'b']);

		await executeSlashCommand('/xbdelvar items', h.ctx);
		assert.equal('items' in store, false);
		assert.deepEqual(h.msgVars, {});
		assert.deepEqual(ops, ['get:items', 'set:items', 'del:items']);
	});

	it('supports sendas, xbpushvar returning new length, and xbdelvar on chat vars', async () => {
		const h = makeHarness();
		h.chatVars.player = { inventory: ['药水'], obsolete: true };

		const sent = await executeSlashCommand('/sendas name=记录者 "体力 已恢复"', h.ctx);
		assert.equal(sent, '体力 已恢复');
		assert.deepEqual(h.sentAs, [{ name: '记录者', text: '体力 已恢复' }]);
		assert.deepEqual(h.sent, []);

		const pushed = await executeSlashCommand('/xbpushvar player.inventory "钥匙"', h.ctx);
		assert.equal(pushed, '2');
		const pushedPipe = await executeSlashCommand('/echo "地图" | /xbpushvar player.inventory', h.ctx);
		assert.equal(pushedPipe, '3');

		await executeSlashCommand('/xbdelvar player.obsolete', h.ctx);
		assert.deepEqual(h.chatVars, { player: { inventory: ['药水', '钥匙', '地图'] } });
		assert.deepEqual(h.msgVars, {});
	});

	it('expands xbgetvar_yaml and xbgetvar_yaml_idx macros', async () => {
		const h = makeHarness();
		h.chatVars.state = {
			name: 'Alice',
			hp: 80,
			alive: true,
			note: 'line1\nline2',
			items: ['药水', '钥匙'],
			quests: [
				{ title: '屠龙', done: false },
				{ title: '送信', done: true }
			],
			emptyArr: [],
			emptyObj: {}
		};

		const yaml = await executeSlashCommand('/echo "{{xbgetvar_yaml::state}}"', h.ctx);
		assert.equal(
			yaml,
			[
				'name: Alice',
				'hp: 80',
				'alive: true',
				'note: |-',
				'  line1',
				'  line2',
				'items:',
				'  - 药水',
				'  - 钥匙',
				'quests:',
				'  - title: 屠龙',
				'    done: false',
				'  - title: 送信',
				'    done: true',
				'emptyArr: []',
				'emptyObj: {}'
			].join('\n')
		);

		const yamlIdx = await executeSlashCommand('/echo "{{xbgetvar_yaml_idx::state}}"', h.ctx);
		assert.equal(
			yamlIdx,
			[
				'name: Alice',
				'hp: 80',
				'alive: true',
				'note: |-',
				'  line1',
				'  line2',
				'items:',
				'  - 药水 # [0]',
				'  - 钥匙 # [1]',
				'quests:',
				'  - title: 屠龙 # [0]',
				'    done: false',
				'  - title: 送信 # [1]',
				'    done: true',
				'emptyArr: []',
				'emptyObj: {}'
			].join('\n')
		);

		assert.equal(serializeToYaml(undefined, true), '');
		assert.equal(serializeToYaml('true', false), '"true"');
		assert.equal(await executeSlashCommand('/echo "{{xbgetvar_yaml::missing}}"', h.ctx), '');
	});

	it('streams /xbgen by default returning sessionId immediately and awaits done when nonstream=true', async () => {
		const posted: XbStreamCompletedMessage[] = [];
		const manager = new XiaobaixStreamingManager({
			postMessage: (msg) => posted.push(msg)
		});
		const calls: XbGenSlashOptions[] = [];
		const streams: Array<ReturnType<typeof makeControlledStream>> = [];

		const h = makeHarness({
			startXbGen: (opts) => {
				calls.push(opts);
				const ctrl = makeControlledStream(opts.id ?? `gen-${calls.length}`);
				streams.push(ctrl);
				return manager.start({ id: opts.id, prompt: opts.prompt }, () => ctrl.handle);
			}
		});

		// Default: streaming mode returns sessionId immediately BEFORE stream finishes
		const sessionId = await executeSlashCommand(
			'/xbgen id=sess_1 as=assistant lock=true position=history model=gpt-4o temperature=0.5 max_tokens=256 length=200 quiet=true "hello {{user}}"',
			h.ctx
		);
		assert.equal(sessionId, 'sess_1');
		assert.equal(manager.getStatus('sess_1')?.isStreaming, true);
		assert.deepEqual(calls[0], {
			mode: 'generate',
			prompt: 'hello Bob',
			id: 'sess_1',
			as: 'assistant',
			lock: true,
			position: 'history',
			model: 'gpt-4o',
			temperature: 0.5,
			max_tokens: 256,
			length: 200,
			quiet: true
		});

		// Complete background stream
		streams[0].emit({ delta: 'hi', full: 'hi' });
		streams[0].finish('hi Bob');
		await new Promise((r) => setImmediate(r));
		assert.equal(manager.getStatus('sess_1')?.isStreaming, false);
		assert.equal(manager.getLastGeneration('sess_1'), 'hi Bob');
		assert.deepEqual(posted, [
			{
				type: 'xiaobaix_streaming_completed',
				payload: { finalText: 'hi Bob', originalPrompt: 'hello Bob', sessionId: 'sess_1' }
			}
		]);

		// nonstream=true awaits full text and parses xbgenraw params
		const nonstreamPromise = executeSlashCommand(
			'/xbgenraw id=sess_2 nonstream=true top=+64+sys bottom=+16+user addon=preset,chatHistory,worldInfo stop=END,STOP system="sys prompt" prompt="raw go"',
			h.ctx
		);
		streams[1].emit({ delta: 'raw ', full: 'raw ' });
		streams[1].finish('raw done');
		const nonstreamResult = await nonstreamPromise;
		assert.equal(nonstreamResult, 'raw done');
		assert.deepEqual(calls[1], {
			mode: 'raw',
			prompt: 'raw go',
			id: 'sess_2',
			nonstream: true,
			top: '+64+sys',
			bottom: '+16+user',
			addon: ['preset', 'chatHistory', 'worldInfo'],
			stop: ['END', 'STOP'],
			system: 'sys prompt'
		});

		// nonstream=1 also waits for completion
		const onePromise = executeSlashCommand('/xbgen id=sess_3 nonstream=1 "one"', h.ctx);
		streams[2].finish('result-one');
		assert.equal(await onePromise, 'result-one');

		// stop JSON array parsing
		const stopJsonPromise = executeSlashCommand('/xbgenraw id=sess_4 nonstream=true stop=["\\n","###"] "go"', h.ctx);
		streams[3].finish('ok');
		assert.equal(await stopJsonPromise, 'ok');
		assert.deepEqual(calls[3].stop, ['\n', '###']);

		// stop JSON array with space inside value and unquoted prompt
		const stopSpacePromise = executeSlashCommand('/xbgenraw nonstream=true stop=["a b","c"] go', h.ctx);
		streams[4].finish('ok2');
		assert.equal(await stopSpacePromise, 'ok2');
		assert.deepEqual(calls[4].stop, ['a b', 'c']);
		assert.equal(calls[4].prompt, 'go');

		// named-looking token after unnamed prompt text stays in prompt and does not set id
		const trailingNamedPromise = executeSlashCommand('/xbgenraw nonstream=true 写一段 id=1', h.ctx);
		streams[5].finish('ok3');
		assert.equal(await trailingNamedPromise, 'ok3');
		assert.equal(calls[5].id, undefined);
		assert.equal(calls[5].prompt, '写一段 id=1');
	});

	it('preserves compact JSON with pipes in /setvar value', async () => {
		const h = makeHarness();
		await executeSlashCommand('/setvar key=x ["a|b"]', h.ctx);
		assert.equal(h.chatVars.x, '["a|b"]');
	});

	it('stops collecting named args at the first unnamed token for var commands', async () => {
		const h = makeHarness();
		await executeSlashCommand('/setvar x key=foo', h.ctx);
		assert.equal(h.chatVars.x, 'key=foo');
		assert.equal('foo' in h.chatVars, false);

		await executeSlashCommand('/setvar score 10', h.ctx);
		await executeSlashCommand('/addvar score 5 scope=global', h.ctx);
		assert.equal(h.chatVars.score, '105 scope=global');
		assert.equal('score' in h.globalVars, false);
	});

	it('executes /ejs and /ejs-refresh and rethrows errors verbatim', async () => {
		const calls: Array<{ code: string; opts: EjsEvalSlashOptions }> = [];
		let refreshed = 0;

		const h = makeHarness({
			evalEjs: async (code, opts) => {
				calls.push({ code, opts });
				if (code.includes('BOOM')) {
					throw new Error('EJS boom!');
				}
				return `ejs:${code}:${JSON.stringify(opts)}`;
			},
			refreshEjs: async () => {
				refreshed += 1;
			}
		});

		// Single-quoted JSON ctx + block=true
		const out1 = await executeSlashCommand(
			`/ejs ctx='{"n":42,"who":"{{user}}"}' block=true user.name`,
			h.ctx
		);
		assert.equal(out1, 'ejs:user.name:{"ctx":{"n":42,"who":"Bob"},"block":true}');
		assert.deepEqual(calls[0], {
			code: 'user.name',
			opts: { ctx: { n: 42, who: 'Bob' }, block: true }
		});

		// Unquoted JSON ctx + block=false
		const out2 = await executeSlashCommand('/ejs ctx={"flag":true} block=false <%= 1 + 2 %>', h.ctx);
		assert.equal(out2, 'ejs:<%= 1 + 2 %>:{"ctx":{"flag":true},"block":false}');

		// Unquoted JSON ctx with spaces inside string value
		const out3 = await executeSlashCommand('/ejs ctx={"name":"John Doe"} <%= name %>', h.ctx);
		assert.equal(out3, 'ejs:<%= name %>:{"ctx":{"name":"John Doe"}}');
		assert.deepEqual(calls[2], {
			code: '<%= name %>',
			opts: { ctx: { name: 'John Doe' } }
		});

		// Invalid JSON ctx throws
		await assert.rejects(
			() => executeSlashCommand('/ejs ctx=notjson "1"', h.ctx),
			SyntaxError
		);

		// Non-object JSON ctx throws
		await assert.rejects(
			() => executeSlashCommand('/ejs ctx=[1,2] "1"', h.ctx),
			/JSON object/
		);

		// Evaluator exception is rethrown verbatim
		await assert.rejects(
			() => executeSlashCommand('/ejs "BOOM"', h.ctx),
			{ message: 'EJS boom!' }
		);

		// /ejs-refresh invokes refreshEjs
		const refreshOut = await executeSlashCommand('/ejs-refresh', h.ctx);
		assert.equal(refreshOut, '');
		assert.equal(refreshed, 1);

		// Missing handlers throw explicit errors
		const bare = makeHarness();
		await assert.rejects(() => executeSlashCommand('/ejs "1"', bare.ctx), /not available/);
		await assert.rejects(() => executeSlashCommand('/ejs-refresh', bare.ctx), /not available/);
	});

	it('reports unknown commands and preserves pipe', async () => {
		const h = makeHarness();
		const res = await executeSlashCommand('/echo hello | /nosuchcmd foo | /echo', h.ctx);
		assert.deepEqual(h.unknowns, ['nosuchcmd']);
		assert.equal(res, 'hello');
		assert.deepEqual(h.echoed, ['hello', 'hello']);
	});

	it('handles /hide and /unhide with single floor, closed range, and default last floor', async () => {
		const calls: Array<{ floor: number; hidden: boolean }> = [];
		const h = makeHarness({
			getLastFloor: () => 5,
			setMessageHidden: async (floor, hidden) => {
				calls.push({ floor, hidden });
			}
		});

		const r1 = await executeSlashCommand('/hide 1-2', h.ctx);
		assert.equal(r1, '');
		assert.deepEqual(calls, [
			{ floor: 1, hidden: true },
			{ floor: 2, hidden: true }
		]);

		const r2 = await executeSlashCommand('/unhide 2', h.ctx);
		assert.equal(r2, '');
		assert.deepEqual(calls, [
			{ floor: 1, hidden: true },
			{ floor: 2, hidden: true },
			{ floor: 2, hidden: false }
		]);

		const r3 = await executeSlashCommand('/hide', h.ctx);
		assert.equal(r3, '');
		assert.deepEqual(calls[3], { floor: 5, hidden: true });

		const r4 = await executeSlashCommand('/unhide', h.ctx);
		assert.equal(r4, '');
		assert.deepEqual(calls[4], { floor: 5, hidden: false });
	});
});

describe('XiaobaixStreamingManager', () => {
	it('tracks chunks, status, completion postMessage, and last session id', async () => {
		const posted: Array<{ msg: XbStreamCompletedMessage; origin: string }> = [];
		const manager = new XiaobaixStreamingManager({
			targetWindow: {
				postMessage: (msg, origin) => posted.push({ msg: msg as XbStreamCompletedMessage, origin })
			}
		});
		const ctrl = makeControlledStream('h-1');

		assert.equal(manager.getLastSessionId(), '');
		assert.equal(manager.getStatus(), null);
		assert.equal(manager.getLastGeneration(), '');

		const { sessionId, done } = manager.start({ prompt: 'Tell a story' }, () => ctrl.handle);
		assert.ok(sessionId.startsWith('xb_'));
		assert.equal(manager.getLastSessionId(), sessionId);
		assert.deepEqual(manager.getStatus(sessionId), {
			isStreaming: true,
			text: '',
			sessionId
		});

		ctrl.emit({ delta: 'Once ', full: '' });
		ctrl.emit({ delta: 'upon', full: 'Once upon' });
		await new Promise((r) => setImmediate(r));

		assert.equal(manager.getLastGeneration(), 'Once upon');
		assert.deepEqual(manager.getStatus(), {
			isStreaming: true,
			text: 'Once upon',
			sessionId
		});

		ctrl.finish({ text: 'Once upon a time' });
		const finalText = await done;
		assert.equal(finalText, 'Once upon a time');
		assert.deepEqual(manager.getStatus(sessionId), {
			isStreaming: false,
			text: 'Once upon a time',
			sessionId
		});
		assert.deepEqual(posted, [
			{
				msg: {
					type: 'xiaobaix_streaming_completed',
					payload: {
						finalText: 'Once upon a time',
						originalPrompt: 'Tell a story',
						sessionId
					}
				},
				origin: '*'
			}
		]);
	});

	it('cancels active session, preserves partial text, and skips completed postMessage', async () => {
		const posted: XbStreamCompletedMessage[] = [];
		const manager = new XiaobaixStreamingManager({
			postMessage: (msg) => posted.push(msg)
		});
		const ctrl = makeControlledStream('h-cancel');

		const { sessionId, done } = manager.start(
			{ id: 'cancel-me', prompt: 'Hello' },
			() => ctrl.handle
		);
		ctrl.emit({ delta: 'part1 ', full: 'part1 ' });
		ctrl.emit({ delta: 'part2', full: 'part1 part2' });
		await new Promise((r) => setImmediate(r));

		assert.equal(manager.cancel(sessionId), true);
		assert.equal(ctrl.isCancelled(), true);
		assert.equal(manager.cancel(sessionId), false);
		assert.equal(manager.cancel('does-not-exist'), false);

		const res = await done;
		assert.equal(res, 'part1 part2');
		assert.deepEqual(manager.getStatus(sessionId), {
			isStreaming: false,
			text: 'part1 part2',
			sessionId
		});
		assert.equal(posted.length, 0);
	});

	it('enforces 100-session FIFO cap', async () => {
		const manager = new XiaobaixStreamingManager();

		for (let i = 1; i <= 105; i++) {
			const ctrl = makeControlledStream(`h-${i}`);
			const { done } = manager.start({ id: `s-${i}`, prompt: `p-${i}` }, () => ctrl.handle);
			ctrl.finish(`out-${i}`);
			await done;
		}

		for (let i = 1; i <= 5; i++) {
			assert.equal(manager.getStatus(`s-${i}`), null);
			assert.equal(manager.getLastGeneration(`s-${i}`), '');
		}
		for (let i = 6; i <= 105; i++) {
			assert.deepEqual(manager.getStatus(`s-${i}`), {
				isStreaming: false,
				text: `out-${i}`,
				sessionId: `s-${i}`
			});
		}
		assert.equal(manager.getLastSessionId(), 's-105');
	});

	it('propagates rejection to explicit awaiters without crashing fire-and-forget callers', async () => {
		const posted: XbStreamCompletedMessage[] = [];
		const manager = new XiaobaixStreamingManager({
			postMessage: (msg) => posted.push(msg)
		});
		const ctrl = makeControlledStream('h-err');

		const { sessionId, done } = manager.start({ id: 'err-1', prompt: 'fail' }, () => ctrl.handle);
		ctrl.fail(new Error('stream failed'));

		await assert.rejects(() => done, { message: 'stream failed' });
		assert.equal(manager.getStatus(sessionId)?.isStreaming, false);
		assert.equal(posted.length, 0);
	});

	it('broadcasts xiaobaix_streaming_completed to both top window and onBroadcast callback', async () => {
		const topMessages: XbStreamCompletedMessage[] = [];
		const broadcasts: XbStreamCompletedMessage[] = [];
		const manager = new XiaobaixStreamingManager({
			targetWindow: {
				postMessage: (msg) => topMessages.push(msg as XbStreamCompletedMessage)
			},
			onBroadcast: (msg) => broadcasts.push(msg)
		});

		const ctrl = makeControlledStream('h-bcast');
		const { done } = manager.start({ id: 'bcast-1', prompt: 'hi' }, () => ctrl.handle);
		ctrl.finish('done-text');
		await done;

		assert.equal(topMessages.length, 1);
		assert.equal(broadcasts.length, 1);
		assert.deepEqual(broadcasts[0], topMessages[0]);
		assert.equal(broadcasts[0].type, 'xiaobaix_streaming_completed');
	});
});

describe('buildXbGenRequestOptions — top-level params, addon mapping, position=history, edge roles', () => {
	it('places model/temperature/max_tokens/stop at top level without custom_api and falls back to length', () => {
		const cfg1 = buildXbGenRequestOptions({
			mode: 'generate',
			prompt: 'hello',
			id: 'g1',
			model: 'gpt-4o',
			temperature: 0.3,
			max_tokens: 512,
			length: 128,
			stop: ['END']
		});
		assert.equal(cfg1.custom_api, undefined);
		assert.equal(cfg1.model, 'gpt-4o');
		assert.equal(cfg1.temperature, 0.3);
		assert.equal(cfg1.max_tokens, 512);
		assert.deepEqual(cfg1.stop, ['END']);
		assert.equal(cfg1.should_stream, true);

		const cfg2 = buildXbGenRequestOptions({
			mode: 'generate',
			prompt: 'hello',
			nonstream: true,
			length: 200
		});
		assert.equal(cfg2.custom_api, undefined);
		assert.equal(cfg2.max_tokens, 200);
		assert.equal(cfg2.should_stream, false);
	});

	it('maps /xbgenraw addon names to real ordered_prompts placeholders without injects', () => {
		const resolved = resolveXbAddonPlaceholders([
			'preset',
			'chatHistory',
			'worldInfo',
			'charDescription',
			'char_personality',
			'SCENARIO',
			'personaDescription',
			'chat_history'
		]);
		assert.equal(resolved.includePreset, true);
		assert.deepEqual(resolved.placeholders, [
			'chat_history',
			'world_info_before',
			'world_info_after',
			'char_description',
			'char_personality',
			'scenario',
			'persona_description'
		]);

		const cfg = buildXbGenRequestOptions({
			mode: 'raw',
			prompt: 'raw task',
			system: 'sys',
			top: '+64+sys',
			bottom: 'finish now+assistant',
			as: 'user',
			addon: ['preset', 'chatHistory', 'worldInfo', 'charDescription']
		});
		assert.equal(cfg.injects, undefined);
		assert.equal(cfg.preset_name, 'in_use');
		assert.deepEqual(cfg.ordered_prompts, [
			{ role: 'system', content: 'sys' },
			'chat_history',
			'world_info_before',
			'world_info_after',
			'char_description',
			{ role: 'user', content: 'raw task' },
			{ role: 'assistant', content: 'finish now' }
		]);
	});

	it('applies position=history for generate mode and honors opts.as and top/bottom suffixes', () => {
		assert.deepEqual(parseXbEdgePrompt('+64+sys'), { role: 'system', content: '', count: 64 });
		assert.deepEqual(parseXbEdgePrompt('head note+user'), { role: 'user', content: 'head note' });
		assert.deepEqual(parseXbEdgePrompt('tail note+ai'), {
			role: 'assistant',
			content: 'tail note'
		});

		const cfg = buildXbGenRequestOptions({
			mode: 'generate',
			position: 'history',
			as: 'assistant',
			prompt: 'continue',
			top: 'rule+sys',
			bottom: 'end+user'
		});
		assert.deepEqual(cfg.ordered_prompts, [
			{ role: 'system', content: 'rule' },
			'chat_history',
			{ role: 'assistant', content: 'continue' },
			{ role: 'user', content: 'end' }
		]);
	});
});
