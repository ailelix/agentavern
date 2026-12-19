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

export interface GenerateOptions {
	generation_id?: string;
	user_input?: string;
	should_stream?: boolean;
	should_silence?: boolean;
	ordered_prompts?: Array<string | { role: 'system' | 'user' | 'assistant'; content: string }>;
	overrides?: Record<string, unknown>;
	injects?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
}

export interface CallGenerateOptions {
	userInput?: string;
	injections?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
	streaming?: {
		enabled?: boolean;
		onChunk?: (chunk: string, accumulated: string) => void;
	};
	orderedPrompts?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
}

/** SillyTavern generate() types we can run: a reply to the user's latest message, or a new swipe. */
export type GenerateTurnType = 'normal' | 'regenerate' | 'swipe';

export interface CompatHostHooks {
	onToast?: (level: 'info' | 'success' | 'warning' | 'error', text: string) => void;
	onRefreshChat?: () => Promise<void>;
	onTriggerTurn?: () => Promise<void>;
	onNewChat?: () => Promise<void>;
	/** Runs a turn and resolves once the reply is saved; rejects with the reason otherwise. */
	onGenerate?: (type: GenerateTurnType) => Promise<void>;
	/** Aborts the host's active chat generation stream; returns true if one was aborted. */
	onStopGeneration?: () => boolean;
	onScriptButtonsChange?: (scriptId: string, buttons: ScriptButton[]) => void;
	onVariablesChanged?: (scope: string, data: Record<string, unknown>, key?: string) => void;
	onStateChanged?: (floor: number, statData: Record<string, unknown>) => void;
	onLorebooksChange?: (chatLorebooks: import('../lib/types.ts').ChatLorebook[]) => void;
}

export interface ScriptPromptInjection {
	id: string;
	content: string;
	role?: 'system' | 'user' | 'assistant' | string;
	position?: 'in_chat' | 'none' | 'before_prompt' | string;
	depth?: number;
	scan?: boolean;
	should_scan?: boolean;
	once?: boolean;
}

export interface InjectPromptsOptions {
	once?: boolean;
}
