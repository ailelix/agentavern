import { api } from '../lib/api.ts';
import type {
	CompatGenerateCustomApi,
	CompatGenerateInject,
	CompatGenerateOverrides,
	CompatGeneratePromptMessage,
	CompatGenerateRequest,
	CompatGenerateResult,
	CompatGenerateSSECallbacks,
	CompatGenerateToolCall
} from '../lib/types.ts';
import { iframe_events } from './events.ts';
import type {
	CallGenerateOptions,
	GenerateObjectResult,
	GenerateOptions,
	GenerateResult,
	GenerateStreamChunk,
	GenerateStreamHandle
} from './types.ts';

/**
 * Reasoning stream events aligned with JS-Slash-Runner (95e7051).
 * Kept as local literals until Task 6 adds them to `iframe_events`.
 */
export const STREAM_REASONING_RECEIVED_FULLY = 'js_stream_reasoning_received_fully';
export const STREAM_REASONING_RECEIVED_INCREMENTALLY = 'js_stream_reasoning_received_incrementally';

export const DEFAULT_CALL_GENERATE_TIMEOUT_MS = 300_000;

export const ORDERED_PROMPT_PLACEHOLDERS = [
	'world_info_before',
	'persona_description',
	'char_description',
	'char_personality',
	'scenario',
	'world_info_after',
	'dialogue_examples',
	'chat_history',
	'user_input'
] as const;

export type OrderedPromptPlaceholder = (typeof ORDERED_PROMPT_PLACEHOLDERS)[number];

const ORDERED_PROMPT_PLACEHOLDER_SET = new Set<string>(ORDERED_PROMPT_PLACEHOLDERS);

const COMPONENT_KEY_MAP: Record<string, OrderedPromptPlaceholder> = {
	worldInfoBefore: 'world_info_before',
	world_info_before: 'world_info_before',
	personaDescription: 'persona_description',
	persona_description: 'persona_description',
	charDescription: 'char_description',
	char_description: 'char_description',
	charPersonality: 'char_personality',
	char_personality: 'char_personality',
	scenario: 'scenario',
	worldInfoAfter: 'world_info_after',
	world_info_after: 'world_info_after',
	dialogueExamples: 'dialogue_examples',
	dialogue_examples: 'dialogue_examples',
	chatHistory: 'chat_history',
	chat_history: 'chat_history',
	userInput: 'user_input',
	user_input: 'user_input'
};

export type GenerateRichResult = GenerateObjectResult & { content: string };

export interface CompatGenerateRunnerDeps {
	getChatId: () => number | null | undefined;
	emitEvent: (event: string, ...args: unknown[]) => unknown | Promise<unknown>;
	getActiveInjects?: () => CompatGenerateInject[];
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
	onStopMainGeneration?: () => boolean;
}

export type CallGenerateComponents =
	| string[]
	| {
			list?: string[];
			[key: string]: boolean | string | string[] | Record<string, unknown> | undefined;
	  };

export interface CallGenerateExtendedOptions extends CallGenerateOptions {
	/** Alias for presetName in LittleWhiteBox callGenerate. */
	preset?: string;
	/** Component overrides or prompt inclusion flags mapped to overrides / ordered_prompts. */
	components?: CallGenerateComponents;
	/** Wrapper allowing `api.overrides` from LittleWhiteBox callers. */
	api?: {
		overrides?: CompatGenerateOverrides;
		[key: string]: unknown;
	};
	/** Timeout in milliseconds (defaults to 300s). */
	timeoutMs?: number;
}

export interface CallGenerateSuccessResult {
	success: true;
	result: GenerateResult;
	sessionId: string;
	metadata: {
		mode: 'generate' | 'raw';
		streamed: boolean;
		durationMs: number;
		finish?: string;
		toolCalls?: CompatGenerateToolCall[];
	};
}

export type CallGenerateErrorCode = 'TIMEOUT' | 'ABORTED' | 'GENERATE_FAILED';

