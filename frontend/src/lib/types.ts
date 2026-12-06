export interface AuthStatus {
	enabled: boolean;
	authenticated: boolean;
}

export interface MacroHit {
	location: string;
	macro: string;
}

export interface MVUReport {
	signals?: string[];
	init_var_entries?: string[];
	rule_entries?: string[];
	output_format_entries?: string[];
	bundle_scripts?: string[];
	zod_scripts?: string[];
}

export interface PTFeature {
	feature: string;
	handling: string; // 兼容 | 已转换 | 暂不显示
	entries?: string[];
}

export interface PTReport {
	features?: PTFeature[];
	hidden_render_count?: number;
}

export interface ImportReport {
	warnings?: string[];
	unsupported_macros?: MacroHit[];
	skipped_markers?: string[];
	assistant_entries?: string[];
	dropped_regex?: string[];
	mvu?: MVUReport;
	prompt_template?: PTReport;
}

export interface ImportResult {
	kind: 'card' | 'lorebook' | 'preset' | 'regex';
	id: number;
	report: ImportReport;
}

export interface CharacterListItem {
	id: number;
	name: string;
	avatar: string;
	tags: string[];
	is_mvu: boolean;
	chat_count: number;
}

export interface CardScriptSummary {
	id: number;
	name: string;
	enabled: boolean;
	is_mvu_bundle: boolean;
	is_mvu_zod: boolean;
}

export interface CardScriptFull extends CardScriptSummary {
	character_id: number;
	content: string;
	buttons: Array<{ name: string; visible?: boolean }>;
}

export interface RawStatePayload {
	data: Record<string, unknown>;
	schema: unknown;
}

export interface StateTemplateSummary {
	field_count: number;
	tuple_count: number;
	zod_warnings?: string[];
}

export interface CharacterDetail {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	description: string;
	personality: string;
	scenario: string;
	first_mes: string;
	alt_greetings: string[];
	mes_example: string;
	system_prompt: string;
	post_history_instructions: string;
	creator_notes: string;
	tags: string[];
	avatar: string;
	source_format: string;
	lorebook_id: number | null;
	footer_widget: string;
	report: ImportReport;
	state_template: StateTemplateSummary | null;
	card_scripts: CardScriptSummary[];
}

export interface LoreEntry {
	id: number;
	lorebook_id: number;
	source_uid: number;
	title: string;
	content: string;
	keys: string[];
	secondary_keys: string[];
	constant: boolean;
	enabled: boolean;
	zone: 'prefix' | 'tail' | 'search';
	position: number;
	order: number;
	has_ejs: boolean;
	mvu_role: '' | 'initvar' | 'rule' | 'output_format';
}

export interface PresetItem {
	id: number;
	name: string;
	created_at: string;
	updated_at: string;
	report: ImportReport;
}

export interface PresetEntry {
	id: number;
	preset_id: number;
	identifier: string;
	name: string;
	content: string;
	enabled: boolean;
	marker: boolean;
	order: number;
	zone: string;
	original_role: string;
	has_ejs: boolean;
}

export interface RegexScript {
	id: number;
	scope: 'global' | 'preset' | 'character';
	owner_id: number;
	name: string;
	find_regex: string;
	replace_string: string;
	trim_strings: string[];
	placement: number[];
	display_only: boolean;
	prompt_only: boolean;
	min_depth: number | null;
	max_depth: number | null;
	disabled: boolean;
	run_on_edit: boolean;
	substitute_regex: number;
	order: number;
}

export interface Persona {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	description: string;
	avatar_path: string;
	is_default: boolean;
}

export interface ConnectionParams {
	temperature?: number;
	top_p?: number;
	max_output_tokens?: number;
	dialect?: '' | 'deepseek';
}

export interface ConnectionView {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	provider: 'openai_chat' | 'openai_responses' | 'anthropic' | 'gemini';
	base_url: string;
	model: string;
	params?: ConnectionParams;
	has_key: boolean;
}

export interface ConnectionTestResult {
	ok: boolean;
	latency_ms: number;
	error: string;
}

export interface AppSettings {
	main_connection_id: number | null;
	background_connection_id: number | null;
	active_preset_id: number | null;
	agent_max_steps: number;
	review_enabled: boolean;
	state_extractor_enabled: boolean;
	raw_window_tokens: number;
	compaction_chunk_tokens: number;
	memory_update_mode: 'compaction' | 'every_reply';
	max_context_tokens: number;
	render_depth: number;
}

export interface ChatListItem {
	id: number;
	title: string;
	updated_at: string;
	floor_count: number;
}

export interface ToolStep {
	name: string;
	summary: string;
}

export interface SwipeInfo {
	index: number;
	total: number;
	siblings: number[];
}

export interface ChatMessage {
	id: number;
	role: 'user' | 'assistant' | 'system';
	content: string;
	status: string;
	floor: number;
	created_at: string;
	scratch: string;
	tool_steps: ToolStep[];
	swipe: SwipeInfo;
}

export interface ChatDisplayInfo {
	regex: RegexScript[];
	footer_widget: string;
	char_name: string;
	user_name: string;
	render_depth: number;
}

export interface ChatDetail {
	id: number;
	character_id: number;
	character_name: string;
	character_avatar: string;
	persona_id: number | null;
	persona_name: string;
	title: string;
	current_leaf_id: number | null;
	has_state: boolean;
	display: ChatDisplayInfo;
	created_at: string;
	updated_at: string;
	messages: ChatMessage[];
}

export interface TokenUsage {
	input: number;
	output: number;
	cache_read: number;
	cache_write: number;
	reasoning: number;
}

export interface AgentRun {
	id: number;
	chat_id: number;
	message_id: number | null;
	kind: string;
	status: string;
	error: string;
	steps: unknown;
	usage: TokenUsage;
	created_at: string;
	updated_at: string;
}

export interface MessageStatePayload {
	view: string;
	data: unknown;
	schema: unknown;
}

export interface MemoryDocument {
	abstract: string;
	profiles: Array<{ name: string; traits: string }>;
	relationships: Array<{ a: string; b: string; relation: string }>;
	timeline: Array<{
		chapter: string;
		entries: Array<{ summary: string; from: number; to: number }>;
	}>;
	items: Array<{ name: string; holder: string; note: string }>;
}

export interface MemoryVersion {
	id: number;
	chat_id: number;
	anchor_message_id: number;
	pending: boolean;
	created_at: string;
	document: MemoryDocument;
	formatted: string;
}

export interface ChatMemoryResponse {
	effective: MemoryVersion | null;
	latest: MemoryVersion | null;
}

export interface JobInfo {
	name: string;
	state: 'queued' | 'running';
	since: string;
}
