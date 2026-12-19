import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type {
	CharacterDetail,
	CharacterPatch,
	CompatBootstrapCharacter,
	CompatBootstrapPersona,
	CompatBootstrapPreset
} from '../lib/types.ts';
import { st_event_types } from './stContext.ts';
import type { ThResourceDeps } from './types.ts';

// --- Public Types ---

export interface ThPersona {
	id: string;
	name: string;
	description: string;
	avatar_url: string;
}

export interface ThPersonaInput {
	name?: string;
	description?: string;
	is_default?: boolean;
}

export interface ThPresetPromptPositionRelative {
	type: 'relative';
	order?: number;
}

export interface ThPresetPromptPositionInChat {
	type: 'in_chat';
	depth: number;
	order: number;
}

export type ThPresetPromptPosition =
	| ThPresetPromptPositionRelative
	| ThPresetPromptPositionInChat;

export interface ThPresetPrompt {
	id: string;
	name: string;
	enabled: boolean;
	position: ThPresetPromptPosition;
	role: 'system' | 'user' | 'assistant' | string;
	content?: string;
	should_trigger?: string[];
	forbid_overrides?: boolean;
	system_prompt?: boolean;
	marker?: boolean;
	extra?: Record<string, unknown>;
}

export interface ThPreset {
	settings: Record<string, unknown>;
	prompts: ThPresetPrompt[];
	prompts_unused: ThPresetPrompt[];
	extensions: Record<string, unknown>;
}