export interface CallGenerateError {
	code: CallGenerateErrorCode;
	message: string;
	details: Record<string, unknown>;
}

function normalizeRole(role: unknown): 'system' | 'user' | 'assistant' {
	if (role === 'user' || role === 'assistant' || role === 'system') {
		return role;
	}
	return 'system';
}

function normalizeInjects(list: CompatGenerateInject[]): CompatGenerateInject[] {
	const out: CompatGenerateInject[] = [];
	for (const entry of list) {
		if (!entry || typeof entry !== 'object' || typeof entry.content !== 'string') {
			continue;
		}
		const normalized: CompatGenerateInject = {
			role: normalizeRole(entry.role),
			content: entry.content
		};
		if (entry.position !== undefined) normalized.position = entry.position;
		if (entry.depth !== undefined) normalized.depth = entry.depth;
		if (entry.order !== undefined) normalized.order = entry.order;
		out.push(normalized);
	}
	return out;
}

function normalizeOrderedPrompts(
	items: Array<string | CompatGeneratePromptMessage>
): Array<string | CompatGeneratePromptMessage> {
	const out: Array<string | CompatGeneratePromptMessage> = [];
	for (const item of items) {
		if (typeof item === 'string') {
			if (ORDERED_PROMPT_PLACEHOLDER_SET.has(item)) {
				out.push(item);
			}
			continue;
		}
		if (item && typeof item === 'object' && typeof item.content === 'string') {
			out.push({
				role: normalizeRole(item.role),
				content: item.content
			});
		}
	}
	return out;
}

function cloneOverrides(overrides: CompatGenerateOverrides): CompatGenerateOverrides {
	const cloned: CompatGenerateOverrides = { ...overrides };
	if (overrides.chat_history && typeof overrides.chat_history === 'object') {
		const ch = { ...overrides.chat_history };
		if (Array.isArray(overrides.chat_history.prompts)) {
			ch.prompts = overrides.chat_history.prompts.map((p) => ({
				role: normalizeRole(p.role),
				content: p.content
			}));
		}
		cloned.chat_history = ch;
	}
	return cloned;
}

function cloneCustomApi(customApi: CompatGenerateCustomApi): CompatGenerateCustomApi {
	const out: CompatGenerateCustomApi = {};
	if (customApi.proxy_preset !== undefined) out.proxy_preset = customApi.proxy_preset;
	if (customApi.apiurl !== undefined) out.apiurl = customApi.apiurl;
	if (customApi.key !== undefined) out.key = customApi.key;
	if (customApi.model !== undefined) out.model = customApi.model;
	if (customApi.source !== undefined) out.source = customApi.source;
	if (customApi.max_tokens !== undefined) out.max_tokens = customApi.max_tokens;
	if (customApi.temperature !== undefined) out.temperature = customApi.temperature;
	if (customApi.top_p !== undefined) out.top_p = customApi.top_p;
	if (customApi.custom_include_body !== undefined) {
		out.custom_include_body = { ...customApi.custom_include_body };
	}
	if (Array.isArray(customApi.custom_exclude_body)) {
		out.custom_exclude_body = [...customApi.custom_exclude_body];
	}
	if (customApi.custom_include_headers !== undefined) {
		out.custom_include_headers = { ...customApi.custom_include_headers };
	}
	return out;
}

