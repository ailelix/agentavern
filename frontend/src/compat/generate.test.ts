import { before, describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';
import { iframe_events } from './events.ts';
import type {
	CallGenerateError,
	CompatGenerateRunner as CompatGenerateRunnerType,
	GenerateRichResult
} from './generate.ts';
import type {
	CompatGenerateInject,
	CompatGenerateRequest,
	CompatGenerateResult,
	CompatGenerateSSECallbacks
} from '../lib/types.ts';
import type { GenerateOptions, GenerateStreamChunk } from './types.ts';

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

let CompatGenerateRunner: typeof CompatGenerateRunnerType;
let DEFAULT_CALL_GENERATE_TIMEOUT_MS: typeof import('./generate.ts').DEFAULT_CALL_GENERATE_TIMEOUT_MS;
let ORDERED_PROMPT_PLACEHOLDERS: typeof import('./generate.ts').ORDERED_PROMPT_PLACEHOLDERS;
let STREAM_REASONING_RECEIVED_FULLY: typeof import('./generate.ts').STREAM_REASONING_RECEIVED_FULLY;
let STREAM_REASONING_RECEIVED_INCREMENTALLY: typeof import('./generate.ts').STREAM_REASONING_RECEIVED_INCREMENTALLY;

before(async () => {
	const mod = await import('./generate.ts');
	CompatGenerateRunner = mod.CompatGenerateRunner;
	DEFAULT_CALL_GENERATE_TIMEOUT_MS = mod.DEFAULT_CALL_GENERATE_TIMEOUT_MS;
	ORDERED_PROMPT_PLACEHOLDERS = mod.ORDERED_PROMPT_PLACEHOLDERS;
	STREAM_REASONING_RECEIVED_FULLY = mod.STREAM_REASONING_RECEIVED_FULLY;
	STREAM_REASONING_RECEIVED_INCREMENTALLY = mod.STREAM_REASONING_RECEIVED_INCREMENTALLY;
});

interface RecordedEvent {
	event: string;
	args: unknown[];
}

function createHarness(overrides?: {
	chatId?: number | null;
	activeInjects?: CompatGenerateInject[];
	onStopMainGeneration?: () => boolean;
	apiGenerateStream?: (
		chatId: number,
		req: CompatGenerateRequest,
		callbacks: CompatGenerateSSECallbacks,
		signal?: AbortSignal
	) => Promise<CompatGenerateResult>;
	apiGenerateFull?: (
		chatId: number,
		req: CompatGenerateRequest,
		signal?: AbortSignal
	) => Promise<CompatGenerateResult>;
}) {
	const events: RecordedEvent[] = [];
	const requests: Array<{ kind: 'stream' | 'full'; chatId: number; req: CompatGenerateRequest }> =
		[];

	const runner = new CompatGenerateRunner({
		getChatId: () => (overrides?.chatId === undefined ? 42 : overrides.chatId),
		emitEvent: async (event, ...args) => {
			events.push({ event, args });
		},
		getActiveInjects: overrides?.activeInjects ? () => overrides.activeInjects! : undefined,
		onStopMainGeneration: overrides?.onStopMainGeneration,
		apiGenerateStream: async (chatId, req, callbacks, signal) => {
			requests.push({ kind: 'stream', chatId, req });
			if (overrides?.apiGenerateStream) {
				return overrides.apiGenerateStream(chatId, req, callbacks, signal);
			}
			callbacks.onText?.('Hello', 'Hello');
			callbacks.onText?.(' world', 'Hello world');
			return { text: 'Hello world' };
		},
		apiGenerateFull: async (chatId, req, signal) => {
			requests.push({ kind: 'full', chatId, req });
			if (overrides?.apiGenerateFull) {
				return overrides.apiGenerateFull(chatId, req, signal);
			}
			return { text: 'Non-stream reply' };
		}
	});

	return { runner, events, requests };
}

describe('CompatGenerateRunner — C6 event sequence and streaming', () => {
	it('emits exact ordered events for streaming generate with text and reasoning', async () => {
		const { runner, events, requests } = createHarness({
			apiGenerateStream: async (_chatId, _req, callbacks) => {
				callbacks.onReasoning?.('Plan ', 'Plan ');
				callbacks.onReasoning?.('step', 'Plan step');
				callbacks.onText?.('Hi', 'Hi');
				callbacks.onText?.(' there', 'Hi there');
				return {
					text: 'Hi there',
					reasoning: 'Plan step',
					reasoning_signature: 'sig-1'
				};
			}
		});

		const config: GenerateOptions = {
			generation_id: 'g-stream-1',
			user_input: 'say hi',
			should_stream: true,
			should_return_reasoning: true
		};

		const result = (await runner.runGenerate(config)) as GenerateRichResult;

		assert.equal(requests.length, 1);
		assert.equal(requests[0].kind, 'stream');
		assert.equal(requests[0].req.stream, true);
		assert.equal(requests[0].req.return_reasoning, true);

		assert.deepEqual(
			events.map((e) => e.event),
			[
				iframe_events.GENERATION_REQUESTED,
				iframe_events.GENERATION_STARTED,
				STREAM_REASONING_RECEIVED_FULLY,
				STREAM_REASONING_RECEIVED_INCREMENTALLY,
				STREAM_REASONING_RECEIVED_FULLY,
				STREAM_REASONING_RECEIVED_INCREMENTALLY,
				iframe_events.STREAM_TOKEN_RECEIVED_FULLY,
				iframe_events.STREAM_TOKEN_RECEIVED_INCREMENTALLY,
				iframe_events.STREAM_TOKEN_RECEIVED_FULLY,
				iframe_events.STREAM_TOKEN_RECEIVED_INCREMENTALLY,
				iframe_events.GENERATION_ENDED
			]
		);

		assert.deepEqual(events[0].args, ['g-stream-1', 'generate', config]);
		assert.deepEqual(events[1].args, ['g-stream-1']);
		assert.deepEqual(events[2].args, ['Plan ', 'g-stream-1']);
		assert.deepEqual(events[3].args, ['Plan ', 'g-stream-1']);
		assert.deepEqual(events[4].args, ['Plan step', 'g-stream-1']);
		assert.deepEqual(events[5].args, ['step', 'g-stream-1']);
		assert.deepEqual(events[6].args, ['Hi', 'g-stream-1']);
		assert.deepEqual(events[7].args, ['Hi', 'g-stream-1']);
		assert.deepEqual(events[8].args, ['Hi there', 'g-stream-1']);
		assert.deepEqual(events[9].args, [' there', 'g-stream-1']);
		assert.deepEqual(events[10].args, ['Hi there', 'g-stream-1', 'Plan step']);

		assert.equal(result.content, 'Hi there');
		assert.equal(result.text, 'Hi there');
		assert.equal(result.reasoning, 'Plan step');
		assert.equal(result.reasoning_signature, 'sig-1');
	});

	it('emits generateRaw in GENERATION_REQUESTED and does not emit stream events when non-streaming', async () => {
		const { runner, events, requests } = createHarness();
		const config: GenerateOptions = {
			generation_id: 'g-raw-1',
			ordered_prompts: [...ORDERED_PROMPT_PLACEHOLDERS, { role: 'user', content: 'custom' }]
		};

		const result = await runner.runGenerateRaw(config);

		assert.equal(result, 'Non-stream reply');
		assert.equal(requests.length, 1);
		assert.equal(requests[0].kind, 'full');
		assert.equal(requests[0].req.mode, 'raw');
		assert.equal(requests[0].req.stream, false);
		assert.deepEqual(requests[0].req.ordered_prompts, [
			...ORDERED_PROMPT_PLACEHOLDERS,
			{ role: 'user', content: 'custom' }
		]);

		assert.deepEqual(
			events.map((e) => e.event),
			[
				iframe_events.GENERATION_REQUESTED,
				iframe_events.GENERATION_STARTED,
				iframe_events.GENERATION_ENDED
			]
		);
		assert.deepEqual(events[0].args, ['g-raw-1', 'generateRaw', config]);
		assert.deepEqual(events[1].args, ['g-raw-1']);
		assert.deepEqual(events[2].args, ['Non-stream reply', 'g-raw-1']);
	});

	it('emits GENERATION_ENDED even when generation throws', async () => {
		const { runner, events } = createHarness({
			apiGenerateFull: async () => {
				throw new Error('upstream boom');
			}
		});

		await assert.rejects(
			() => runner.runGenerate({ generation_id: 'g-err-1', user_input: 'x' }),
			/upstream boom/
		);
		assert.deepEqual(
			events.map((e) => e.event),
			[
				iframe_events.GENERATION_REQUESTED,
				iframe_events.GENERATION_STARTED,
				iframe_events.GENERATION_ENDED
			]
		);
		assert.deepEqual(events[2].args, ['', 'g-err-1']);
	});
});

describe('CompatGenerateRunner — request mapping and return contract (C7/C8)', () => {
	it('maps all GenerateOptions fields and merges active injects only in generate mode (C8)', async () => {
		const activeInjects: CompatGenerateInject[] = [
			{ role: 'system', content: 'active-sys', position: 'in_chat', depth: 1, order: 10 }
		];
		const { runner, requests } = createHarness({ activeInjects });

			await runner.runGenerate({
				preset_name: 'MyPreset',
				user_input: 'hello',
				image: 'data:image/png;base64,AAAA',
				should_stream: false,
				should_return_reasoning: false,
				max_chat_history: 12,
				model: 'override-model',
				temperature: 0.4,
				top_p: 0.9,
				max_tokens: 300,
				stop: ['STOP'],
				overrides: { char_description: 'desc', scenario: 'scene' },
				injects: [{ role: 'user', content: 'call-inj', position: 'in_chat', depth: 0 }],
				custom_api: {
					apiurl: 'https://example.test/v1',
					model: 'gpt-x',
					source: 'openai',
					temperature: 0.5
				},
				tools: [{ type: 'function', function: { name: 'roll', parameters: {} } }],
				json_schema: { name: 'Out', schema: { type: 'object' } },
				ordered_prompts: [
					...ORDERED_PROMPT_PLACEHOLDERS,
					'unknown_marker',
					{ role: 'assistant', content: 'ok' }
				]
			});

			const genReq = requests[0].req;
			assert.equal(genReq.mode, 'generate');
			assert.equal(genReq.preset_name, 'MyPreset');
			assert.equal(genReq.user_input, 'hello');
			assert.equal(genReq.image, 'data:image/png;base64,AAAA');
			assert.equal(genReq.max_chat_history, 12);
			assert.equal(genReq.model, 'override-model');
			assert.equal(genReq.temperature, 0.4);
			assert.equal(genReq.top_p, 0.9);
			assert.equal(genReq.max_tokens, 300);
			assert.deepEqual(genReq.stop, ['STOP']);
		assert.deepEqual(genReq.overrides, { char_description: 'desc', scenario: 'scene' });
		assert.deepEqual(genReq.injects, [
			{ role: 'system', content: 'active-sys', position: 'in_chat', depth: 1, order: 10 },
			{ role: 'user', content: 'call-inj', position: 'in_chat', depth: 0 }
		]);
		assert.deepEqual(genReq.custom_api, {
			apiurl: 'https://example.test/v1',
			model: 'gpt-x',
			source: 'openai',
			temperature: 0.5
		});
		assert.deepEqual(genReq.tools, [
			{ type: 'function', function: { name: 'roll', parameters: {} } }
		]);
		assert.deepEqual(genReq.json_schema, { name: 'Out', schema: { type: 'object' } });
		assert.deepEqual(genReq.ordered_prompts, [
			...ORDERED_PROMPT_PLACEHOLDERS,
			{ role: 'assistant', content: 'ok' }
		]);

		await runner.runGenerateRaw({
			injects: [{ role: 'system', content: 'raw-only' }],
			max_chat_history: 'all'
		});
		const rawReq = requests[1].req;
		assert.equal(rawReq.mode, 'raw');
		assert.equal(rawReq.max_chat_history, undefined);
		assert.deepEqual(rawReq.injects, [{ role: 'system', content: 'raw-only' }]);
	});

	const returnCases: Array<{
		name: string;
		shouldReturnReasoning: boolean;
		raw: CompatGenerateResult;
		check: (res: unknown) => void;
	}> = [
		{
			name: 'plain string when no reasoning requested and no tool_calls',
			shouldReturnReasoning: false,
			raw: { text: 'simple', reasoning: 'ignored' },
			check: (res) => assert.equal(res, 'simple')
		},
		{
			name: 'object result when should_return_reasoning is true',
			shouldReturnReasoning: true,
			raw: { text: 'answer', reasoning: 'thought', reasoning_signature: 'sig-2', finish: 'stop' },
			check: (res) => {
				assert.equal(typeof res, 'object');
				assert.deepEqual(res, {
					text: 'answer',
					content: 'answer',
					reasoning: 'thought',
					reasoning_signature: 'sig-2',
					finish: 'stop'
				});
			}
		},
		{
			name: 'object result when tool_calls are non-empty and stringifies object arguments (C7)',
			shouldReturnReasoning: false,
			raw: {
				text: '',
				tool_calls: [
					{
						id: 'tc-1',
						type: 'function',
						function: { name: 'ping', arguments: { host: 'local' } as unknown as string }
					},
					{
						id: 'tc-2',
						type: 'function',
						function: { name: 'echo', arguments: '{"msg":"hi"}' }
					}
				]
			},
			check: (res) => {
				const obj = res as GenerateRichResult;
				assert.equal(obj.content, '');
				assert.equal(obj.text, '');
				assert.deepEqual(obj.tool_calls, [
					{
						id: 'tc-1',
						type: 'function',
						function: { name: 'ping', arguments: '{"host":"local"}' }
					},
					{ id: 'tc-2', type: 'function', function: { name: 'echo', arguments: '{"msg":"hi"}' } }
				]);
			}
		}
	];

	for (const tc of returnCases) {
		it(tc.name, async () => {
			const { runner } = createHarness({
				apiGenerateFull: async () => tc.raw
			});
			const res = await runner.runGenerate({ should_return_reasoning: tc.shouldReturnReasoning });
			tc.check(res);
		});
	}
});

describe('CompatGenerateRunner — startStream and stop controls', () => {
	it('yields incremental chunks via AsyncIterable from startStream', async () => {
		const { runner } = createHarness({
			apiGenerateStream: async (_chatId, _req, callbacks) => {
				await Promise.resolve();
				callbacks.onReasoning?.('r1', 'r1');
				await Promise.resolve();
				callbacks.onText?.('A', 'A');
				await Promise.resolve();
				callbacks.onText?.('B', 'AB');
				return { text: 'AB', reasoning: 'r1' };
			}
		});

		const handle = runner.startStream('generate', { generation_id: 's-1', user_input: 'go' });
		assert.equal(handle.id, 's-1');

		const chunks: GenerateStreamChunk[] = [];
		for await (const chunk of handle.stream) {
			chunks.push(chunk);
		}
		const done = await handle.done;

		assert.deepEqual(chunks, [
			{ delta: '', full: '', reasoningDelta: 'r1', reasoningFull: 'r1' },
			{ delta: 'A', full: 'A', reasoningFull: 'r1' },
			{ delta: 'B', full: 'AB', reasoningFull: 'r1' }
		]);
		assert.equal(done, 'AB');
	});

	it('supports stopGenerationById and stopAllGeneration including onStopMainGeneration', async () => {
		let mainStopped = 0;
		const abortedIds: string[] = [];

		const { runner } = createHarness({
			onStopMainGeneration: () => {
				mainStopped += 1;
				return true;
			},
			apiGenerateStream: async (_chatId, _req, _callbacks, signal) => {
				return await new Promise<CompatGenerateResult>((_resolve, reject) => {
					const onAbort = () => {
						const err = new Error('aborted');
						err.name = 'AbortError';
						reject(err);
					};
					if (signal?.aborted) {
						onAbort();
						return;
					}
					signal?.addEventListener('abort', onAbort, { once: true });
				});
			}
		});

		assert.equal(runner.stopGenerationById('missing'), false);

		const h1 = runner.startStream('generate', { generation_id: 'g-stop-1' });
		const h2 = runner.startStream('generate', { generation_id: 'g-stop-2' });
		h1.done.catch(() => abortedIds.push('g-stop-1'));
		h2.done.catch(() => abortedIds.push('g-stop-2'));

		assert.equal(runner.stopGenerationById('g-stop-1'), true);
		assert.equal(runner.stopGenerationById('g-stop-1'), false);

		assert.equal(runner.stopAllGeneration(), true);
		assert.equal(mainStopped, 1);

		await Promise.allSettled([h1.done, h2.done]);
		assert.deepEqual(abortedIds.sort(), ['g-stop-1', 'g-stop-2']);
	});
});

describe('CompatGenerateRunner — runCallGenerate (LittleWhiteBox contract)', () => {
	it('streams chunks in real time to streaming.onChunk and maps components/preset/api.overrides', async () => {
		const chunkTrace: Array<{ delta: string; full: string }> = [];
		let streamFinishedBeforeFirstChunk = false;
		let streamDone = false;

		const { runner, requests } = createHarness({
			apiGenerateStream: async (_chatId, _req, callbacks) => {
				callbacks.onText?.('one', 'one');
				if (chunkTrace.length === 0) {
					// Microtask yield lets the consumer loop invoke onChunk before the next SSE event.
					await Promise.resolve();
					await Promise.resolve();
					await Promise.resolve();
				}
				callbacks.onText?.(' two', 'one two');
				await Promise.resolve();
				await Promise.resolve();
				streamDone = true;
				return { text: 'one two', finish: 'stop' };
			}
		});

		const res = await runner.runCallGenerate({
			userInput: 'prompt',
			preset: 'PresetA',
			api: { overrides: { scenario: 'api-scene', world_info_before: 'wib' } },
			components: {
				charDescription: 'comp-char',
				dialogueExamples: false
			},
			injections: [{ role: 'system', content: 'inj-1' }],
			streaming: {
				enabled: true,
				onChunk: (delta, full) => {
					if (chunkTrace.length === 0 && streamDone) {
						streamFinishedBeforeFirstChunk = true;
					}
					chunkTrace.push({ delta, full });
				}
			}
		});

		assert.equal(streamFinishedBeforeFirstChunk, false);
		assert.deepEqual(chunkTrace, [
			{ delta: 'one', full: 'one' },
			{ delta: ' two', full: 'one two' }
		]);
		assert.equal(res.success, true);
		assert.equal(res.result, 'one two');
		assert.ok(res.sessionId.startsWith('xb-'));
		assert.equal(res.metadata.streamed, true);
		assert.equal(res.metadata.mode, 'raw');
		assert.equal(res.metadata.finish, 'stop');

		const req = requests[0].req;
		assert.equal(req.preset_name, 'PresetA');
		assert.equal(req.overrides?.scenario, 'api-scene');
		assert.equal(req.overrides?.world_info_before, 'wib');
		assert.equal(req.overrides?.char_description, 'comp-char');
		assert.ok(Array.isArray(req.ordered_prompts));
		assert.equal(req.ordered_prompts?.includes('dialogue_examples'), false);
		assert.deepEqual(req.injects, [{ role: 'system', content: 'inj-1' }]);
	});

	it('supports components.list schema from LittleWhiteBox alongside overrides', async () => {
		const { runner, requests } = createHarness();
		const res = await runner.runCallGenerate({
			userInput: 'hi',
			components: {
				list: ['charDescription', 'chatHistory', 'unknownKey'],
				scenario: 'override-scene'
			}
		});
		assert.equal(res.success, true);
		assert.equal(res.metadata.mode, 'raw');
		assert.deepEqual(requests[0].req.ordered_prompts, ['char_description', 'chat_history']);
		assert.equal(requests[0].req.overrides?.scenario, 'override-scene');
	});

	it('triggers streaming automatically when onChunk is supplied even without enabled: true', async () => {
		const seen: string[] = [];
		const { runner, requests } = createHarness();

		const res = await runner.runCallGenerate({
			userInput: 'hi',
			streaming: {
				onChunk: (delta) => seen.push(delta)
			}
		});

		assert.equal(requests[0].kind, 'stream');
		assert.deepEqual(seen, ['Hello', ' world']);
		assert.equal(res.result, 'Hello world');
	});

	it('uses default api.generateCompatStream / generateCompatFull with real SSE frames', async () => {
		const origFetch = globalThis.fetch;
		const sseBody = [
			'event: reasoning',
			'data: {"delta":"think"}',
			'',
			'event: text',
			'data: {"delta":"Hel"}',
			'',
			'event: text',
			'data: {"delta":"lo"}',
			'',
			'event: done',
			'data: {"text":"Hello","reasoning":"think","finish":"stop"}',
			''
		].join('\n');

		const seenUrls: string[] = [];
		globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
			seenUrls.push(String(input));
			const body = init?.body ? JSON.parse(String(init.body)) : {};
			if (body.stream) {
				return new Response(sseBody, {
					status: 200,
					headers: { 'Content-Type': 'text/event-stream' }
				});
			}
			return new Response(JSON.stringify({ text: 'Full JSON' }), {
				status: 200,
				headers: { 'Content-Type': 'application/json' }
			});
		}) as typeof fetch;

		try {
			const events: RecordedEvent[] = [];
			const runner = new CompatGenerateRunner({
				getChatId: () => 7,
				emitEvent: (ev, ...args) => {
					events.push({ event: ev, args });
				}
			});

			const chunks: Array<{ delta: string; full: string }> = [];
			const streamRes = await runner.runCallGenerate({
				userInput: 'hi',
				shouldReturnReasoning: true,
				streaming: {
					enabled: true,
					onChunk: (delta, full) => chunks.push({ delta, full })
				}
			});

			assert.equal(streamRes.success, true);
			assert.deepEqual(chunks, [
				{ delta: 'Hel', full: 'Hel' },
				{ delta: 'lo', full: 'Hello' }
			]);
			assert.deepEqual(streamRes.result, {
				text: 'Hello',
				content: 'Hello',
				reasoning: 'think',
				finish: 'stop'
			});

			const fullRes = await runner.runGenerate({ user_input: 'full' });
			assert.equal(fullRes, 'Full JSON');
			assert.deepEqual(seenUrls, ['/api/chats/7/generate', '/api/chats/7/generate']);
			assert.ok(events.some((e) => e.event === STREAM_REASONING_RECEIVED_INCREMENTALLY));
		} finally {
			globalThis.fetch = origFetch;
		}
	});

	const errorCases: Array<{
		name: string;
		expectedCode: CallGenerateError['code'];
		run: () => Promise<unknown>;
	}> = [
		{
			name: 'rejects with TIMEOUT when generation exceeds timeoutMs',
			expectedCode: 'TIMEOUT',
			run: () => {
				const { runner } = createHarness({
					apiGenerateFull: async (_chatId, _req, signal) =>
						await new Promise<CompatGenerateResult>((_resolve, reject) => {
							signal?.addEventListener(
								'abort',
								() => {
									const err = new Error('aborted');
									err.name = 'AbortError';
									reject(err);
								},
								{ once: true }
							);
						})
				});
				return runner.runCallGenerate({ userInput: 'slow', timeoutMs: 25 });
			}
		},
		{
			name: 'rejects with ABORTED when cancelled via stopGenerationById',
			expectedCode: 'ABORTED',
			run: () => {
				const { runner } = createHarness({
					apiGenerateFull: async (_chatId, _req, signal) =>
						await new Promise<CompatGenerateResult>((_resolve, reject) => {
							signal?.addEventListener(
								'abort',
								() => {
									const err = new Error('cancelled by user');
									err.name = 'AbortError';
									reject(err);
								},
								{ once: true }
							);
						})
				});
				const promise = runner.runCallGenerate({ generationId: 'xb-cancel-1', userInput: 'wait' });
				setTimeout(() => {
					runner.stopGenerationById('xb-cancel-1');
				}, 10);
				return promise;
			}
		},
		{
			name: 'rejects with GENERATE_FAILED on request failure',
			expectedCode: 'GENERATE_FAILED',
			run: () => {
				const { runner } = createHarness({
					apiGenerateFull: async () => {
						throw new Error('server exploded');
					}
				});
				return runner.runCallGenerate({ userInput: 'boom' });
			}
		},
		{
			name: 'rejects with GENERATE_FAILED when there is no active chat',
			expectedCode: 'GENERATE_FAILED',
			run: () => {
				const { runner } = createHarness({ chatId: null });
				return runner.runCallGenerate({ userInput: 'no-chat' });
			}
		}
	];

	for (const tc of errorCases) {
		it(tc.name, async () => {
			await assert.rejects(tc.run, (err: unknown) => {
				const obj = err as CallGenerateError;
				assert.equal(obj.code, tc.expectedCode);
				assert.equal(typeof obj.message, 'string');
				assert.ok(obj.message.length > 0);
				assert.equal(typeof obj.details, 'object');
				assert.ok(obj.details !== null);
				return true;
			});
		});
	}

	it('defaults callGenerate timeout to 600_000ms', async (t) => {
		assert.equal(DEFAULT_CALL_GENERATE_TIMEOUT_MS, 600_000);
		t.mock.timers.enable({ apis: ['setTimeout'] });
		const { runner } = createHarness({
			apiGenerateFull: async (_chatId, _req, signal) =>
				await new Promise<CompatGenerateResult>((_resolve, reject) => {
					signal?.addEventListener(
						'abort',
						() => {
							const err = new Error('aborted');
							err.name = 'AbortError';
							reject(err);
						},
						{ once: true }
					);
				})
		});
		const pending = runner.runCallGenerate({ userInput: 'slow-default' });
		let settled = false;
		pending.then(
			() => {
				settled = true;
			},
			() => {
				settled = true;
			}
		);
		t.mock.timers.tick(599_999);
		await Promise.resolve();
		assert.equal(settled, false);
		t.mock.timers.tick(1);
		await assert.rejects(pending, (err: unknown) => {
			const obj = err as CallGenerateError;
			assert.equal(obj.code, 'TIMEOUT');
			assert.equal((obj.details as { timeoutMs?: number }).timeoutMs, 600_000);
			return true;
		});
	});
});
