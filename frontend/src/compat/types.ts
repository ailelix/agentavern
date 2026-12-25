import type {
	ChatLorebook,
	CompatBootstrapData,
	CompatGenerateCustomApi,
	CompatGenerateInject,
	CompatGenerateJsonSchema,
	CompatGenerateOverrides,
	CompatGeneratePromptMessage,
	CompatGenerateToolCall,
	CompatGenerateToolDef,
	RegexScript
} from '../lib/types.ts';
import type { CachedFloor } from './cache.ts';
import type { CharWorldbookNames, WorldbookEntryInput } from './worldbook.ts';

export type VariableScope =
	'global' | 'character' | 'chat' | 'message' | 'script' | 'preset' | 'extension';

export interface VariableOption {
	type?: VariableScope;
	message_id?: number | 'latest';
	script_id?: string;
	extension_id?: string;
}

export interface CompatChatMessage {
	message_id: number;
	name: string;
	role: 'system' | 'assistant' | 'user';
	is_hidden: boolean;
	message: string;
	data: Record<string, unknown>;
	extra: Record<string, unknown>;
	swipe_id?: number;
	swipes?: string[];
	swipes_data?: Record<string, unknown>[];
	swipes_info?: Record<string, unknown>[];
}

export interface GetChatMessagesOption {
	role?: 'all' | 'system' | 'assistant' | 'user';
	hide_state?: 'all' | 'hidden' | 'unhidden';
	include_swipes?: boolean;
}

export interface SetChatMessagesOption {
	refresh?: 'none' | 'affected' | 'all';
}

export interface CreateChatMessagesOption extends SetChatMessagesOption {
	insert_at?: number | 'end';
	insert_before?: number | 'end';
}

export interface ScriptButton {
	name: string;
	visible?: boolean;
}

export interface GenerateObjectResult {
	text: string;
	reasoning?: string;
	reasoning_signature?: string;
	tool_calls?: CompatGenerateToolCall[];
	finish?: string;
}

export type GenerateResult = string | GenerateObjectResult;

export interface GenerateOptions {
	preset_name?: string;
	generation_id?: string;
	user_input?: string;
	image?: string;
	should_stream?: boolean;
	should_return_reasoning?: boolean;
	should_silence?: boolean;
	ordered_prompts?: Array<string | CompatGeneratePromptMessage>;
	overrides?: CompatGenerateOverrides;
	injects?: CompatGenerateInject[];
	max_chat_history?: number | 'all';
	model?: string;
	temperature?: number;
	top_p?: number;
	max_tokens?: number;
	stop?: string[];
	custom_api?: CompatGenerateCustomApi;
	tools?: CompatGenerateToolDef[];
	json_schema?: CompatGenerateJsonSchema;
}

export interface CallGenerateOptions {
	userInput?: string;
	injections?: CompatGenerateInject[];
	streaming?: {
		enabled?: boolean;
		onChunk?: (chunk: string, accumulated: string) => void;
		onReasoningChunk?: (chunk: string, accumulated: string) => void;
	};
	orderedPrompts?: Array<string | CompatGeneratePromptMessage>;
	overrides?: CompatGenerateOverrides;
	presetName?: string;
	maxChatHistory?: number | 'all';
	customApi?: CompatGenerateCustomApi;
	tools?: CompatGenerateToolDef[];
	jsonSchema?: CompatGenerateJsonSchema;
	image?: string;
	shouldReturnReasoning?: boolean;
	shouldSilence?: boolean;
	generationId?: string;
}

export interface GenerateStreamChunk {
	delta: string;
	full: string;
	reasoningDelta?: string;
	reasoningFull?: string;
}

export interface GenerateStreamHandle {
	id: string;
	stream: AsyncIterable<GenerateStreamChunk>;
	done: Promise<GenerateResult>; // string | GenerateObjectResult
	cancel: () => void;
}

export interface FormatTavernRegexOptions {
	placement?: 'user_input' | 'ai_output' | 'slash_command' | 'world_info' | 'reasoning' | number;
	destination?: 'display' | 'prompt';
	is_markdown?: boolean;
	is_prompt?: boolean;
	is_edit?: boolean;
	depth?: number;
}

/** SillyTavern generate() types we can run: a reply to the user's latest message, or a new swipe. */
export type GenerateTurnType = 'normal' | 'regenerate' | 'swipe';

export interface CompatHostHooks {
	onToast?: (level: 'info' | 'success' | 'warning' | 'error', text: string) => void;
	onRefreshChat?: () => Promise<void>;
	onTriggerTurn?: () => Promise<void>;
	onNewChat?: () => Promise<void>;
	/** Replaces the text in the chat input box. */
	onSetInput?: (text: string) => void;
	/** Runs a turn and resolves once the reply is saved; rejects with the reason otherwise. */
	onGenerate?: (type: GenerateTurnType) => Promise<void>;
	/** Aborts the host's active chat generation stream; returns true if one was aborted. */
	onStopGeneration?: () => boolean;
	onScriptButtonsChange?: (scriptId: string, buttons: ScriptButton[]) => void;
	onVariablesChanged?: (scope: string, data: Record<string, unknown>, key?: string) => void;
	onStateChanged?: (floor: number, statData: Record<string, unknown>) => void;
	onLorebooksChange?: (chatLorebooks: ChatLorebook[]) => void;
}

export interface ScriptPromptInjection {
	id: string;
	content: string;
	role?: 'system' | 'user' | 'assistant' | string;
	position?: 'in_chat' | 'none' | 'before_prompt' | string;
	depth?: number;
	order?: number;
	filter?: string | ((...args: unknown[]) => boolean);
	scan?: boolean;
	should_scan?: boolean;
	once?: boolean;
}

export interface InjectPromptsOptions {
	once?: boolean;
}

export interface ThResourceDeps {
	getCardName: () => string;
	getChatId: () => number;
	getCharacterId: () => number;
	getActivePresetId: () => number | null;
	// Sync cache readers (populated via compat-bootstrap)
	getBootstrap: () => CompatBootstrapData;
	refreshBootstrap: () => Promise<void>;
	getFloors: () => CachedFloor[];
	getRegexes: () => { global: RegexScript[]; character: RegexScript[]; preset: RegexScript[] };
	setRegexesCache: (scope: 'global' | 'character' | 'preset', list: RegexScript[]) => void;
	getWorldbookOps: () => {
		createWorldbook: (name: string, entries?: WorldbookEntryInput[]) => Promise<boolean>;
		deleteWorldbook: (name: string) => Promise<boolean>;
		getCharWorldbookNames: (charName?: string) => CharWorldbookNames;
		rebindChatWorldbook: (name: string | null) => Promise<void>;
	};
	getScriptButtonsAll: () => Array<{ scriptId: string; buttons: ScriptButton[] }>;
	formatDisplayText: (
		raw: string,
		opts: { role: 'user' | 'assistant' | 'system'; depth: number }
	) => string;
	applyTavernRegex: (text: string, opts: FormatTavernRegexOptions) => string;
	retrieveMessageElement?: (messageId: number) => HTMLElement | null;
	refreshMessageView?: (messageId: number) => Promise<void>;
	emitEvent: (event: string, ...args: unknown[]) => Promise<void>;
	emitStickyEvent: (event: string, ...args: unknown[]) => Promise<void>;
	registerMacroLikeEntry: (regex: RegExp, replace: string | ((...args: string[]) => string)) => void;
	unregisterMacroLikeEntry: (regex: RegExp) => void;
	onChatListChanged?: () => Promise<void>;
}