function normalizeToolCalls(raw: unknown): CompatGenerateToolCall[] | undefined {
	if (!Array.isArray(raw) || raw.length === 0) {
		return undefined;
	}
	const calls: CompatGenerateToolCall[] = [];
	for (const entry of raw) {
		if (!entry || typeof entry !== 'object') continue;
		const rec = entry as Record<string, unknown>;
		const fn =
			rec.function && typeof rec.function === 'object'
				? (rec.function as Record<string, unknown>)
				: undefined;
		const name =
			typeof fn?.name === 'string' ? fn.name : typeof rec.name === 'string' ? rec.name : '';
		const rawArgs = fn?.arguments !== undefined ? fn.arguments : (rec.arguments ?? rec.input);
		let argsStr: string;
		if (typeof rawArgs === 'string') {
			argsStr = rawArgs;
		} else if (rawArgs === undefined || rawArgs === null) {
			argsStr = '{}';
		} else {
			argsStr = JSON.stringify(rawArgs);
		}
		calls.push({
			id: typeof rec.id === 'string' ? rec.id : '',
			type: typeof rec.type === 'string' && rec.type ? rec.type : 'function',
			function: {
				name,
				arguments: argsStr
			}
		});
	}
	return calls.length > 0 ? calls : undefined;
}

function formatGenerateResult(
	raw: CompatGenerateResult,
	shouldReturnReasoning: boolean
): GenerateResult {
	const text = typeof raw.text === 'string' ? raw.text : '';
	const toolCalls = normalizeToolCalls(raw.tool_calls);
	if (shouldReturnReasoning || toolCalls) {
		const rich: GenerateRichResult = {
			text,
			content: text
		};
		if (raw.reasoning !== undefined && raw.reasoning !== '') {
			rich.reasoning = raw.reasoning;
		}
		if (raw.reasoning_signature !== undefined && raw.reasoning_signature !== '') {
			rich.reasoning_signature = raw.reasoning_signature;
		}
		if (toolCalls) {
			rich.tool_calls = toolCalls;
		}
		if (raw.finish !== undefined && raw.finish !== '') {
			rich.finish = raw.finish;
		}
		return rich;
	}
	return text;
}

function createAbortError(message = 'Generation aborted'): Error {
	const err = new Error(message);
	err.name = 'AbortError';
	return err;
}

function isAbortError(err: unknown): boolean {
	if (!err || typeof err !== 'object') return false;
	const name = (err as { name?: unknown }).name;
	return name === 'AbortError';
}

function toCallGenerateError(
	err: unknown,
	sessionId: string,
	timedOut: boolean,
	aborted: boolean,
	timeoutMs: number
): CallGenerateError {
	if (timedOut) {
		return {
			code: 'TIMEOUT',
			message: `Generation timed out after ${timeoutMs}ms`,
			details: { sessionId, timeoutMs }
		};
	}
	if (aborted || isAbortError(err)) {
		const message = err instanceof Error && err.message ? err.message : 'Generation aborted';
		return {
			code: 'ABORTED',
			message,
			details: { sessionId }
		};
	}
	const message = err instanceof Error && err.message ? err.message : String(err);
	const details: Record<string, unknown> = { sessionId };
	if (err && typeof err === 'object') {
		const rec = err as Record<string, unknown>;
		if (typeof rec.status === 'number') details.status = rec.status;
		if (typeof rec.code === 'string') details.apiCode = rec.code;
	}
	return {
		code: 'GENERATE_FAILED',
		message,
		details
	};
}

interface AsyncChunkQueue {
	iterable: AsyncIterable<GenerateStreamChunk>;
	push: (chunk: GenerateStreamChunk) => void;
	finish: () => void;
	fail: (err: unknown) => void;
}

