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
	zod_applied?: boolean;
}

export interface ERAReport {
	signals?: string[];
	rule_entries?: string[];
	output_format_entries?: string[];
	disabled_entries?: string[];
	bundle_scripts?: string[];
	unsupported?: string[];
}

export interface PTFeature {
	feature: string;
	handling: string; // 部分支持 | 已转换 | 仅识别（未转换） | 未支持 | 暂不显示
	entries?: string[];
}

export interface PTReport {
	features?: PTFeature[];
	hidden_render_count?: number;
}

export interface FieldImportStatus {
	field: string;
	status: string; // 'imported' | 'transformed' | 'runtime-partial' | 'unsupported'
	note?: string;
}

export interface ImportReport {
	warnings?: string[];
	unsupported_macros?: MacroHit[];
	skipped_markers?: string[];
	assistant_entries?: string[];
	dropped_regex?: string[];
	mvu?: MVUReport;
	era?: ERAReport;
	prompt_template?: PTReport;
	fields?: Array<{ field: string; status: string; note?: string }>;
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
	is_era_bundle: boolean;
}

export interface CardScriptFull extends CardScriptSummary {
	character_id: number;
	content: string;
	buttons: Array<{ name: string; visible?: boolean }>;
}

export interface PresetScript {
	key: string;
	name: string;
	content: string;
	enabled: boolean;
	buttons: Array<{ name: string; visible?: boolean }>;
}

export interface STPrompt {
	identifier: string;
	name: string;
	content: string;
	role: string;
	system_prompt: boolean;
	marker: boolean;
	injection_position: number;
	injection_depth: number;
	/** Our PresetEntry ID, used to save toggles made by scripts. */
	at_entry_id: number;
}