export interface ThCharacter {
	name: string;
	avatar: string;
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

export interface ThCharacterInput {
	name?: string;
	description?: string;
	personality?: string;
	scenario?: string;
	first_mes?: string;
	first_greeting?: string;
	alt_greetings?: string[];
	alternate_greetings?: string[];
	mes_example?: string;
	example_messages?: string;
	system_prompt?: string;
	post_history_instructions?: string;
	creator_notes?: string;
	tags?: string[];
	lorebook_id?: number | null;
	nickname?: string;
	creator?: string;
	character_version?: string;
	version?: string;
	group_only_greetings?: string[];
	source?: string[];
	assets?: unknown;
	creation_date?: number | null;
	modification_date?: number | null;
	spec_version?: string;
	data?: Record<string, unknown>;
}

// --- Internal Helpers ---

const ST_DEFAULT_PROMPT_ORDER_CHARACTER_ID = 100001;

const ST_KNOWN_PROMPT_KEYS = new Set<string>([
	'identifier',
	'name',
	'enabled',
	'role',
	'content',
	'system_prompt',
	'marker',
	'injection_position',
	'injection_depth',
	'injection_order',
	'injection_trigger',
	'forbid_overrides'
]);

const ST_TOP_LEVEL_CONTAINER_KEYS = new Set<string>(['prompts', 'prompt_order', 'extensions']);

function cloneValue<T>(val: T): T {
	if (val === null || typeof val !== 'object') return val;
	try {
		return structuredClone(val);
	} catch {
		return JSON.parse(JSON.stringify(val)) as T;
	}
}

function isPlainObject(val: unknown): val is Record<string, unknown> {
	return Boolean(val) && typeof val === 'object' && !Array.isArray(val);
}

function pickSmallestId<T extends { id: number }>(items: readonly T[]): T | null {
	if (items.length === 0) return null;
	let best = items[0];
	for (let i = 1; i < items.length; i++) {
		if (items[i].id < best.id) {
			best = items[i];
		}
	}
	return best;
}

function isHttpStatus(err: unknown, status: number): boolean {
	return err instanceof ApiError && err.status === status;
}

// --- Resolution Helpers ---

function resolvePersona(
	personas: readonly CompatBootstrapPersona[],
	currentPersonaId: number | null,
	nameOrId?: string
): CompatBootstrapPersona | null {
	if (nameOrId === undefined || nameOrId === 'current') {
		if (currentPersonaId == null) return null;
		return personas.find((p) => p.id === currentPersonaId) ?? null;
	}
	const byId = pickSmallestId(personas.filter((p) => String(p.id) === nameOrId));
	if (byId) return byId;
	return pickSmallestId(personas.filter((p) => p.name === nameOrId));
}

function toThPersona(p: CompatBootstrapPersona): ThPersona {
	return {
		id: String(p.id),
		name: p.name,
		description: p.description,
		avatar_url: p.avatar_url
	};
}

function getWritingPresets(presets: readonly CompatBootstrapPreset[]): CompatBootstrapPreset[] {
	return presets.filter((p) => p.kind !== 'background');
}

function resolveWritingPresetByName(
	presets: readonly CompatBootstrapPreset[],
	name: string
): CompatBootstrapPreset | null {
	const writing = getWritingPresets(presets);
	return pickSmallestId(writing.filter((p) => p.name === name));
}

function resolveCharacterEntry(
	characters: readonly CompatBootstrapCharacter[],
	currentCharacterId: number,
	name?: string
): { id: number; name: string } | null {
	if (name === undefined || name === 'current') {
		if (!currentCharacterId) return null;
		const hit = characters.find((c) => c.id === currentCharacterId);
		return hit ? { id: hit.id, name: hit.name } : { id: currentCharacterId, name: '' };
	}
	const hit = pickSmallestId(characters.filter((c) => c.name === name));
	return hit ? { id: hit.id, name: hit.name } : null;
}

// --- Preset Bidirectional Converter (ST RawJSON <-> TH Preset) ---

interface StPromptOrderEntry {
	character_id: number;
	order: Array<{ identifier: string; enabled: boolean }>;
}

function getActiveOrderIndex(promptOrder: unknown): number {
	if (!Array.isArray(promptOrder) || promptOrder.length === 0) return -1;
	const defaultIdx = promptOrder.findIndex(
		(entry) =>
			isPlainObject(entry) &&
			entry.character_id === ST_DEFAULT_PROMPT_ORDER_CHARACTER_ID &&
			Array.isArray(entry.order)
	);
	if (defaultIdx !== -1) return defaultIdx;
	return promptOrder.findIndex((entry) => isPlainObject(entry) && Array.isArray(entry.order));
}

function stPromptToThPrompt(
	rawPrompt: Record<string, unknown>,
	enabledOverride?: boolean
): ThPresetPrompt {
	const injPos = rawPrompt.injection_position;
	const injDepth = rawPrompt.injection_depth;
	const injOrder = rawPrompt.injection_order;

	const position: ThPresetPromptPosition =
		injPos === 1
			? {
					type: 'in_chat',
					depth: typeof injDepth === 'number' && Number.isFinite(injDepth) ? injDepth : 4,
					order: typeof injOrder === 'number' && Number.isFinite(injOrder) ? injOrder : 100
				}
			: {
					type: 'relative',
					...(typeof injOrder === 'number' && Number.isFinite(injOrder) ? { order: injOrder } : {})
				};

	const extra: Record<string, unknown> = {};
	for (const [k, v] of Object.entries(rawPrompt)) {
		if (!ST_KNOWN_PROMPT_KEYS.has(k)) {
			extra[k] = cloneValue(v);
		}
	}

	const out: ThPresetPrompt = {
		id: typeof rawPrompt.identifier === 'string' ? rawPrompt.identifier : '',
		name: typeof rawPrompt.name === 'string' ? rawPrompt.name : '',
		enabled: enabledOverride !== undefined ? enabledOverride : Boolean(rawPrompt.enabled),
		position,
		role: typeof rawPrompt.role === 'string' ? rawPrompt.role : 'system'
	};

	if (rawPrompt.content !== undefined) {
		out.content = typeof rawPrompt.content === 'string' ? rawPrompt.content : String(rawPrompt.content);
	}
	if (Array.isArray(rawPrompt.injection_trigger)) {
		out.should_trigger = rawPrompt.injection_trigger.map((item) => String(item));
	}
	if (typeof rawPrompt.forbid_overrides === 'boolean') {
		out.forbid_overrides = rawPrompt.forbid_overrides;
	}
	if (typeof rawPrompt.system_prompt === 'boolean') {
		out.system_prompt = rawPrompt.system_prompt;
	}
	if (typeof rawPrompt.marker === 'boolean') {
		out.marker = rawPrompt.marker;
	}
	if (Object.keys(extra).length > 0) {
		out.extra = extra;
	}
	return out;
}

function thPromptToStPrompt(
	prompt: ThPresetPrompt,
	original?: Record<string, unknown>
): Record<string, unknown> {
	const out: Record<string, unknown> = {};

	// Carry unknown fields from original first, then apply prompt.extra overrides if provided.
	if (original) {
		for (const [k, v] of Object.entries(original)) {
			if (!ST_KNOWN_PROMPT_KEYS.has(k)) {
				out[k] = cloneValue(v);
			}
		}
	}
	if (prompt.extra && isPlainObject(prompt.extra)) {
		for (const [k, v] of Object.entries(prompt.extra)) {
			if (!ST_KNOWN_PROMPT_KEYS.has(k) && v !== undefined) {
				out[k] = cloneValue(v);
			}
		}
	}

	out.identifier = prompt.id;
	out.name = prompt.name;
	out.role = prompt.role;

	if (prompt.content !== undefined) {
		out.content = prompt.content;
	} else if (original && original.content !== undefined) {
		out.content = cloneValue(original.content);
	}

	if (prompt.system_prompt !== undefined) {
		out.system_prompt = prompt.system_prompt;
	} else if (original && original.system_prompt !== undefined) {
		out.system_prompt = original.system_prompt;
	}

	if (prompt.marker !== undefined) {
		out.marker = prompt.marker;
	} else if (original && original.marker !== undefined) {
		out.marker = original.marker;
	}

	if (prompt.position.type === 'in_chat') {
		out.injection_position = 1;
		out.injection_depth = prompt.position.depth;
		out.injection_order = prompt.position.order;
	} else {
		if (!original || original.injection_position !== undefined) {
			out.injection_position = 0;
		}
		if (prompt.position.order !== undefined) {
			out.injection_order = prompt.position.order;
		} else if (original && original.injection_order !== undefined) {
			out.injection_order = original.injection_order;
		}
		if (original && original.injection_depth !== undefined) {
			out.injection_depth = original.injection_depth;
		}
	}

	if (prompt.should_trigger !== undefined) {
		out.injection_trigger = [...prompt.should_trigger];
	} else if (original && original.injection_trigger !== undefined) {
		out.injection_trigger = cloneValue(original.injection_trigger);
	}

	if (prompt.forbid_overrides !== undefined) {
		out.forbid_overrides = prompt.forbid_overrides;
	} else if (original && original.forbid_overrides !== undefined) {
		out.forbid_overrides = original.forbid_overrides;
	}

	if (original && original.enabled !== undefined) {
		out.enabled = prompt.enabled;
	} else if (!original) {
		out.enabled = prompt.enabled;
	}

	return out;
}

/**
 * Converts a SillyTavern chat-completion preset RawJSON object into a
 * deep-cloned TavernHelper `Preset` structure.
 */
export function stRawJsonToThPreset(raw: Record<string, unknown>): ThPreset {
	const settings: Record<string, unknown> = {};
	for (const [k, v] of Object.entries(raw)) {
		if (!ST_TOP_LEVEL_CONTAINER_KEYS.has(k)) {
			settings[k] = cloneValue(v);
		}
	}

	const extensions = isPlainObject(raw.extensions) ? cloneValue(raw.extensions) : {};

	const rawPrompts = Array.isArray(raw.prompts)
		? raw.prompts.filter((p): p is Record<string, unknown> => isPlainObject(p))
		: [];
	const byId = new Map<string, Record<string, unknown>>();
	for (const p of rawPrompts) {
		if (typeof p.identifier === 'string') {
			byId.set(p.identifier, p);
		}
	}

	const prompts: ThPresetPrompt[] = [];
	const prompts_unused: ThPresetPrompt[] = [];
	const orderIdx = getActiveOrderIndex(raw.prompt_order);

	if (orderIdx !== -1) {
		const orderBlock = (raw.prompt_order as StPromptOrderEntry[])[orderIdx];
		const usedIds = new Set<string>();
		for (const item of orderBlock.order) {
			if (!isPlainObject(item) || typeof item.identifier !== 'string') continue;
			const rawPrompt = byId.get(item.identifier);
			if (!rawPrompt) continue;
			usedIds.add(item.identifier);
			prompts.push(stPromptToThPrompt(rawPrompt, Boolean(item.enabled)));
		}
		for (const rawPrompt of rawPrompts) {
			const id = typeof rawPrompt.identifier === 'string' ? rawPrompt.identifier : '';
			if (usedIds.has(id)) continue;
			prompts_unused.push(stPromptToThPrompt(rawPrompt, Boolean(rawPrompt.enabled)));
		}
	} else {
		for (const rawPrompt of rawPrompts) {
			prompts.push(stPromptToThPrompt(rawPrompt));
		}
	}

	return {
		settings,
		prompts,
		prompts_unused,
		extensions
	};
}

/**
 * Merges a TavernHelper `Preset` back into a SillyTavern RawJSON object,
 * preserving unknown prompt fields and secondary `prompt_order` blocks.
 */
export function thPresetToStRawJson(
	preset: ThPreset,
	originalRaw?: Record<string, unknown>
): Record<string, unknown> {
	const out: Record<string, unknown> = {};

	for (const [k, v] of Object.entries(preset.settings ?? {})) {
		if (!ST_TOP_LEVEL_CONTAINER_KEYS.has(k)) {
			out[k] = cloneValue(v);
		}
	}

	const origPromptsById = new Map<string, Record<string, unknown>>();
	if (originalRaw && Array.isArray(originalRaw.prompts)) {
		for (const item of originalRaw.prompts) {
			if (isPlainObject(item) && typeof item.identifier === 'string') {
				origPromptsById.set(item.identifier, item);
			}
		}
	}

	const nextPrompts: Record<string, unknown>[] = [];
	const orderItems: Array<{ identifier: string; enabled: boolean }> = [];
	const seenIds = new Set<string>();

	for (const p of preset.prompts ?? []) {
		const orig = origPromptsById.get(p.id);
		const stPrompt = thPromptToStPrompt(p, orig);
		nextPrompts.push(stPrompt);
		orderItems.push({ identifier: p.id, enabled: Boolean(p.enabled) });
		seenIds.add(p.id);
	}

	for (const p of preset.prompts_unused ?? []) {
		if (seenIds.has(p.id)) continue;
		const orig = origPromptsById.get(p.id);
		const stPrompt = thPromptToStPrompt(p, orig);
		// Unused prompts keep explicit enabled flag only if original had it or not in order.
		if (orig && orig.enabled === undefined && p.enabled === false) {
			delete stPrompt.enabled;
		}
		nextPrompts.push(stPrompt);
		seenIds.add(p.id);
	}

	out.prompts = nextPrompts;

	if (originalRaw && Array.isArray(originalRaw.prompt_order)) {
		const clonedOrder = cloneValue(originalRaw.prompt_order) as StPromptOrderEntry[];
		const orderIdx = getActiveOrderIndex(clonedOrder);
		if (orderIdx !== -1) {
			clonedOrder[orderIdx] = {
				...clonedOrder[orderIdx],
				order: orderItems
			};
			out.prompt_order = clonedOrder;
		} else {
			out.prompt_order = [
				...clonedOrder,
				{ character_id: ST_DEFAULT_PROMPT_ORDER_CHARACTER_ID, order: orderItems }
			];
		}
	} else {
		out.prompt_order = [
			{ character_id: ST_DEFAULT_PROMPT_ORDER_CHARACTER_ID, order: orderItems }
		];
	}

	out.extensions = isPlainObject(preset.extensions) ? cloneValue(preset.extensions) : {};
	return out;
}

function normalizeThPresetInput(input?: Partial<ThPreset>): ThPreset {
	return {
		settings: isPlainObject(input?.settings) ? cloneValue(input.settings) : {},
		prompts: Array.isArray(input?.prompts) ? cloneValue(input.prompts) : [],
		prompts_unused: Array.isArray(input?.prompts_unused) ? cloneValue(input.prompts_unused) : [],
		extensions: isPlainObject(input?.extensions) ? cloneValue(input.extensions) : {}
	};
}

// --- Character Mapping Helpers ---

function toThCharacter(detail: CharacterDetail): ThCharacter {
	const out: ThCharacter = {
		name: detail.name,
		avatar: detail.avatar,
		description: detail.description ?? '',
		personality: detail.personality ?? '',
		scenario: detail.scenario ?? '',
		first_mes: detail.first_mes ?? '',
		alt_greetings: Array.isArray(detail.alt_greetings) ? [...detail.alt_greetings] : [],
		mes_example: detail.mes_example ?? '',
		system_prompt: detail.system_prompt ?? '',
		post_history_instructions: detail.post_history_instructions ?? '',
		creator_notes: detail.creator_notes ?? '',
		tags: Array.isArray(detail.tags) ? [...detail.tags] : []
	};
	if (detail.nickname !== undefined) out.nickname = detail.nickname;
	if (detail.creator !== undefined) out.creator = detail.creator;
	if (detail.character_version !== undefined) out.character_version = detail.character_version;
	if (detail.group_only_greetings !== undefined) {
		out.group_only_greetings = [...detail.group_only_greetings];
	}
	if (detail.source !== undefined) out.source = [...detail.source];
	if (detail.assets !== undefined) out.assets = cloneValue(detail.assets);
	if (detail.creation_date !== undefined) out.creation_date = detail.creation_date;
	if (detail.modification_date !== undefined) out.modification_date = detail.modification_date;
	if (detail.spec_version !== undefined) out.spec_version = detail.spec_version;
	return out;
}

function readStr(obj: Record<string, unknown>, ...keys: string[]): string | undefined {
	for (const k of keys) {
		if (typeof obj[k] === 'string') return obj[k];
	}
	return undefined;
}

function readStrArr(obj: Record<string, unknown>, ...keys: string[]): string[] | undefined {
	for (const k of keys) {
		if (Array.isArray(obj[k])) return (obj[k] as unknown[]).map((v) => String(v));
	}
	return undefined;
}

function toCharacterCreateBody(name: string, input?: ThCharacterInput): Record<string, unknown> {
	const nested = isPlainObject(input?.data) ? input.data : {};
	const merged: Record<string, unknown> = {
		...nested,
		...(isPlainObject(input) ? input : {})
	};
	const body: Record<string, unknown> = { name };

	const description = readStr(merged, 'description');
	if (description !== undefined) body.description = description;
	const personality = readStr(merged, 'personality');
	if (personality !== undefined) body.personality = personality;
	const scenario = readStr(merged, 'scenario');
	if (scenario !== undefined) body.scenario = scenario;
	const firstMes = readStr(merged, 'first_mes', 'first_greeting');
	if (firstMes !== undefined) body.first_mes = firstMes;
	const altGreetings = readStrArr(merged, 'alt_greetings', 'alternate_greetings');
	if (altGreetings !== undefined) body.alt_greetings = altGreetings;
	const mesExample = readStr(merged, 'mes_example', 'example_messages');
	if (mesExample !== undefined) body.mes_example = mesExample;
	const systemPrompt = readStr(merged, 'system_prompt');
	if (systemPrompt !== undefined) body.system_prompt = systemPrompt;
	const postHistory = readStr(merged, 'post_history_instructions');
	if (postHistory !== undefined) body.post_history_instructions = postHistory;
	const creatorNotes = readStr(merged, 'creator_notes');
	if (creatorNotes !== undefined) body.creator_notes = creatorNotes;
	const tags = readStrArr(merged, 'tags');
	if (tags !== undefined) body.tags = tags;
	const nickname = readStr(merged, 'nickname');
	if (nickname !== undefined) body.nickname = nickname;
	const creator = readStr(merged, 'creator');
	if (creator !== undefined) body.creator = creator;
	const charVersion = readStr(merged, 'character_version', 'version');
	if (charVersion !== undefined) body.character_version = charVersion;
	const groupOnly = readStrArr(merged, 'group_only_greetings');
	if (groupOnly !== undefined) body.group_only_greetings = groupOnly;
	const source = readStrArr(merged, 'source');
	if (source !== undefined) body.source = source;
	if (merged.assets !== undefined) body.assets = cloneValue(merged.assets);
	if (typeof merged.creation_date === 'number' || merged.creation_date === null) {
		body.creation_date = merged.creation_date;
	}
	if (typeof merged.modification_date === 'number' || merged.modification_date === null) {
		body.modification_date = merged.modification_date;
	}
	const specVersion = readStr(merged, 'spec_version');
	if (specVersion !== undefined) body.spec_version = specVersion;

	return body;
}

function toCharacterPatch(name: string | undefined, input?: ThCharacterInput): CharacterPatch {
	const nested = isPlainObject(input?.data) ? input.data : {};
	const merged: Record<string, unknown> = {
		...nested,
		...(isPlainObject(input) ? input : {})
	};
	const patch: CharacterPatch = {};

	if (name !== undefined && name.trim() !== '') patch.name = name.trim();
	const description = readStr(merged, 'description');
	if (description !== undefined) patch.description = description;
	const personality = readStr(merged, 'personality');
	if (personality !== undefined) patch.personality = personality;
	const scenario = readStr(merged, 'scenario');
	if (scenario !== undefined) patch.scenario = scenario;
	const firstMes = readStr(merged, 'first_mes', 'first_greeting');
	if (firstMes !== undefined) patch.first_mes = firstMes;
	const altGreetings = readStrArr(merged, 'alt_greetings', 'alternate_greetings');
	if (altGreetings !== undefined) patch.alt_greetings = altGreetings;
	const mesExample = readStr(merged, 'mes_example', 'example_messages');
	if (mesExample !== undefined) patch.mes_example = mesExample;
	const systemPrompt = readStr(merged, 'system_prompt');
	if (systemPrompt !== undefined) patch.system_prompt = systemPrompt;
	const postHistory = readStr(merged, 'post_history_instructions');
	if (postHistory !== undefined) patch.post_history_instructions = postHistory;
	const creatorNotes = readStr(merged, 'creator_notes');
	if (creatorNotes !== undefined) patch.creator_notes = creatorNotes;
	const tags = readStrArr(merged, 'tags');
	if (tags !== undefined) patch.tags = tags;
	if (merged.lorebook_id === null || typeof merged.lorebook_id === 'number') {
		patch.lorebook_id = merged.lorebook_id;
	}

	return patch;
}

// --- Factory ---

export function createThCrudApis(deps: ThResourceDeps) {
	// =========================================================================
	// 1. Persona CRUD (11 APIs)
	// =========================================================================

	function getPersonaNames(): string[] {
		return deps.getBootstrap().personas.map((p) => p.name);
	}

	function getPersonaIds(): string[] {
		return deps.getBootstrap().personas.map((p) => String(p.id));
	}

	function getCurrentPersonaId(): string | null {
		const id = deps.getBootstrap().current_persona_id;
		return id != null ? String(id) : null;
	}

	function getCurrentPersonaName(): string | null {
		const boot = deps.getBootstrap();
		if (boot.current_persona_id == null) return null;
		const hit = boot.personas.find((p) => p.id === boot.current_persona_id);
		return hit ? hit.name : null;
	}

	function getPersonaAvatarPath(nameOrId?: string): string {
		const boot = deps.getBootstrap();
		const hit = resolvePersona(boot.personas, boot.current_persona_id, nameOrId);
		return hit ? hit.avatar_url : '';
	}

	function getPersona(nameOrId: 'current' | string = 'current'): ThPersona {
		const boot = deps.getBootstrap();
		const hit = resolvePersona(boot.personas, boot.current_persona_id, nameOrId);
		if (!hit) {
			throw new Error(`Persona not found: ${String(nameOrId)}`);
		}
		return cloneValue(toThPersona(hit));
	}

	async function createPersona(name: string, persona?: ThPersonaInput): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Persona name cannot be empty');
		}
		const boot = deps.getBootstrap();
		if (boot.personas.some((p) => p.name === trimmed)) {
			return false;
		}
		try {
			await api.createPersona({
				name: trimmed,
				description: persona?.description ?? '',
				is_default: Boolean(persona?.is_default)
			});
		} catch (err) {
			if (isHttpStatus(err, 409)) return false;
			throw err;
		}
		await deps.refreshBootstrap();
		return true;
	}

	async function createOrReplacePersona(name: string, persona?: ThPersonaInput): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Persona name cannot be empty');
		}
		const boot = deps.getBootstrap();
		const existing = pickSmallestId(boot.personas.filter((p) => p.name === trimmed));
		if (existing) {
			const patch: { name?: string; description?: string; is_default?: boolean } = {
				name: trimmed,
				description: persona?.description ?? ''
			};
			if (persona?.is_default !== undefined) {
				patch.is_default = persona.is_default;
			}
			await api.patchPersona(existing.id, patch);
			await deps.refreshBootstrap();
			return false;
		}
		await api.createPersona({
			name: trimmed,
			description: persona?.description ?? '',
			is_default: Boolean(persona?.is_default)
		});
		await deps.refreshBootstrap();
		return true;
	}

	async function deletePersona(nameOrId: string): Promise<boolean> {
		const boot = deps.getBootstrap();
		const existing = resolvePersona(boot.personas, boot.current_persona_id, nameOrId);
		if (!existing) return false;
		try {
			await api.deletePersona(existing.id);
		} catch (err) {
			if (isHttpStatus(err, 404)) return false;
			throw err;
		}
		await deps.refreshBootstrap();
		return true;
	}

	async function replacePersona(nameOrId: string, persona: ThPersonaInput): Promise<void> {
		const boot = deps.getBootstrap();
		const existing = resolvePersona(boot.personas, boot.current_persona_id, nameOrId);
		if (!existing) {
			throw new Error(`Persona not found: ${String(nameOrId)}`);
		}
		const nextName =
			typeof persona.name === 'string' && persona.name.trim() !== ''
				? persona.name.trim()
				: existing.name;
		const patch: { name?: string; description?: string; is_default?: boolean } = {
			name: nextName,
			description: persona.description ?? ''
		};
		if (persona.is_default !== undefined) {
			patch.is_default = persona.is_default;
		}
		await api.patchPersona(existing.id, patch);
		await deps.refreshBootstrap();
	}

	async function updatePersonaWith(
		nameOrId: string,
		updater: (persona: ThPersona) => ThPersona | void | Promise<ThPersona | void>
	): Promise<ThPersona> {
		const boot = deps.getBootstrap();
		const existing = resolvePersona(boot.personas, boot.current_persona_id, nameOrId);
		if (!existing) {
			throw new Error(`Persona not found: ${String(nameOrId)}`);
		}
		const draft = cloneValue(toThPersona(existing));
		const result = await updater(draft);
		const next = result === undefined ? draft : result;

		const nextName =
			typeof next.name === 'string' && next.name.trim() !== '' ? next.name.trim() : existing.name;
		await api.patchPersona(existing.id, {
			name: nextName,
			description: next.description ?? ''
		});
		await deps.refreshBootstrap();

		const refreshed = deps.getBootstrap().personas.find((p) => p.id === existing.id);
		if (refreshed) return cloneValue(toThPersona(refreshed));
		return cloneValue({ ...next, id: String(existing.id), name: nextName });
	}

	// =========================================================================
	// 2. Preset CRUD (10 APIs)
	// =========================================================================

	function getPresetNames(): string[] {
		return getWritingPresets(deps.getBootstrap().presets).map((p) => p.name);
	}

	function getPreset(name: 'in_use' | string = 'in_use'): ThPreset {
		const boot = deps.getBootstrap();
		if (name === 'in_use') {
			if (boot.in_use_preset_id == null) {
				throw new Error('No preset is currently in use');
			}
			let raw: Record<string, unknown> | null = boot.in_use_preset_raw;
			if (!raw) {
				const meta = getWritingPresets(boot.presets).find((p) => p.id === boot.in_use_preset_id);
				if (meta) {
					raw = boot.writing_presets_raw[meta.name] ?? null;
				}
			}
			if (!raw) {
				throw new Error('In-use preset is not preloaded');
			}
			return stRawJsonToThPreset(raw);
		}

		const meta = resolveWritingPresetByName(boot.presets, name);
		if (!meta) {
			throw new Error(`Preset not found: ${name}`);
		}
		const raw = boot.writing_presets_raw[meta.name];
		if (!raw) {
			throw new Error(`Preset "${name}" is not preloaded`);
		}
		return stRawJsonToThPreset(raw);
	}

	function loadPreset(_name: string): boolean {
		// Locked conservative decision: presets are bound to ModelProfile and shared across chats.
		compatReport.recordUnimplemented(deps.getCardName(), 'loadPreset');
		return false;
	}

	async function notifyPresetChanged(): Promise<void> {
		await deps.refreshBootstrap();
		await deps.emitEvent(st_event_types.SETTINGS_UPDATED);
	}

	async function createPreset(name: string, preset?: Partial<ThPreset>): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Preset name cannot be empty');
		}
		const existing = resolveWritingPresetByName(deps.getBootstrap().presets, trimmed);
		if (existing) {
			return false;
		}
		const body: { name: string; raw_json?: unknown } = { name: trimmed };
		if (preset !== undefined) {
			body.raw_json = thPresetToStRawJson(normalizeThPresetInput(preset));
		}
		try {
			await api.createPreset(body);
		} catch (err) {
			if (isHttpStatus(err, 409)) return false;
			throw err;
		}
		await notifyPresetChanged();
		return true;
	}

	async function createOrReplacePreset(name: string, preset?: Partial<ThPreset>): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Preset name cannot be empty');
		}
		const boot = deps.getBootstrap();
		const existing = resolveWritingPresetByName(boot.presets, trimmed);
		if (existing) {
			if (existing.builtin) {
				throw new Error(`Cannot modify builtin preset: ${trimmed}`);
			}
			const origRaw = boot.writing_presets_raw[existing.name];
			const rawJson = thPresetToStRawJson(normalizeThPresetInput(preset), origRaw);
			await api.patchPreset(existing.id, { raw_json: rawJson });
			await notifyPresetChanged();
			return false;
		}
		const body: { name: string; raw_json?: unknown } = { name: trimmed };
		if (preset !== undefined) {
			body.raw_json = thPresetToStRawJson(normalizeThPresetInput(preset));
		}
		try {
			await api.createPreset(body);
		} catch (err) {
			if (isHttpStatus(err, 409)) {
				await deps.refreshBootstrap();
				const raced = resolveWritingPresetByName(deps.getBootstrap().presets, trimmed);
				if (raced && !raced.builtin) {
					const origRaw = deps.getBootstrap().writing_presets_raw[raced.name];
					const rawJson = thPresetToStRawJson(normalizeThPresetInput(preset), origRaw);
					await api.patchPreset(raced.id, { raw_json: rawJson });
					await notifyPresetChanged();
				}
				return false;
			}
			throw err;
		}
		await notifyPresetChanged();
		return true;
	}

	async function deletePreset(name: string): Promise<boolean> {
		const existing = resolveWritingPresetByName(deps.getBootstrap().presets, name);
		if (!existing || existing.builtin) {
			return false;
		}
		try {
			await api.deletePreset(existing.id);
		} catch (err) {
			if (isHttpStatus(err, 404)) return false;
			throw err;
		}
		await notifyPresetChanged();
		return true;
	}

	async function renamePreset(oldName: string, newName: string): Promise<boolean> {
		const trimmedNew = newName.trim();
		if (!trimmedNew) return false;
		const presets = deps.getBootstrap().presets;
		const existing = resolveWritingPresetByName(presets, oldName);
		if (!existing || existing.builtin) return false;
		if (trimmedNew !== existing.name && resolveWritingPresetByName(presets, trimmedNew)) {
			return false;
		}
		try {
			await api.patchPreset(existing.id, { name: trimmedNew });
		} catch (err) {
			if (isHttpStatus(err, 409)) return false;
			throw err;
		}
		await notifyPresetChanged();
		return true;
	}

	async function replacePreset(name: 'in_use' | string, preset: ThPreset): Promise<void> {
		const boot = deps.getBootstrap();
		let targetId: number;
		let origRaw: Record<string, unknown> | undefined;

		if (name === 'in_use') {
			if (boot.in_use_preset_id == null) {
				throw new Error('No preset is currently in use');
			}
			const meta = getWritingPresets(boot.presets).find((p) => p.id === boot.in_use_preset_id);
			if (meta?.builtin) {
				throw new Error(`Cannot modify builtin preset: ${meta.name}`);
			}
			targetId = boot.in_use_preset_id;
			origRaw =
				boot.in_use_preset_raw ?? (meta ? boot.writing_presets_raw[meta.name] : undefined);
		} else {
			const meta = resolveWritingPresetByName(boot.presets, name);
			if (!meta) {
				throw new Error(`Preset not found: ${name}`);
			}
			if (meta.builtin) {
				throw new Error(`Cannot modify builtin preset: ${name}`);
			}
			targetId = meta.id;
			origRaw = boot.writing_presets_raw[meta.name];
		}

		const nextRaw = thPresetToStRawJson(preset, origRaw);
		await api.patchPreset(targetId, { raw_json: nextRaw });
		await notifyPresetChanged();
	}

	async function updatePresetWith(
		name: 'in_use' | string,
		updater: (preset: ThPreset) => ThPreset | void | Promise<ThPreset | void>
	): Promise<ThPreset> {
		const current = getPreset(name);
		const draft = cloneValue(current);
		const result = await updater(draft);
		const next = result === undefined ? draft : result;
		await replacePreset(name, next);
		try {
			return getPreset(name);
		} catch {
			return cloneValue(next);
		}
	}

	async function setPreset(name: 'in_use' | string, partialPreset: Partial<ThPreset>): Promise<void> {
		const current = getPreset(name);
		const merged: ThPreset = {
			settings:
				partialPreset.settings !== undefined
					? { ...current.settings, ...cloneValue(partialPreset.settings) }
					: current.settings,
			prompts:
				partialPreset.prompts !== undefined ? cloneValue(partialPreset.prompts) : current.prompts,
			prompts_unused:
				partialPreset.prompts_unused !== undefined
					? cloneValue(partialPreset.prompts_unused)
					: current.prompts_unused,
			extensions:
				partialPreset.extensions !== undefined
					? { ...current.extensions, ...cloneValue(partialPreset.extensions) }
					: current.extensions
		};
		await replacePreset(name, merged);
	}

	// =========================================================================
	// 3. Character CRUD (6 APIs)
	// =========================================================================

	async function getCharacter(name: 'current' | string = 'current'): Promise<ThCharacter> {
		const target = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			name
		);
		if (!target) {
			throw new Error(`Character not found: ${name}`);
		}
		const detail = await api.getCharacter(target.id);
		return toThCharacter(detail);
	}

	async function createCharacter(name: string, data?: ThCharacterInput): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Character name cannot be empty');
		}
		const existing = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			trimmed
		);
		if (existing) {
			return false;
		}
		try {
			await api.createCharacter(toCharacterCreateBody(trimmed, data));
		} catch (err) {
			if (isHttpStatus(err, 409)) return false;
			throw err;
		}
		await deps.refreshBootstrap();
		return true;
	}

	async function createOrReplaceCharacter(name: string, data?: ThCharacterInput): Promise<boolean> {
		const trimmed = name.trim();
		if (!trimmed) {
			throw new Error('Character name cannot be empty');
		}
		const existing = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			trimmed
		);
		if (existing) {
			await api.patchCharacter(existing.id, toCharacterPatch(trimmed, data));
			await deps.refreshBootstrap();
			return false;
		}
		await api.createCharacter(toCharacterCreateBody(trimmed, data));
		await deps.refreshBootstrap();
		return true;
	}

	async function deleteCharacter(name: string): Promise<boolean> {
		const existing = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			name
		);
		if (!existing) return false;
		try {
			await api.deleteCharacter(existing.id);
		} catch (err) {
			if (isHttpStatus(err, 404)) return false;
			throw err;
		}
		await deps.refreshBootstrap();
		return true;
	}

	async function replaceCharacter(name: 'current' | string, data: ThCharacterInput): Promise<void> {
		const target = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			name
		);
		if (!target) {
			throw new Error(`Character not found: ${name}`);
		}
		await api.patchCharacter(target.id, toCharacterPatch(data.name, data));
		await deps.refreshBootstrap();
	}

	async function updateCharacterWith(
		name: 'current' | string,
		updater: (char: ThCharacter) => ThCharacter | void | Promise<ThCharacter | void>
	): Promise<ThCharacter> {
		const target = resolveCharacterEntry(
			deps.getBootstrap().characters,
			deps.getCharacterId(),
			name
		);
		if (!target) {
			throw new Error(`Character not found: ${name}`);
		}
		const current = toThCharacter(await api.getCharacter(target.id));
		const draft = cloneValue(current);
		const result = await updater(draft);
		const next = result === undefined ? draft : result;
		const updated = await api.patchCharacter(target.id, toCharacterPatch(next.name, next));
		await deps.refreshBootstrap();
		return toThCharacter(updated);
	}

	return {
		// Persona (11)
		getPersonaNames,
		getPersonaIds,
		getCurrentPersonaName,
		getCurrentPersonaId,
		getPersonaAvatarPath,
		getPersona,
		createPersona,
		createOrReplacePersona,
		deletePersona,
		replacePersona,
		updatePersonaWith,
		// Preset (10)
		getPresetNames,
		getPreset,
		loadPreset,
		createPreset,
		createOrReplacePreset,
		deletePreset,
		renamePreset,
		replacePreset,
		updatePresetWith,
		setPreset,
		// Character (6)
		getCharacter,
		createCharacter,
		createOrReplaceCharacter,
		deleteCharacter,
		replaceCharacter,
		updateCharacterWith
	};
}

export type ThCrudApis = ReturnType<typeof createThCrudApis>;