function createAsyncChunkQueue(): AsyncChunkQueue {
	const buffer: GenerateStreamChunk[] = [];
	const waiters: Array<{
		resolve: (res: IteratorResult<GenerateStreamChunk>) => void;
		reject: (err: unknown) => void;
	}> = [];
	let done = false;
	let failed = false;
	let failure: unknown;
	let consumerClosed = false;

	const push = (chunk: GenerateStreamChunk) => {
		if (done || consumerClosed) return;
		const waiter = waiters.shift();
		if (waiter) {
			waiter.resolve({ value: chunk, done: false });
		} else {
			buffer.push(chunk);
		}
	};

	const finish = () => {
		if (done) return;
		done = true;
		while (waiters.length > 0) {
			const waiter = waiters.shift()!;
			waiter.resolve({ value: undefined, done: true });
		}
	};

	const fail = (err: unknown) => {
		if (done) return;
		done = true;
		failed = true;
		failure = err;
		while (waiters.length > 0) {
			const waiter = waiters.shift()!;
			waiter.reject(err);
		}
	};

	const iterable: AsyncIterable<GenerateStreamChunk> = {
		[Symbol.asyncIterator](): AsyncIterator<GenerateStreamChunk> {
			return {
				next(): Promise<IteratorResult<GenerateStreamChunk>> {
					if (buffer.length > 0) {
						return Promise.resolve({ value: buffer.shift()!, done: false });
					}
					if (failed) {
						failed = false;
						const err = failure;
						failure = undefined;
						return Promise.reject(err);
					}
					if (done || consumerClosed) {
						return Promise.resolve({ value: undefined, done: true });
					}
					return new Promise<IteratorResult<GenerateStreamChunk>>((resolve, reject) => {
						waiters.push({ resolve, reject });
					});
				},
				return(): Promise<IteratorResult<GenerateStreamChunk>> {
					consumerClosed = true;
					buffer.length = 0;
					while (waiters.length > 0) {
						const waiter = waiters.shift()!;
						waiter.resolve({ value: undefined, done: true });
					}
					return Promise.resolve({ value: undefined, done: true });
				}
			};
		}
	};

	return { iterable, push, finish, fail };
}

function resolveCallGenerateOptions(opts: CallGenerateExtendedOptions): {
	mode: 'generate' | 'raw';
	config: GenerateOptions;
} {
	const mergedOverrides: CompatGenerateOverrides = {};
	if (opts.api?.overrides && typeof opts.api.overrides === 'object') {
		Object.assign(mergedOverrides, cloneOverrides(opts.api.overrides));
	}

	let orderedFromComponents: Array<string | CompatGeneratePromptMessage> | undefined;
	let hasComponentExclusion = false;

	if (Array.isArray(opts.components)) {
		const mapped: string[] = [];
		for (const rawKey of opts.components) {
			const key = COMPONENT_KEY_MAP[rawKey];
			if (key) mapped.push(key);
		}
		if (mapped.length > 0) {
			orderedFromComponents = mapped;
		}
	} else if (opts.components && typeof opts.components === 'object') {
		if (Array.isArray(opts.components.list)) {
			const mapped: string[] = [];
			for (const rawKey of opts.components.list) {
				if (typeof rawKey !== 'string') continue;
				const key = COMPONENT_KEY_MAP[rawKey];
				if (key) mapped.push(key);
			}
			if (mapped.length > 0) {
				orderedFromComponents = mapped;
			}
		}

		const enabled: OrderedPromptPlaceholder[] = [];
		const excluded = new Set<OrderedPromptPlaceholder>();
		let hasTrueFlag = false;

		for (const [rawKey, value] of Object.entries(opts.components)) {
			if (rawKey === 'list') continue;
			const key = COMPONENT_KEY_MAP[rawKey];
			if (!key) continue;

			if (value === false) {
				excluded.add(key);
				hasComponentExclusion = true;
				continue;
			}
			if (value === true) {
				hasTrueFlag = true;
				enabled.push(key);
				continue;
			}
			if (typeof value === 'string') {
				if (key !== 'user_input' && key !== 'chat_history') {
					mergedOverrides[key] = value;
				}
				enabled.push(key);
				continue;
			}
			if (key === 'chat_history' && value && typeof value === 'object') {
				mergedOverrides.chat_history = value as CompatGenerateOverrides['chat_history'];
				enabled.push(key);
			}
		}

		if (!orderedFromComponents) {
			if (hasComponentExclusion) {
				orderedFromComponents = ORDERED_PROMPT_PLACEHOLDERS.filter((p) => !excluded.has(p));
			} else if (hasTrueFlag && enabled.length > 0) {
				orderedFromComponents = enabled;
			}
		}
	}

	if (opts.overrides && typeof opts.overrides === 'object') {
		Object.assign(mergedOverrides, cloneOverrides(opts.overrides));
	}

	const orderedPrompts =
		opts.orderedPrompts !== undefined ? opts.orderedPrompts : orderedFromComponents;
	const presetName = opts.presetName ?? opts.preset;
	const hasExplicitOrderedPrompts = Array.isArray(orderedPrompts) && orderedPrompts.length > 0;
	const mode: 'generate' | 'raw' = hasExplicitOrderedPrompts ? 'raw' : 'generate';

	const config: GenerateOptions = {};
	if (presetName !== undefined) config.preset_name = presetName;
	if (opts.generationId !== undefined) config.generation_id = opts.generationId;
	if (opts.userInput !== undefined) config.user_input = opts.userInput;
	if (opts.image !== undefined) config.image = opts.image;
	if (opts.shouldReturnReasoning !== undefined) {
		config.should_return_reasoning = opts.shouldReturnReasoning;
	}
	if (opts.shouldSilence !== undefined) config.should_silence = opts.shouldSilence;
	if (hasExplicitOrderedPrompts) config.ordered_prompts = orderedPrompts;
	if (Object.keys(mergedOverrides).length > 0) config.overrides = mergedOverrides;
	if (opts.injections !== undefined) config.injects = opts.injections;
	if (opts.maxChatHistory !== undefined) config.max_chat_history = opts.maxChatHistory;
	if (opts.customApi !== undefined) config.custom_api = opts.customApi;
	if (opts.tools !== undefined) config.tools = opts.tools;
	if (opts.jsonSchema !== undefined) config.json_schema = opts.jsonSchema;

	return { mode, config };
}