export interface STChatCompletionSettings {
	preset_settings_openai: string;
	prompts: STPrompt[];
	prompt_order: Array<{
		character_id: number;
		order: Array<{ identifier: string; enabled: boolean }>;
	}>;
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

export interface StateSchemaNode {
	type: string;
	described?: boolean;
	description?: string;
	rule?: string;
	extensible?: boolean;
	required?: string[];
	template?: unknown;
	properties?: Record<string, StateSchemaNode>;
	order?: string[];
	items?: StateSchemaNode;
	min?: number;
	max?: number;
	enum?: unknown[];
}

export interface StateSchema {
	root: StateSchemaNode | null;
}

export interface CharacterStateTemplate {
	schema: StateSchema;
	initial: unknown;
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
	nickname?: string;
	creator?: string;
	character_version?: string;
	group_only_greetings?: string[];
	source?: string[];
	assets?: unknown;
	creation_date?: number | null;
	modification_date?: number | null;
	spec_version?: string;
}

export interface CharacterPatch {
	name?: string;
	description?: string;
	personality?: string;
	scenario?: string;
	first_mes?: string;
	alt_greetings?: string[];
	mes_example?: string;
	system_prompt?: string;
	post_history_instructions?: string;
	creator_notes?: string;
	tags?: string[];
	lorebook_id?: number | null;
}

export interface LorebookItem {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	character_id: number | null;
	source_lorebook_id?: number | null;
	entry_count: number;
	chat_count: number;
	report: ImportReport;
}

export interface ChatLorebook {
	id: number;
	name: string;
	position: number;
	source_lorebook_id?: number | null;
	created_at: string;
	updated_at: string;
}

export type BackendVariableScope =
	'global' | 'character' | 'chat' | 'preset' | 'extension' | 'script';

export interface LoreSTConfig {
	depth?: number;
	role?: number;
	selective?: boolean;
	selective_logic?: number;
	probability?: number;
	use_probability?: boolean;
	group?: string;
	group_override?: boolean;
	group_weight?: number;
	scan_depth?: number;
	case_sensitive?: boolean;
	match_whole_words?: boolean;
	use_regex?: boolean;
	exclude_recursion?: boolean;
	prevent_recursion?: boolean;
	delay_until_recursion?: number;
	sticky?: number;
	cooldown?: number;
	delay?: number;
	triggers?: string[];
	outlet_name?: string;
	ignore_budget?: boolean;
	vectorized?: boolean;
	extra?: Record<string, unknown>;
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
	st_config?: LoreSTConfig | null;
}

export interface PresetItem {
	id: number;
	name: string;
	kind: 'writing' | 'background';
	builtin: boolean;
	profile_count: number;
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

export type RegexPatch = Partial<
	Pick<
		RegexScript,
		| 'name'
		| 'find_regex'
		| 'replace_string'
		| 'trim_strings'
		| 'placement'
		| 'display_only'
		| 'prompt_only'
		| 'min_depth'
		| 'max_depth'
		| 'disabled'
		| 'run_on_edit'
		| 'substitute_regex'
	>
>;

export interface Persona {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	description: string;
	avatar: string;
	avatar_path: string;
	is_default: boolean;
}

export type ProviderSource =
	| 'custom_openai_chat'
	| 'custom_openai_responses'
	| 'custom_anthropic'
	| 'custom_gemini'
	| 'bedrock'
	| 'azure'
	| 'vertex'
	| 'mistral'
	| 'xai'
	| 'deepseek'
	| 'minimax'
	| 'cohere'
	| 'groq'
	| 'perplexity'
	| 'openrouter'
	| 'cloudflare';

export interface ProviderConfig {
	station?: 'intl' | 'cn' | string;
	region?: string;
	auth_mode?: string;
	access_key_id?: string;
	deployment_urls?: boolean;
	api_version?: string;
	project?: string;
	location?: string;
	account_id?: string;
}

export interface ProviderSecretsInput {
	api_key?: string;
	secret_access_key?: string;
	session_token?: string;
	bearer_token?: string;
	service_account_json?: string;
}

export interface Provider {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	source: ProviderSource;
	base_url: string;
	config: ProviderConfig;
	has_secrets: boolean;
	secret_fields: string[];
}

export interface CatalogModel {
	provider_id: string;
	model_id: string;
	name: string;
	context: number;
	output: number;
	reasoning: boolean;
	reasoning_options: string[];
	temperature: boolean;
	tool_call: boolean;
	interleaved_field?: string;
	cost_input: number | null;
	cost_output: number | null;
	cost_reasoning: number | null;
	cost_cache_read: number | null;
	cost_cache_write: number | null;
}

export interface ProviderModelOverrides {
	context: number | null;
	output: number | null;
	cost_input: number | null;
	cost_output: number | null;
	cost_cache_read: number | null;
	cost_cache_write: number | null;
}

export interface ProviderModelItem {
	id: string;
	/** Catalog entry merged with the user's overrides. */
	catalog: CatalogModel | null;
	/** Only present for cached provider models. */
	overrides?: ProviderModelOverrides;
}

export interface CatalogStatus {
	updated_at: string | null;
	count: number;
}

export interface ModelProfile {
	id: number;
	created_at: string;
	updated_at: string;
	name: string;
	provider_id: number;
	provider_name: string;
	model_id: string;
	preset_id: number | null;
	preset_name: string;
	temperature: number | null;
	top_p: number | null;
	max_output_tokens: number | null;
	reasoning_effort: string;
	service_tier: string;
	max_steps: number;
	review_enabled: boolean;
	state_extractor_enabled: boolean;
	catalog: CatalogModel | null;
}

export interface AppearanceStats {
	profile: boolean;
	chars: boolean;
	duration: boolean;
	timestamp: boolean;
	floor: boolean;
	ttft: boolean;
	tps: boolean;
	cacheRate: boolean;
	cost: boolean;
}

export interface Appearance {
	accent: string;
	fontSize: number;
	avatarShape: 'circle' | 'square' | 'hidden';
	processDisplay: 'compact' | 'detailed';
	/** Max width of the chat column in px; 0 = fill the available width. */
	chatWidth: number;
	wallpaper: string;
	messageOpacity: number;
	stats: AppearanceStats;
}

export interface WallpaperItem {
	path: string;
	url: string;
}

export interface WikiSite {
	id: string;
	name: string;
	api_url: string;
	enabled: boolean;
	builtin: boolean;
}

export interface Settings {
	default_profile_id: number | null;
	background_provider_id: number | null;
	background_model: string;
	memory_update_mode: 'compaction' | 'every_reply';
	/** Whole percents of the chat model's context window. */
	memory_compact_ratio: number;
	memory_keep_ratio: number;
	render_depth: number;
	appearance: Partial<Appearance>;
	user_profile_enabled: boolean;
	user_profile_batch: number;
	web_search_enabled: boolean;
	wiki_sites: WikiSite[];
	web_contact: string;
}

export type UserProfileChatMode = '' | 'on' | 'off';

export interface UserProfileLastRun {
	status: string;
	error: string;
	model: string;
	cost_usd: number | null;
	cost_source?: string;
}

export interface UserProfileResponse {
	content: string;
	unprocessed: number;
	last_run_at: string | null;
	running: boolean;
	last_run: UserProfileLastRun | null;
}

export interface UserProfileScopeChat {
	id: number;
	title: string;
	mode: UserProfileChatMode;
	effective: boolean;
}

export interface UserProfileScopeCard {
	id: number;
	name: string;
	enabled: boolean;
	chats: UserProfileScopeChat[];
}

export interface ScopePatch {
	cards: { id: number; enabled: boolean }[];
	chats: { id: number; mode: UserProfileChatMode }[];
}

export type AppSettings = Settings;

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

export interface MessageRevision {
	kind: 'polish' | 'fix';
	instruction: string;
	edit_count: number;
	rewrite: boolean;
	tool_steps: ToolStep[];
	created_at: string;
}

export interface SwipeInfo {
	index: number;
	total: number;
	siblings: number[];
}

export interface TokenUsage {
	input: number;
	output: number;
	cache_read: number;
	cache_write: number;
	reasoning: number;
}

export interface ContextBreakdown {
	prompt_tokens: number;
	exact: boolean;
	categories: Record<string, number>;
	requests: number;
	review_usage: TokenUsage;
}

export interface MessageMetrics {
	profile_id: number | null;
	profile_name: string;
	model: string;
	ttft_ms: number | null;
	first_token_ms: number | null;
	tps: number | null;
	duration_ms: number;
	cost_usd: number | null;
	cost_source?: string;
	usage: TokenUsage;
	context: ContextBreakdown | null;
}

export interface ChatContextUsage {
	message_id: number;
	floor: number;
	model: string;
	breakdown: ContextBreakdown;
	context_window: number | null;
	compaction_trigger: number | null;
}

export interface UsageTotals {
	turns: number;
	runs: number;
	usage: TokenUsage;
	cost_usd: number | null;
	cost_source?: string;
	unpriced_runs: number;
	cache_hit_rate: number | null;
}

export interface ModelUsage {
	model: string;
	turns: number;
	runs: number;
	usage: TokenUsage;
	cost_usd: number | null;
	cost_source?: string;
}

export interface KindUsage {
	kind: string;
	runs: number;
	usage: TokenUsage;
	cost_usd: number | null;
	cost_source?: string;
}

export interface ChatUsage {
	context: ChatContextUsage | null;
	totals: UsageTotals;
	by_model: ModelUsage[];
	by_kind: KindUsage[];
	review_usage: TokenUsage;
}

export interface ContextPreview {
	current_tokens: number;
	available_tokens: number;
	fixed_min_tokens: number;
	context_window: number;
	status: 'ok' | 'needs_compaction' | 'too_small';
	estimated_chunks: number;
	model: string;
}

export interface ChatMessageSwipe {
	id: number;
	content: string;
	compat_vars: Record<string, unknown>;
	state_data: Record<string, unknown> | null;
	is_hidden?: boolean;
	extra?: Record<string, unknown>;
	created_at?: string;
}

export type SwipeSibling = ChatMessageSwipe;

export interface ChatMessage {
	id: number;
	role: 'user' | 'assistant' | 'system';
	content: string;
	status: string;
	floor: number;
	created_at: string;
	scratch: string;
	is_hidden?: boolean;
	extra?: Record<string, unknown>;
	tool_steps: ToolStep[];
	revisions?: MessageRevision[];
	swipe: SwipeInfo;
	metrics: MessageMetrics | null;
	swipes?: ChatMessageSwipe[];
}

export interface ChatDisplayInfo {
	regex: RegexScript[];
	footer_widget: string;
	char_name: string;
	user_name: string;
	render_depth: number;
}

export interface LiveInfo {
	kind: 'send' | 'regenerate' | 'polish';
	target_message_id: number;
	started_at: string;
	done: boolean;
}

export interface ChatDetail {
	id: number;
	character_id: number;
	character_name: string;
	character_avatar: string;
	persona_id: number | null;
	persona_name: string;
	persona_avatar: string;
	profile_id: number | null;
	profile_name: string;
	title: string;
	current_leaf_id: number | null;
	has_state: boolean;
	live?: LiveInfo | null;
	display: ChatDisplayInfo;
	created_at: string;
	updated_at: string;
	messages: ChatMessage[];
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
	profile_id: number | null;
	profile_name: string;
	model: string;
	ttft_ms: number | null;
	first_token_ms: number | null;
	tps: number | null;
	duration_ms: number;
	cost_usd: number | null;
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

export interface Skill {
	id: number;
	name: string;
	description: string;
	source_url: string;
	bytes: number;
	tokens: number;
	created_at: string;
	updated_at: string;
	content?: string;
}

export interface SkillCandidate {
	path: string;
	name: string;
	description: string;
	bytes: number;
	/** Set when this skill in the archive cannot be installed (e.g. too large); it is not selectable. */
	error?: string;
}

export type SkillInstallResult =
	| { skills: Skill[] }
	| { candidates: SkillCandidate[] };

// --- Compat Wave 2.5 DTOs ---

export interface CompatBootstrapPersona {
	id: number;
	name: string;
	description: string;
	avatar_url: string;
}

export interface CompatBootstrapPreset {
	id: number;
	name: string;
	kind: string;
	builtin: boolean;
	has_raw: boolean;
}

export interface CompatBootstrapCharacter {
	id: number;
	name: string;
	avatar: string;
}

export interface CompatBootstrapScriptTrees {
	character: CardScriptFull[];
	preset: PresetScript[];
}

export interface CompatBootstrapData {
	personas: CompatBootstrapPersona[];
	current_persona_id: number | null;
	presets: CompatBootstrapPreset[];
	in_use_preset_id: number | null;
	in_use_preset_raw: Record<string, unknown> | null;
	writing_presets_raw: Record<string, Record<string, unknown>>;
	profiles: string[];
	background_profile: string;
	characters: CompatBootstrapCharacter[];
	script_trees: CompatBootstrapScriptTrees;
	era?: boolean;
}

export interface CompatRenderItem {
	message_id: number;
	content_hash: string;
}

export interface CompatRenderRequest {
	leaf_id?: number;
	items?: CompatRenderItem[];
	eval_code?: string;
	extra_context?: Record<string, unknown>;
	refresh_world_info?: boolean;
	dry_run?: boolean;
	save?: boolean;
}

export interface CompatRenderResultItem {
	message_id: number;
	content_hash: string;
	before: string;
	after: string;
	message_formatting: boolean;
	is_iframe: boolean;
	error?: string;
}

export interface CompatRenderResponse {
	results: CompatRenderResultItem[];
	eval_result?: string;
	has_render_entries?: boolean;
	error?: string;
}

export interface CompatGeneratePromptMessage {
	role: 'system' | 'user' | 'assistant';
	content: string;
}

export interface CompatGenerateInject {
	role: 'system' | 'user' | 'assistant';
	content: string;
	position?: 'in_chat' | 'none' | 'before_prompt' | string;
	depth?: number;
	order?: number;
	filter?: string | ((...args: unknown[]) => boolean);
}

export interface CompatGenerateOverrides {
	world_info_before?: string;
	persona_description?: string;
	char_description?: string;
	char_personality?: string;
	scenario?: string;
	world_info_after?: string;
	dialogue_examples?: string;
	chat_history?: {
		prompts?: CompatGeneratePromptMessage[];
		[key: string]: unknown;
	};
	[key: string]: unknown;
}

export interface CompatGenerateToolDef {
	type: 'function' | string;
	function: {
		name: string;
		description?: string;
		parameters?: Record<string, unknown>;
	};
}

export interface CompatGenerateJsonSchema {
	name: string;
	schema: Record<string, unknown>;
}

export interface CompatGenerateCustomApi {
	proxy_preset?: string;
	apiurl?: string;
	key?: string;
	model?: string;
	source?: 'openai' | 'anthropic' | 'gemini' | string;
	max_tokens?: number;
	temperature?: number;
	top_p?: number;
	custom_include_body?: Record<string, unknown>;
	custom_exclude_body?: string[];
	custom_include_headers?: Record<string, string>;
}

export interface CompatGenerateToolCall {
	id: string;
	type: 'function' | string;
	function: {
		name: string;
		arguments: string;
	};
}

export interface CompatGenerateToolCallEvent {
	id: string;
	name: string;
	arguments: string;
}

export interface CompatGenerateRequest {
	mode: 'generate' | 'raw';
	stream?: boolean;
	return_reasoning?: boolean;
	user_input?: string;
	image?: string;
	prompts?: CompatGeneratePromptMessage[];
	ordered_prompts?: Array<string | CompatGeneratePromptMessage>;
	overrides?: CompatGenerateOverrides;
	injects?: CompatGenerateInject[];
	max_chat_history?: number;
	preset_name?: string;
	model?: string;
	temperature?: number;
	top_p?: number;
	max_tokens?: number;
	stop?: string[];
	tools?: CompatGenerateToolDef[];
	json_schema?: CompatGenerateJsonSchema;
	custom_api?: CompatGenerateCustomApi;
}

export interface CompatGenerateResult {
	text: string;
	reasoning?: string;
	reasoning_signature?: string;
	tool_calls?: CompatGenerateToolCall[];
	finish?: string;
}

export interface CompatGenerateSSECallbacks {
	onText?: (delta: string, full: string) => void;
	onReasoning?: (delta: string, full: string) => void;
	onToolCall?: (call: CompatGenerateToolCallEvent) => void;
	onDone?: (result: CompatGenerateResult) => void;
	onError?: (err: { code: string; message: string }) => void;
}

export interface MvuCommitRequest {
	expected_hash: string;
	data: Record<string, unknown>;
	compat_vars?: Record<string, unknown>;
	content?: string;
}

export interface MvuCommitResponse {
	ok: boolean;
	state_snapshot_id: number;
}

export interface SpliceDeleteMessagesRequest {
	leaf_id: number;
	floors: number[];
}

export interface SpliceDeleteMessagesResponse {
	deleted_floors: number[];
	current_leaf_id: number | null;
}

export interface RotateMessagesRequest {
	leaf_id: number;
	begin: number;
	middle: number;
	end: number;
}

export interface RotateMessagesResponse {
	ok: boolean;
	current_leaf_id: number;
}

export interface CompatFileUploadResponse {
	url: string;
}

export interface CompatModelsResponse {
	models: string[];
}