export class CompatGenerateRunner {
	private readonly getChatId: CompatGenerateRunnerDeps['getChatId'];
	private readonly emitEvent: CompatGenerateRunnerDeps['emitEvent'];
	private readonly getActiveInjects?: CompatGenerateRunnerDeps['getActiveInjects'];
	private readonly apiGenerateStream: NonNullable<CompatGenerateRunnerDeps['apiGenerateStream']>;
	private readonly apiGenerateFull: NonNullable<CompatGenerateRunnerDeps['apiGenerateFull']>;
	private readonly onStopMainGeneration?: CompatGenerateRunnerDeps['onStopMainGeneration'];
	private readonly activeGenerations = new Map<string, AbortController>();

	constructor(deps: CompatGenerateRunnerDeps) {
		this.getChatId = deps.getChatId;
		this.emitEvent = deps.emitEvent;
		this.getActiveInjects = deps.getActiveInjects;
		this.apiGenerateStream = deps.apiGenerateStream ?? api.generateCompatStream;
		this.apiGenerateFull = deps.apiGenerateFull ?? api.generateCompatFull;
		this.onStopMainGeneration = deps.onStopMainGeneration;
	}

	private buildRequest(
		mode: 'generate' | 'raw',
		config: GenerateOptions,
		shouldStream: boolean
	): CompatGenerateRequest {
		const req: CompatGenerateRequest = {
			mode,
			stream: shouldStream
		};

		if (config.should_return_reasoning !== undefined) {
			req.return_reasoning = Boolean(config.should_return_reasoning);
		}
		if (typeof config.preset_name === 'string' && config.preset_name.length > 0) {
			req.preset_name = config.preset_name;
		}
		if (config.user_input !== undefined) {
			req.user_input = config.user_input;
		}
		if (typeof config.image === 'string' && config.image.length > 0) {
			req.image = config.image;
		}
		if (config.overrides && typeof config.overrides === 'object') {
			req.overrides = cloneOverrides(config.overrides);
		}

		// C8: in `generate` mode merge active script injects with per-call injects.
		const mergedInjects: CompatGenerateInject[] = [];
		if (mode === 'generate') {
			const active = this.getActiveInjects?.();
			if (Array.isArray(active) && active.length > 0) {
				mergedInjects.push(...active);
			}
		}
		if (Array.isArray(config.injects) && config.injects.length > 0) {
			mergedInjects.push(...config.injects);
		}
		const normalizedInjects = normalizeInjects(mergedInjects);
		if (normalizedInjects.length > 0) {
			req.injects = normalizedInjects;
		}

		if (typeof config.max_chat_history === 'number' && Number.isFinite(config.max_chat_history)) {
			req.max_chat_history = Math.max(0, Math.floor(config.max_chat_history));
		}
		if (typeof config.model === 'string' && config.model.length > 0) {
			req.model = config.model;
		}
		if (typeof config.temperature === 'number' && Number.isFinite(config.temperature)) {
			req.temperature = config.temperature;
		}
		if (typeof config.top_p === 'number' && Number.isFinite(config.top_p)) {
			req.top_p = config.top_p;
		}
		if (typeof config.max_tokens === 'number' && Number.isFinite(config.max_tokens)) {
			req.max_tokens = Math.max(1, Math.floor(config.max_tokens));
		}
		if (Array.isArray(config.stop) && config.stop.length > 0) {
			const stops = config.stop.filter((s) => typeof s === 'string' && s.length > 0);
			if (stops.length > 0) {
				req.stop = stops;
			}
		}
		if (config.custom_api && typeof config.custom_api === 'object') {
			req.custom_api = cloneCustomApi(config.custom_api);
		}
		if (Array.isArray(config.tools) && config.tools.length > 0) {
			req.tools = config.tools.map((t) => ({
				type: t.type,
				function: { ...t.function }
			}));
		}
		if (config.json_schema && typeof config.json_schema === 'object') {
			req.json_schema = {
				name: config.json_schema.name,
				schema: { ...config.json_schema.schema }
			};
		}
		if (Array.isArray(config.ordered_prompts)) {
			const ordered = normalizeOrderedPrompts(config.ordered_prompts);
			if (ordered.length > 0) {
				req.ordered_prompts = ordered;
			}
		}

		return req;
	}

	private genIdFor(mode: 'generate' | 'raw', requested?: string): string {
		if (requested) return requested;
		const prefix = mode === 'raw' ? 'genraw' : 'gen';
		return `${prefix}-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
	}

	startStream(mode: 'generate' | 'raw', config: GenerateOptions = {}): GenerateStreamHandle {
		return this.startInternal(mode, config, true);
	}

	private startInternal(
		mode: 'generate' | 'raw',
		config: GenerateOptions,
		defaultStream: boolean,
		onRawMeta?: (meta: { finish?: string; toolCalls?: CompatGenerateToolCall[] }) => void
	): GenerateStreamHandle {
		const chatId = this.getChatId();
		if (!chatId) {
			throw new Error('no active chat');
		}

		const genId = this.genIdFor(mode, config.generation_id);
		const shouldStream =
			config.should_stream === undefined ? defaultStream : Boolean(config.should_stream);
		const shouldReturnReasoning = Boolean(config.should_return_reasoning);
		const eventType = mode === 'raw' ? 'generateRaw' : 'generate';
		const req = this.buildRequest(mode, config, shouldStream);

		const ctrl = new AbortController();
		this.activeGenerations.set(genId, ctrl);

		const queue = createAsyncChunkQueue();
		let eventChain = Promise.resolve();
		const enqueueEvent = (event: string, ...args: unknown[]): Promise<void> => {
			eventChain = eventChain
				.then(() => this.emitEvent(event, ...args))
				.then(
					() => undefined,
					() => undefined
				);
			return eventChain;
		};

		const cancel = () => {
			if (this.activeGenerations.get(genId) === ctrl) {
				this.activeGenerations.delete(genId);
			}
			if (!ctrl.signal.aborted) {
				ctrl.abort();
			}
		};

		const done: Promise<GenerateResult> = (async () => {
			let finalText = '';
			let finalReasoning = '';

			await enqueueEvent(iframe_events.GENERATION_REQUESTED, genId, eventType, config);
			await enqueueEvent(iframe_events.GENERATION_STARTED, genId);

			try {
				if (ctrl.signal.aborted) {
					throw createAbortError();
				}

				let raw: CompatGenerateResult;
				if (shouldStream) {
					raw = await this.apiGenerateStream(
						chatId,
						req,
						{
							onText: (delta, full) => {
								if (!delta) return;
								finalText = full;
								queue.push({
									delta,
									full,
									...(finalReasoning ? { reasoningFull: finalReasoning } : {})
								});
								void enqueueEvent(iframe_events.STREAM_TOKEN_RECEIVED_FULLY, full, genId);
								void enqueueEvent(iframe_events.STREAM_TOKEN_RECEIVED_INCREMENTALLY, delta, genId);
							},
							onReasoning: (delta, full) => {
								if (!delta) return;
								finalReasoning = full;
								queue.push({
									delta: '',
									full: finalText,
									reasoningDelta: delta,
									reasoningFull: full
								});
								void enqueueEvent(STREAM_REASONING_RECEIVED_FULLY, full, genId);
								void enqueueEvent(STREAM_REASONING_RECEIVED_INCREMENTALLY, delta, genId);
							}
						},
						ctrl.signal
					);
				} else {
					raw = await this.apiGenerateFull(chatId, req, ctrl.signal);
				}

				if (ctrl.signal.aborted) {
					throw createAbortError();
				}

				finalText = typeof raw.text === 'string' ? raw.text : finalText;
				if (typeof raw.reasoning === 'string' && raw.reasoning.length > 0) {
					finalReasoning = raw.reasoning;
				}

				if (!shouldStream && (finalText || finalReasoning)) {
					queue.push({
						delta: finalText,
						full: finalText,
						...(finalReasoning
							? { reasoningDelta: finalReasoning, reasoningFull: finalReasoning }
							: {})
					});
				}
				queue.finish();

				if (finalReasoning) {
					await enqueueEvent(iframe_events.GENERATION_ENDED, finalText, genId, finalReasoning);
				} else {
					await enqueueEvent(iframe_events.GENERATION_ENDED, finalText, genId);
				}

				const formatted = formatGenerateResult(raw, shouldReturnReasoning);
				if (onRawMeta) {
					const toolCalls = normalizeToolCalls(raw.tool_calls);
					onRawMeta({
						...(typeof raw.finish === 'string' && raw.finish ? { finish: raw.finish } : {}),
						...(toolCalls ? { toolCalls } : {})
					});
				}
				return formatted;
			} catch (err) {
				queue.fail(err);
				if (finalReasoning) {
					await enqueueEvent(iframe_events.GENERATION_ENDED, finalText, genId, finalReasoning);
				} else {
					await enqueueEvent(iframe_events.GENERATION_ENDED, finalText, genId);
				}
				throw err;
			} finally {
				if (this.activeGenerations.get(genId) === ctrl) {
					this.activeGenerations.delete(genId);
				}
			}
		})();

		return {
			id: genId,
			stream: queue.iterable,
			done,
			cancel
		};
	}

	async runGenerate(config: GenerateOptions = {}): Promise<GenerateResult> {
		const handle = this.startInternal('generate', config, false);
		return await handle.done;
	}

	async runGenerateRaw(config: GenerateOptions = {}): Promise<GenerateResult> {
		const handle = this.startInternal('raw', config, false);
		return await handle.done;
	}

	stopGenerationById = (generationId: string): boolean => {
		if (!generationId) return false;
		const ctrl = this.activeGenerations.get(generationId);
		if (!ctrl) return false;
		this.activeGenerations.delete(generationId);
		ctrl.abort();
		return true;
	};

	stopAllGeneration = (): boolean => {
		let stopped = false;
		if (this.activeGenerations.size > 0) {
			const ctrls = [...this.activeGenerations.values()];
			this.activeGenerations.clear();
			for (const ctrl of ctrls) {
				ctrl.abort();
			}
			stopped = true;
		}
		if (this.onStopMainGeneration?.()) {
			stopped = true;
		}
		return stopped;
	};

	async runCallGenerate(
		opts: CallGenerateExtendedOptions = {}
	): Promise<CallGenerateSuccessResult> {
		const startedAt = Date.now();
		const sessionId =
			opts.generationId || `xb-${startedAt}-${Math.random().toString(36).slice(2, 6)}`;
		const timeoutMs =
			typeof opts.timeoutMs === 'number' && Number.isFinite(opts.timeoutMs) && opts.timeoutMs > 0
				? opts.timeoutMs
				: DEFAULT_CALL_GENERATE_TIMEOUT_MS;

		const chatId = this.getChatId();
		if (!chatId) {
			throw toCallGenerateError(new Error('no active chat'), sessionId, false, false, timeoutMs);
		}

		const useStream = Boolean(
			opts.streaming?.enabled || opts.streaming?.onChunk || opts.streaming?.onReasoningChunk
		);
		const { mode, config } = resolveCallGenerateOptions(opts);
		let rawMeta: { finish?: string; toolCalls?: CompatGenerateToolCall[] } = {};
		const handle = this.startInternal(
			mode,
			{
				...config,
				generation_id: sessionId,
				should_stream: useStream
			},
			useStream,
			(meta) => {
				rawMeta = meta;
			}
		);
		// Prevent unhandled rejection if the stream iterator rejects before `handle.done` is awaited.
		handle.done.catch(() => {});

		let timedOut = false;
		let timer: ReturnType<typeof setTimeout> | undefined;

		const timeoutPromise = new Promise<never>((_resolve, reject) => {
			timer = setTimeout(() => {
				timedOut = true;
				handle.cancel();
				reject(
					toCallGenerateError(
						new Error(`Generation timed out after ${timeoutMs}ms`),
						sessionId,
						true,
						false,
						timeoutMs
					)
				);
			}, timeoutMs);
		});

		const consumeTask = (async () => {
			if (useStream) {
				for await (const chunk of handle.stream) {
					if (chunk.delta && opts.streaming?.onChunk) {
						opts.streaming.onChunk(chunk.delta, chunk.full);
					}
					if (chunk.reasoningDelta && opts.streaming?.onReasoningChunk) {
						opts.streaming.onReasoningChunk(
							chunk.reasoningDelta,
							chunk.reasoningFull ?? chunk.reasoningDelta
						);
					}
				}
			}
			return await handle.done;
		})();
		consumeTask.catch(() => {});

		try {
			const result = await Promise.race([consumeTask, timeoutPromise]);
			const metadata: CallGenerateSuccessResult['metadata'] = {
				mode,
				streamed: useStream,
				durationMs: Date.now() - startedAt
			};
			if (rawMeta.finish) metadata.finish = rawMeta.finish;
			if (rawMeta.toolCalls && rawMeta.toolCalls.length > 0) {
				metadata.toolCalls = rawMeta.toolCalls;
			}
			return {
				success: true,
				result,
				sessionId,
				metadata
			};
		} catch (err) {
			if (
				err &&
				typeof err === 'object' &&
				'code' in err &&
				'message' in err &&
				'details' in err &&
				((err as CallGenerateError).code === 'TIMEOUT' ||
					(err as CallGenerateError).code === 'ABORTED' ||
					(err as CallGenerateError).code === 'GENERATE_FAILED')
			) {
				throw err;
			}
			throw toCallGenerateError(err, sessionId, timedOut, isAbortError(err), timeoutMs);
		} finally {
			if (timer !== undefined) {
				clearTimeout(timer);
			}
		}
	}
}
