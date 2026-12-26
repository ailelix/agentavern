import type { ChatLorebook, LorebookItem, LoreEntry, LoreSTConfig } from '../lib/types.ts';

export type WorldbookPositionType =
	| 'before_character_definition'
	| 'after_character_definition'
	| 'before_author_note'
	| 'after_author_note'
	| 'at_depth'
	| 'before_example_messages'
	| 'after_example_messages'
	| 'outlet';

export type WorldbookRole = 'system' | 'user' | 'assistant';

export type WorldbookSelectiveLogic = 'and_any' | 'and_all' | 'not_all' | 'not_any';

export interface WorldbookEntry {
	uid: number;
	name: string;
	enabled: boolean;
	strategy: {
		type: 'constant' | 'selective' | 'vectorized';
		keys: (string | RegExp)[];
		keys_secondary: {
			logic: WorldbookSelectiveLogic;
			keys: (string | RegExp)[];
		};
		scan_depth: 'same_as_global' | number;
	};
	position: {
		type: WorldbookPositionType;
		role: WorldbookRole;
		depth: number;
		order: number;
		outlet?: string;
	};
	content: string;
	probability: number;
	recursion: {
		prevent_incoming: boolean;
		prevent_outgoing: boolean;
		delay_until: number | null;
	};
	effect: {
		sticky: number | null;
		cooldown: number | null;
		delay: number | null;
	};
	extra?: Record<string, unknown>;
}

/** Legacy flat ST worldbook shape accepted on write-back for older card scripts. */
export interface STWorldbookEntry {
	uid: number;
	comment?: string;
	name?: string;
	content?: string;
	key?: string[];
	keys?: string[];
	keysecondary?: string[];
	secondary_keys?: string[];
	enabled?: boolean;
	disable?: boolean;
	constant?: boolean;
	order?: number;
	position?: number | WorldbookEntry['position'];
	depth?: number;
	role?: number | WorldbookRole;
	probability?: number;
	useProbability?: boolean;
	selective?: boolean;
	selectiveLogic?: number | WorldbookSelectiveLogic;
	excludeRecursion?: boolean;
	preventRecursion?: boolean;
	delayUntilRecursion?: boolean | number;
	strategy?: Partial<WorldbookEntry['strategy']>;
	recursion?: Partial<WorldbookEntry['recursion']>;
	effect?: Partial<WorldbookEntry['effect']>;
	extra?: Record<string, unknown>;
	[key: string]: unknown;
}

export type WorldbookEntryInput = Partial<WorldbookEntry> | Partial<STWorldbookEntry>;

export interface MappedLoreEntryInput {
	title: string;
	content: string;
	keys: string[];
	secondary_keys: string[];
	enabled: boolean;
	constant: boolean;
	order: number;
	position: number;
	source_uid: number;
	st_config: LoreSTConfig | null;
}

export interface CharWorldbookNames {
	primary: string | null;
	additional: string[];
}

const POSITION_TYPES: readonly WorldbookPositionType[] = [
	'before_character_definition', // 0
	'after_character_definition', // 1
	'before_author_note', // 2
	'after_author_note', // 3
	'at_depth', // 4
	'before_example_messages', // 5
	'after_example_messages', // 6
	'outlet' // 7
];

const POSITION_TYPE_TO_NUM = new Map<string, number>(
	POSITION_TYPES.map((type, idx) => [type, idx])
);

const ROLES: readonly WorldbookRole[] = ['system', 'user', 'assistant'];
const ROLE_TO_NUM = new Map<string, number>(ROLES.map((role, idx) => [role, idx]));

// Matches backend model.LoreSTConfig: 0=AND_ANY, 1=NOT_ALL, 2=NOT_ANY, 3=AND_ALL
const LOGIC_NUM_TO_NAME: Record<number, WorldbookSelectiveLogic> = {
	0: 'and_any',
	1: 'not_all',
	2: 'not_any',
	3: 'and_all'
};
const LOGIC_NAME_TO_NUM: Record<WorldbookSelectiveLogic, number> = {
	and_any: 0,
	not_all: 1,
	not_any: 2,
	and_all: 3
};

const EXTRA_KNOWN_ST_CONFIG_KEYS = new Set<string>([
	'group',
	'group_override',
	'group_weight',
	'case_sensitive',
	'match_whole_words',
	'use_regex',
	'use_probability',
	'selective',
	'triggers',
	'ignore_budget'
]);

function positionNumToType(pos: number | undefined): WorldbookPositionType {
	if (typeof pos === 'number' && pos >= 0 && pos < POSITION_TYPES.length) {
		return POSITION_TYPES[pos];
	}
	return 'before_character_definition';
}

function positionTypeToNum(type: unknown, fallback: number): number {
	if (typeof type === 'string' && POSITION_TYPE_TO_NUM.has(type)) {
		return POSITION_TYPE_TO_NUM.get(type)!;
	}
	return fallback;
}

function roleNumToName(role: number | undefined): WorldbookRole {
	if (typeof role === 'number' && role >= 0 && role < ROLES.length) {
		return ROLES[role];
	}
	return 'system';
}

function roleValueToNum(role: unknown, fallback?: number): number | undefined {
	if (typeof role === 'number' && Number.isInteger(role) && role >= 0 && role < ROLES.length) {
		return role;
	}
	if (typeof role === 'string' && ROLE_TO_NUM.has(role)) {
		return ROLE_TO_NUM.get(role)!;
	}
	return fallback;
}

function logicNumToName(logic: number | undefined): WorldbookSelectiveLogic {
	if (typeof logic === 'number' && logic in LOGIC_NUM_TO_NAME) {
		return LOGIC_NUM_TO_NAME[logic];
	}
	return 'and_any';
}

function logicValueToNum(logic: unknown, fallback?: number): number | undefined {
	if (typeof logic === 'number' && Number.isInteger(logic) && logic in LOGIC_NUM_TO_NAME) {
		return logic;
	}
	if (typeof logic === 'string' && logic in LOGIC_NAME_TO_NUM) {
		return LOGIC_NAME_TO_NUM[logic as WorldbookSelectiveLogic];
	}
	return fallback;
}

function cloneValue<T>(val: T): T {
	if (val === null || typeof val !== 'object') return val;
	try {
		return structuredClone(val);
	} catch {
		return JSON.parse(JSON.stringify(val)) as T;
	}
}

function normalizeStringArray(val: unknown): string[] | null {
	if (!Array.isArray(val)) return null;
	return val.map((item) => (item instanceof RegExp ? item.toString() : String(item)));
}

export function stringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
	if (a.length !== b.length) return false;
	for (let i = 0; i < a.length; i++) {
		if (a[i] !== b[i]) return false;
	}
	return true;
}

function canonicalEqual(a: unknown, b: unknown): boolean {
	if (a === b) return true;
	if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') {
		return false;
	}
	if (Array.isArray(a) || Array.isArray(b)) {
		if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) return false;
		for (let i = 0; i < a.length; i++) {
			if (!canonicalEqual(a[i], b[i])) return false;
		}
		return true;
	}
	const ra = a as Record<string, unknown>;
	const rb = b as Record<string, unknown>;
	const ka = Object.keys(ra).filter((k) => ra[k] !== undefined);
	const kb = Object.keys(rb).filter((k) => rb[k] !== undefined);
	if (ka.length !== kb.length) return false;
	for (const k of ka) {
		if (!Object.prototype.hasOwnProperty.call(rb, k)) return false;
		if (!canonicalEqual(ra[k], rb[k])) return false;
	}
	return true;
}

function normalizeSTConfig(cfg: LoreSTConfig | null | undefined): LoreSTConfig | null {
	if (!cfg || typeof cfg !== 'object') return null;
	const out: Record<string, unknown> = {};
	for (const [k, v] of Object.entries(cfg)) {
		if (v === undefined) continue;
		if (k === 'extra') {
			if (v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length > 0) {
				out.extra = cloneValue(v);
			}
			continue;
		}
		if (k === 'group' || k === 'outlet_name') {
			if (typeof v === 'string' && v !== '') out[k] = v;
			continue;
		}
		if (k === 'triggers') {
			if (Array.isArray(v) && v.length > 0) out[k] = v.map(String);
			continue;
		}
		out[k] = cloneValue(v);
	}
	return Object.keys(out).length > 0 ? (out as LoreSTConfig) : null;
}

function pickUpdatedStringArray(
	legacyVal: unknown,
	modernVal: unknown,
	original?: readonly string[]
): string[] {
	const legacyArr = normalizeStringArray(legacyVal);
	const modernArr = normalizeStringArray(modernVal);
	if (legacyArr !== null && modernArr !== null) {
		if (stringArraysEqual(legacyArr, modernArr)) {
			return modernArr;
		}
		if (original) {
			const legacyChanged = !stringArraysEqual(legacyArr, original);
			const modernChanged = !stringArraysEqual(modernArr, original);
			if (legacyChanged && !modernChanged) return legacyArr;
			if (modernChanged && !legacyChanged) return modernArr;
		}
		return modernArr;
	}
	if (modernArr !== null) return modernArr;
	if (legacyArr !== null) return legacyArr;
	return original ? [...original] : [];
}

function isModernPosition(pos: unknown): pos is Partial<WorldbookEntry['position']> {
	return typeof pos === 'object' && pos !== null && !Array.isArray(pos);
}

/**
 * Converts an AgenTavern LoreEntry (including position and st_config) to the
 * modern TavernHelper v3/v4 nested WorldbookEntry shape.
 */
export function toWorldbookEntry(entry: LoreEntry): WorldbookEntry {
	const cfg = entry.st_config ?? null;
	const strategyType: WorldbookEntry['strategy']['type'] = cfg?.vectorized
		? 'vectorized'
		: entry.constant
			? 'constant'
			: 'selective';

	const position: WorldbookEntry['position'] = {
		type: positionNumToType(entry.position),
		role: roleNumToName(cfg?.role),
		depth: typeof cfg?.depth === 'number' ? cfg.depth : 4,
		order: entry.order
	};
	if (cfg?.outlet_name) {
		position.outlet = cfg.outlet_name;
	}

	const extra: Record<string, unknown> = {};
	if (cfg?.extra && typeof cfg.extra === 'object' && !Array.isArray(cfg.extra)) {
		Object.assign(extra, cloneValue(cfg.extra));
	}
	if (cfg) {
		if (cfg.group) extra.group = cfg.group;
		if (typeof cfg.group_override === 'boolean') extra.group_override = cfg.group_override;
		if (typeof cfg.group_weight === 'number') extra.group_weight = cfg.group_weight;
		if (typeof cfg.case_sensitive === 'boolean') extra.case_sensitive = cfg.case_sensitive;
		if (typeof cfg.match_whole_words === 'boolean') extra.match_whole_words = cfg.match_whole_words;
		if (typeof cfg.use_regex === 'boolean') extra.use_regex = cfg.use_regex;
		if (typeof cfg.use_probability === 'boolean') extra.use_probability = cfg.use_probability;
		if (typeof cfg.selective === 'boolean') extra.selective = cfg.selective;
		if (Array.isArray(cfg.triggers) && cfg.triggers.length > 0) extra.triggers = [...cfg.triggers];
		if (typeof cfg.ignore_budget === 'boolean') extra.ignore_budget = cfg.ignore_budget;
	}

	const wb: WorldbookEntry = {
		uid: entry.id,
		name: entry.title,
		enabled: Boolean(entry.enabled),
		strategy: {
			type: strategyType,
			keys: [...(entry.keys ?? [])],
			keys_secondary: {
				logic: logicNumToName(cfg?.selective_logic),
				keys: [...(entry.secondary_keys ?? [])]
			},
			scan_depth: typeof cfg?.scan_depth === 'number' ? cfg.scan_depth : 'same_as_global'
		},
		position,
		content: entry.content,
		probability: typeof cfg?.probability === 'number' ? cfg.probability : 100,
		recursion: {
			prevent_incoming: Boolean(cfg?.exclude_recursion),
			prevent_outgoing: Boolean(cfg?.prevent_recursion),
			delay_until:
				typeof cfg?.delay_until_recursion === 'number' && cfg.delay_until_recursion > 0
					? cfg.delay_until_recursion
					: null
		},
		effect: {
			sticky: typeof cfg?.sticky === 'number' && cfg.sticky > 0 ? cfg.sticky : null,
			cooldown: typeof cfg?.cooldown === 'number' && cfg.cooldown > 0 ? cfg.cooldown : null,
			delay: typeof cfg?.delay === 'number' && cfg.delay > 0 ? cfg.delay : null
		}
	};

	if (Object.keys(extra).length > 0) {
		wb.extra = extra;
	}

	return wb;
}

function findCharacterBookIndex(
	bound: readonly ChatLorebook[],
	characterLorebookId: number | null
): number {
	if (characterLorebookId === null) return -1;
	const exact = bound.findIndex((b) => b.id === characterLorebookId);
	if (exact !== -1) return exact;
	return bound.findIndex((b) => b.source_lorebook_id === characterLorebookId);
}

/**
 * The chat's own book (ST's chat-bound lorebook). ADR-0004 keeps every book in one chat list,
 * so it is the first bound book that is neither the character's book nor a chat-local copy of it.
 */
export function chatWorldbookId(
	bound: readonly ChatLorebook[],
	characterLorebookId: number | null
): number | null {
	const skip = findCharacterBookIndex(bound, characterLorebookId);
	return bound.find((_, i) => i !== skip)?.id ?? null;
}

/** Bound ids after replacing (or, with null, removing) only the chat's own book. */
export function nextChatLorebookIds(
	bound: readonly ChatLorebook[],
	characterLorebookId: number | null,
	nextId: number | null
): number[] {
	const current = chatWorldbookId(bound, characterLorebookId);
	const ids: number[] = [];
	for (const b of bound) {
		if (b.id !== current) ids.push(b.id);
		else if (nextId !== null) ids.push(nextId);
	}
	if (current === null && nextId !== null) ids.push(nextId);
	return [...new Set(ids)];
}

/** ST's raw world-info entry shape, as scripts see it through slash commands and events. */
export function toFlatWorldInfoEntry(entry: LoreEntry): Record<string, unknown> {
	const cfg = entry.st_config ?? {};
	return {
		uid: entry.id,
		key: [...(entry.keys ?? [])],
		keysecondary: [...(entry.secondary_keys ?? [])],
		comment: entry.title,
		content: entry.content,
		constant: entry.constant,
		disable: !entry.enabled,
		position: entry.position,
		order: entry.order,
		depth: cfg.depth ?? 4,
		role: cfg.role ?? 0,
		selective: cfg.selective ?? true,
		selectiveLogic: cfg.selective_logic ?? 0,
		probability: cfg.probability ?? 100,
		useProbability: cfg.use_probability ?? true,
		excludeRecursion: cfg.exclude_recursion ?? false,
		preventRecursion: cfg.prevent_recursion ?? false,
		delayUntilRecursion: cfg.delay_until_recursion ?? 0,
		vectorized: cfg.vectorized ?? false
	};
}

/**
 * Converts a modern nested WorldbookEntry (or legacy flat STWorldbookEntry)
 * back into AgenTavern create/patch fields without fabricating unset st_config keys.
 */
export function fromWorldbookEntry(
	input: WorldbookEntryInput,
	original?: LoreEntry
): MappedLoreEntryInput {
	const rec = input as STWorldbookEntry;
	const origCfg = original?.st_config ?? null;
	const nextCfg: Record<string, unknown> = origCfg
		? { ...(cloneValue(origCfg) as Record<string, unknown>) }
		: {};

	const setOrClear = (key: keyof LoreSTConfig, value: unknown, defaultVal: unknown) => {
		const origHas = Boolean(
			origCfg && Object.prototype.hasOwnProperty.call(origCfg, key) && origCfg[key] !== undefined
		);
		if (value === undefined) return;
		if (value === null) {
			delete nextCfg[key];
			return;
		}
		if (!origHas && canonicalEqual(value, defaultVal)) {
			return;
		}
		nextCfg[key] = cloneValue(value);
	};

	// Title: prefer legacy comment when explicitly provided, else name.
	const title =
		typeof rec.comment === 'string'
			? rec.comment
			: typeof rec.name === 'string'
				? rec.name
				: (original?.title ?? '');

	const content = typeof rec.content === 'string' ? rec.content : (original?.content ?? '');

	// Enabled: on conflict between enabled and disable, disable === true wins.
	let enabled: boolean;
	if (rec.disable === true) {
		enabled = false;
	} else if (typeof rec.enabled === 'boolean') {
		enabled = rec.enabled;
	} else if (typeof rec.disable === 'boolean') {
		enabled = !rec.disable;
	} else {
		enabled = original?.enabled ?? true;
	}

	// Keys & strategy
	const strat = rec.strategy && typeof rec.strategy === 'object' ? rec.strategy : undefined;
	const hasFlatKeys = rec.key !== undefined || rec.keys !== undefined;
	const flatKeys = hasFlatKeys ? pickUpdatedStringArray(rec.key, rec.keys, original?.keys) : null;
	const stratKeys = strat?.keys !== undefined ? normalizeStringArray(strat.keys) : null;
	let keys: string[];
	if (stratKeys !== null && flatKeys !== null) {
		if (original) {
			const stratChanged = !stringArraysEqual(stratKeys, original.keys ?? []);
			const flatChanged = !stringArraysEqual(flatKeys, original.keys ?? []);
			keys = flatChanged && !stratChanged ? flatKeys : stratKeys;
		} else {
			keys = stratKeys;
		}
	} else if (stratKeys !== null) {
		keys = stratKeys;
	} else if (flatKeys !== null) {
		keys = flatKeys;
	} else {
		keys = original?.keys ? [...original.keys] : [];
	}

	const hasFlatSecKeys = rec.keysecondary !== undefined || rec.secondary_keys !== undefined;
	const flatSecKeys = hasFlatSecKeys
		? pickUpdatedStringArray(rec.keysecondary, rec.secondary_keys, original?.secondary_keys)
		: null;
	const stratSecKeys =
		strat?.keys_secondary?.keys !== undefined
			? normalizeStringArray(strat.keys_secondary.keys)
			: null;
	let secondary_keys: string[];
	if (stratSecKeys !== null && flatSecKeys !== null) {
		if (original) {
			const stratChanged = !stringArraysEqual(stratSecKeys, original.secondary_keys ?? []);
			const flatChanged = !stringArraysEqual(flatSecKeys, original.secondary_keys ?? []);
			secondary_keys = flatChanged && !stratChanged ? flatSecKeys : stratSecKeys;
		} else {
			secondary_keys = stratSecKeys;
		}
	} else if (stratSecKeys !== null) {
		secondary_keys = stratSecKeys;
	} else if (flatSecKeys !== null) {
		secondary_keys = flatSecKeys;
	} else {
		secondary_keys = original?.secondary_keys ? [...original.secondary_keys] : [];
	}

	let constant: boolean;
	if (strat?.type !== undefined) {
		if (strat.type === 'constant') {
			constant = true;
			if (origCfg?.vectorized) delete nextCfg.vectorized;
		} else if (strat.type === 'vectorized') {
			constant = false;
			nextCfg.vectorized = true;
		} else {
			constant = false;
			if (origCfg?.vectorized) delete nextCfg.vectorized;
		}
	} else {
		constant = typeof rec.constant === 'boolean' ? rec.constant : (original?.constant ?? false);
	}

	if (strat?.keys_secondary?.logic !== undefined) {
		const logicNum = logicValueToNum(strat.keys_secondary.logic);
		if (logicNum !== undefined) {
			setOrClear('selective_logic', logicNum, 0);
		}
	} else if (rec.selectiveLogic !== undefined) {
		const logicNum = logicValueToNum(rec.selectiveLogic);
		if (logicNum !== undefined) {
			setOrClear('selective_logic', logicNum, 0);
		}
	}

	if (strat?.scan_depth !== undefined) {
		if (strat.scan_depth === 'same_as_global') {
			delete nextCfg.scan_depth;
		} else if (typeof strat.scan_depth === 'number' && Number.isFinite(strat.scan_depth)) {
			nextCfg.scan_depth = strat.scan_depth;
		}
	}

	// Position, role, depth, order, outlet
	let position = original?.position ?? 0;
	let order = original?.order ?? 100;

	if (isModernPosition(rec.position)) {
		const posObj = rec.position;
		if (posObj.type !== undefined) {
			position = positionTypeToNum(posObj.type, position);
		}
		if (posObj.role !== undefined) {
			const roleNum = roleValueToNum(posObj.role);
			if (roleNum !== undefined) {
				setOrClear('role', roleNum, 0);
			}
		}
		if (typeof posObj.depth === 'number' && Number.isFinite(posObj.depth)) {
			setOrClear('depth', posObj.depth, 4);
		}
		if (typeof posObj.order === 'number' && Number.isFinite(posObj.order)) {
			order = posObj.order;
		}
		if (posObj.outlet !== undefined) {
			if (typeof posObj.outlet === 'string' && posObj.outlet !== '') {
				nextCfg.outlet_name = posObj.outlet;
			} else {
				delete nextCfg.outlet_name;
			}
		} else if (origCfg?.outlet_name && posObj.type !== undefined && posObj.type !== 'outlet') {
			delete nextCfg.outlet_name;
		}
	} else {
		if (typeof rec.position === 'number' && Number.isFinite(rec.position)) {
			position = rec.position;
		}
		if (typeof rec.order === 'number' && Number.isFinite(rec.order)) {
			order = rec.order;
		}
		if (rec.role !== undefined) {
			const roleNum = roleValueToNum(rec.role);
			if (roleNum !== undefined) {
				setOrClear('role', roleNum, 0);
			}
		}
		if (typeof rec.depth === 'number' && Number.isFinite(rec.depth)) {
			setOrClear('depth', rec.depth, 4);
		}
	}

	// Probability & legacy flat flags
	const legacyExplicitExtraKeys = new Set<string>();
	if (typeof rec.probability === 'number' && Number.isFinite(rec.probability)) {
		setOrClear('probability', rec.probability, 100);
	}
	if (typeof rec.useProbability === 'boolean') {
		setOrClear('use_probability', rec.useProbability, true);
		legacyExplicitExtraKeys.add('use_probability');
	}
	if (typeof rec.selective === 'boolean') {
		setOrClear('selective', rec.selective, true);
		legacyExplicitExtraKeys.add('selective');
	}

	// Recursion (prefer whichever of nested vs legacy flat changed relative to original)
	const nestedRec = rec.recursion && typeof rec.recursion === 'object' ? rec.recursion : undefined;
	const origExcl = Boolean(origCfg?.exclude_recursion);
	const origPrev = Boolean(origCfg?.prevent_recursion);

	if (nestedRec?.prevent_incoming !== undefined && rec.excludeRecursion !== undefined) {
		const pick =
			rec.excludeRecursion !== origExcl && nestedRec.prevent_incoming === origExcl
				? rec.excludeRecursion
				: nestedRec.prevent_incoming;
		setOrClear('exclude_recursion', pick, false);
	} else if (typeof nestedRec?.prevent_incoming === 'boolean') {
		setOrClear('exclude_recursion', nestedRec.prevent_incoming, false);
	} else if (typeof rec.excludeRecursion === 'boolean') {
		setOrClear('exclude_recursion', rec.excludeRecursion, false);
	}

	if (nestedRec?.prevent_outgoing !== undefined && rec.preventRecursion !== undefined) {
		const pick =
			rec.preventRecursion !== origPrev && nestedRec.prevent_outgoing === origPrev
				? rec.preventRecursion
				: nestedRec.prevent_outgoing;
		setOrClear('prevent_recursion', pick, false);
	} else if (typeof nestedRec?.prevent_outgoing === 'boolean') {
		setOrClear('prevent_recursion', nestedRec.prevent_outgoing, false);
	} else if (typeof rec.preventRecursion === 'boolean') {
		setOrClear('prevent_recursion', rec.preventRecursion, false);
	}

	const origDelayUntil =
		typeof origCfg?.delay_until_recursion === 'number' && origCfg.delay_until_recursion > 0
			? origCfg.delay_until_recursion
			: null;
	const applyDelayUntil = (raw: unknown) => {
		if (raw === true) {
			nextCfg.delay_until_recursion = 1;
		} else if (typeof raw === 'number' && Number.isFinite(raw) && raw > 0) {
			nextCfg.delay_until_recursion = raw;
		} else if (origDelayUntil !== null) {
			delete nextCfg.delay_until_recursion;
		}
	};
	if (nestedRec?.delay_until !== undefined && rec.delayUntilRecursion !== undefined) {
		const flatNum =
			rec.delayUntilRecursion === true
				? 1
				: typeof rec.delayUntilRecursion === 'number' && rec.delayUntilRecursion > 0
					? rec.delayUntilRecursion
					: null;
		const pick =
			flatNum !== origDelayUntil && nestedRec.delay_until === origDelayUntil
				? rec.delayUntilRecursion
				: nestedRec.delay_until;
		applyDelayUntil(pick);
	} else if (nestedRec?.delay_until !== undefined) {
		applyDelayUntil(nestedRec.delay_until);
	} else if (rec.delayUntilRecursion !== undefined) {
		applyDelayUntil(rec.delayUntilRecursion);
	}

	// Effects
	if (rec.effect && typeof rec.effect === 'object') {
		if (rec.effect.sticky !== undefined) {
			if (typeof rec.effect.sticky === 'number' && rec.effect.sticky > 0) {
				nextCfg.sticky = rec.effect.sticky;
			} else if (origCfg?.sticky && origCfg.sticky > 0) {
				delete nextCfg.sticky;
			}
		}
		if (rec.effect.cooldown !== undefined) {
			if (typeof rec.effect.cooldown === 'number' && rec.effect.cooldown > 0) {
				nextCfg.cooldown = rec.effect.cooldown;
			} else if (origCfg?.cooldown && origCfg.cooldown > 0) {
				delete nextCfg.cooldown;
			}
		}
		if (rec.effect.delay !== undefined) {
			if (typeof rec.effect.delay === 'number' && rec.effect.delay > 0) {
				nextCfg.delay = rec.effect.delay;
			} else if (origCfg?.delay && origCfg.delay > 0) {
				delete nextCfg.delay;
			}
		}
	}

	// Extra (split known st_config keys from arbitrary extra keys)
	if (rec.extra !== undefined) {
		if (rec.extra && typeof rec.extra === 'object' && !Array.isArray(rec.extra)) {
			const unknownExtra: Record<string, unknown> = {};
			for (const [k, v] of Object.entries(rec.extra)) {
				if (EXTRA_KNOWN_ST_CONFIG_KEYS.has(k)) {
					if (v === undefined || v === null || v === '') {
						delete nextCfg[k];
					} else if (k === 'triggers') {
						if (Array.isArray(v) && v.length > 0) {
							nextCfg.triggers = v.map(String);
						} else {
							delete nextCfg.triggers;
						}
					} else {
						nextCfg[k] = cloneValue(v);
					}
				} else if (v !== undefined) {
					unknownExtra[k] = cloneValue(v);
				}
			}
			for (const knownKey of EXTRA_KNOWN_ST_CONFIG_KEYS) {
				if (!(knownKey in rec.extra) && !legacyExplicitExtraKeys.has(knownKey)) {
					delete nextCfg[knownKey];
				}
			}
			if (Object.keys(unknownExtra).length > 0) {
				nextCfg.extra = unknownExtra;
			} else {
				delete nextCfg.extra;
			}
		} else {
			for (const knownKey of EXTRA_KNOWN_ST_CONFIG_KEYS) {
				delete nextCfg[knownKey];
			}
			delete nextCfg.extra;
		}
	}

	const source_uid =
		original?.source_uid ?? (typeof rec.uid === 'number' && Number.isFinite(rec.uid) ? rec.uid : 0);

	return {
		title,
		content,
		keys,
		secondary_keys,
		enabled,
		constant,
		order,
		position,
		source_uid,
		st_config: normalizeSTConfig(nextCfg as LoreSTConfig)
	};
}

/** Backwards-compatible aliases */
export const toSTWorldbookEntry = toWorldbookEntry;
export const fromSTWorldbookEntry = fromWorldbookEntry;

/** Returns only the fields that actually changed compared to `original`, or null if unchanged. */
export function diffLoreEntryPatch(
	original: LoreEntry,
	next: MappedLoreEntryInput
): Partial<MappedLoreEntryInput> | null {
	const patch: Partial<MappedLoreEntryInput> = {};
	if (next.title !== original.title) patch.title = next.title;
	if (next.content !== original.content) patch.content = next.content;
	if (!stringArraysEqual(next.keys, original.keys ?? [])) patch.keys = next.keys;
	if (!stringArraysEqual(next.secondary_keys, original.secondary_keys ?? [])) {
		patch.secondary_keys = next.secondary_keys;
	}
	if (next.enabled !== original.enabled) patch.enabled = next.enabled;
	if (next.constant !== original.constant) patch.constant = next.constant;
	if (next.order !== original.order) patch.order = next.order;
	if (next.position !== (original.position ?? 0)) patch.position = next.position;
	if (next.source_uid !== (original.source_uid ?? 0)) patch.source_uid = next.source_uid;

	const origNorm = normalizeSTConfig(original.st_config);
	const nextNorm = normalizeSTConfig(next.st_config);
	if (!canonicalEqual(origNorm, nextNorm)) {
		patch.st_config = nextNorm;
	}

	return Object.keys(patch).length > 0 ? patch : null;
}

/** Resolves primary and additional worldbook names for the current chat. */
export function resolveCharWorldbookNames(
	bound: readonly ChatLorebook[],
	allBooks: readonly LorebookItem[],
	characterLorebookId: number | null
): CharWorldbookNames {
	if (bound.length === 0) {
		return { primary: null, additional: [] };
	}
	const nameById = new Map<number, string>();
	for (const b of allBooks) {
		nameById.set(b.id, b.name);
	}
	const bookName = (b: ChatLorebook) => nameById.get(b.id) ?? b.name;

	const primaryIdx =
		characterLorebookId !== null ? findCharacterBookIndex(bound, characterLorebookId) : 0;
	const primary = primaryIdx !== -1 ? bookName(bound[primaryIdx]) : null;
	const additional: string[] = [];
	for (let i = 0; i < bound.length; i++) {
		if (i !== primaryIdx) {
			additional.push(bookName(bound[i]));
		}
	}
	return { primary, additional };
}

export type LegacyLorebookEntryPosition =
	| 'before_character_definition'
	| 'after_character_definition'
	| 'before_example_messages'
	| 'after_example_messages'
	| 'before_author_note'
	| 'after_author_note'
	| 'at_depth_as_system'
	| 'at_depth_as_assistant'
	| 'at_depth_as_user';

export interface LegacyLorebookEntry {
	uid: number;
	display_index: number;
	comment: string;
	enabled: boolean;
	type: 'constant' | 'selective' | 'vectorized';
	position: LegacyLorebookEntryPosition;
	depth: number | null;
	order: number;
	probability: number;
	keys: string[];
	logic: WorldbookSelectiveLogic;
	filters: string[];
	scan_depth: 'same_as_global' | number;
	case_sensitive: 'same_as_global' | boolean;
	match_whole_words: 'same_as_global' | boolean;
	use_group_scoring: 'same_as_global' | boolean;
	automation_id: string | null;
	exclude_recursion: boolean;
	prevent_recursion: boolean;
	delay_until_recursion: boolean | number;
	content: string;
	group: string;
	group_prioritized: boolean;
	group_weight: number;
	sticky: number | null;
	cooldown: number | null;
	delay: number | null;
}

export interface LorebookSettings {
	selected_global_lorebooks: string[];
	scan_depth: number;
	context_percentage: number;
	budget_cap: number;
	min_activations: number;
	max_depth: number;
	max_recursion_steps: number;
	insertion_strategy: 'evenly' | 'character_first' | 'global_first';
	include_names: boolean;
	recursive: boolean;
	case_sensitive: boolean;
	match_whole_words: boolean;
	use_group_scoring: boolean;
	overflow_alert: boolean;
}

export const DEFAULT_LOREBOOK_SETTINGS: Readonly<LorebookSettings> = {
	selected_global_lorebooks: [],
	scan_depth: 2,
	context_percentage: 25,
	budget_cap: 0,
	min_activations: 0,
	max_depth: 0,
	max_recursion_steps: 0,
	insertion_strategy: 'character_first',
	include_names: false,
	recursive: true,
	case_sensitive: false,
	match_whole_words: false,
	use_group_scoring: false,
	overflow_alert: false
};

function toLegacyPosition(pos: WorldbookEntry['position']): LegacyLorebookEntryPosition {
	if (pos.type === 'at_depth') {
		if (pos.role === 'assistant') return 'at_depth_as_assistant';
		if (pos.role === 'user') return 'at_depth_as_user';
		return 'at_depth_as_system';
	}
	// Legacy LorebookEntry has no 'outlet' position value.
	if (pos.type === 'outlet') {
		return 'before_character_definition';
	}
	return pos.type;
}

function fromLegacyPosition(pos: LegacyLorebookEntryPosition): {
	type: WorldbookPositionType;
	role?: WorldbookRole;
} {
	if (pos === 'at_depth_as_system') return { type: 'at_depth', role: 'system' };
	if (pos === 'at_depth_as_assistant') return { type: 'at_depth', role: 'assistant' };
	if (pos === 'at_depth_as_user') return { type: 'at_depth', role: 'user' };
	return { type: pos };
}

/**
 * Converts a modern nested WorldbookEntry into the deprecated flat TavernHelper
 * LorebookEntry shape. Fields without backend storage (`display_index`,
 * `use_group_scoring`, `automation_id`) return neutral defaults and are not
 * persisted on write-back.
 */
export function toLegacyLorebookEntry(
	entry: WorldbookEntry,
	displayIndex: number
): LegacyLorebookEntry {
	const extra = entry.extra ?? {};
	return {
		uid: entry.uid,
		display_index: displayIndex,
		comment: entry.name,
		enabled: entry.enabled,
		type: entry.strategy.type,
		position: toLegacyPosition(entry.position),
		depth: entry.position.type === 'at_depth' ? entry.position.depth : null,
		order: entry.position.order,
		probability: entry.probability,
		keys: entry.strategy.keys.map((k) => (k instanceof RegExp ? k.toString() : String(k))),
		logic: entry.strategy.keys_secondary.logic,
		filters: entry.strategy.keys_secondary.keys.map((k) =>
			k instanceof RegExp ? k.toString() : String(k)
		),
		scan_depth: entry.strategy.scan_depth,
		case_sensitive:
			typeof extra.case_sensitive === 'boolean' ? extra.case_sensitive : 'same_as_global',
		match_whole_words:
			typeof extra.match_whole_words === 'boolean' ? extra.match_whole_words : 'same_as_global',
		use_group_scoring: 'same_as_global',
		automation_id: null,
		exclude_recursion: entry.recursion.prevent_incoming,
		prevent_recursion: entry.recursion.prevent_outgoing,
		delay_until_recursion: entry.recursion.delay_until ?? false,
		content: entry.content,
		group: typeof extra.group === 'string' ? extra.group : '',
		group_prioritized: Boolean(extra.group_override),
		group_weight: typeof extra.group_weight === 'number' ? extra.group_weight : 100,
		sticky: entry.effect.sticky,
		cooldown: entry.effect.cooldown,
		delay: entry.effect.delay
	};
}

/**
 * Converts a deprecated flat LorebookEntry (or partial patch) into a modern
 * WorldbookEntryInput suitable for the existing worldbook write path.
 * Fields not present on `input` are left unset (or preserved from `base`).
 */
export function fromLegacyLorebookEntry(
	input: Partial<LegacyLorebookEntry>,
	base?: WorldbookEntry
): WorldbookEntryInput {
	const out: Partial<WorldbookEntry> = {};

	if (typeof input.uid === 'number' && Number.isFinite(input.uid)) {
		out.uid = input.uid;
	} else if (base) {
		out.uid = base.uid;
	}
	if (typeof input.comment === 'string') out.name = input.comment;
	else if (base) out.name = base.name;

	if (typeof input.enabled === 'boolean') out.enabled = input.enabled;
	else if (base) out.enabled = base.enabled;

	if (typeof input.content === 'string') out.content = input.content;
	else if (base) out.content = base.content;

	if (typeof input.probability === 'number' && Number.isFinite(input.probability)) {
		out.probability = input.probability;
	} else if (base) {
		out.probability = base.probability;
	}

	const hasStrategyChange =
		input.type !== undefined ||
		input.keys !== undefined ||
		input.logic !== undefined ||
		input.filters !== undefined ||
		input.scan_depth !== undefined;
	if (hasStrategyChange || base) {
		const strat: Partial<WorldbookEntry['strategy']> = base ? cloneValue(base.strategy) : {};
		if (input.type !== undefined) strat.type = input.type;
		if (Array.isArray(input.keys)) strat.keys = input.keys.map(String);
		if (input.logic !== undefined || Array.isArray(input.filters)) {
			const prevSec = strat.keys_secondary ?? { logic: 'and_any' as const, keys: [] };
			strat.keys_secondary = {
				logic: input.logic ?? prevSec.logic,
				keys: Array.isArray(input.filters) ? input.filters.map(String) : [...prevSec.keys]
			};
		}
		if (input.scan_depth !== undefined) strat.scan_depth = input.scan_depth;
		out.strategy = strat as WorldbookEntry['strategy'];
	}

	const hasPositionChange =
		input.position !== undefined || input.depth !== undefined || input.order !== undefined;
	if (hasPositionChange || base) {
		const pos: Partial<WorldbookEntry['position']> = base ? cloneValue(base.position) : {};
		if (input.position !== undefined) {
			const mapped = fromLegacyPosition(input.position);
			pos.type = mapped.type;
			if (mapped.role !== undefined) pos.role = mapped.role;
		}
		if (typeof input.depth === 'number' && Number.isFinite(input.depth)) {
			pos.depth = input.depth;
		}
		if (typeof input.order === 'number' && Number.isFinite(input.order)) {
			pos.order = input.order;
		}
		out.position = pos as WorldbookEntry['position'];
	}

	const hasRecursionChange =
		input.exclude_recursion !== undefined ||
		input.prevent_recursion !== undefined ||
		input.delay_until_recursion !== undefined;
	if (hasRecursionChange || base) {
		const rec: Partial<WorldbookEntry['recursion']> = base ? cloneValue(base.recursion) : {};
		if (typeof input.exclude_recursion === 'boolean') {
			rec.prevent_incoming = input.exclude_recursion;
		}
		if (typeof input.prevent_recursion === 'boolean') {
			rec.prevent_outgoing = input.prevent_recursion;
		}
		if (input.delay_until_recursion !== undefined) {
			if (input.delay_until_recursion === true) {
				rec.delay_until = 1;
			} else if (
				typeof input.delay_until_recursion === 'number' &&
				Number.isFinite(input.delay_until_recursion) &&
				input.delay_until_recursion > 0
			) {
				rec.delay_until = input.delay_until_recursion;
			} else {
				rec.delay_until = null;
			}
		}
		out.recursion = rec as WorldbookEntry['recursion'];
	}

	const hasEffectChange =
		input.sticky !== undefined || input.cooldown !== undefined || input.delay !== undefined;
	if (hasEffectChange || base) {
		const eff: Partial<WorldbookEntry['effect']> = base ? cloneValue(base.effect) : {};
		if (input.sticky !== undefined) eff.sticky = input.sticky;
		if (input.cooldown !== undefined) eff.cooldown = input.cooldown;
		if (input.delay !== undefined) eff.delay = input.delay;
		out.effect = eff as WorldbookEntry['effect'];
	}

	const hasExtraChange =
		input.case_sensitive !== undefined ||
		input.match_whole_words !== undefined ||
		input.group !== undefined ||
		input.group_prioritized !== undefined ||
		input.group_weight !== undefined;
	if (hasExtraChange || base?.extra) {
		const baseExtra = base?.extra ? cloneValue(base.extra) : {};
		const nextExtra: Record<string, unknown> = { ...baseExtra };

		if (input.case_sensitive !== undefined) {
			if (input.case_sensitive === 'same_as_global') delete nextExtra.case_sensitive;
			else nextExtra.case_sensitive = input.case_sensitive;
		}
		if (input.match_whole_words !== undefined) {
			if (input.match_whole_words === 'same_as_global') delete nextExtra.match_whole_words;
			else nextExtra.match_whole_words = input.match_whole_words;
		}
		if (input.group !== undefined) {
			if (input.group === '') delete nextExtra.group;
			else nextExtra.group = input.group;
		}
		if (input.group_prioritized !== undefined) {
			if (input.group_prioritized || 'group_override' in baseExtra) {
				nextExtra.group_override = input.group_prioritized;
			}
		}
		if (typeof input.group_weight === 'number' && Number.isFinite(input.group_weight)) {
			if (input.group_weight !== 100 || 'group_weight' in baseExtra) {
				nextExtra.group_weight = input.group_weight;
			}
		}

		if (Object.keys(nextExtra).length > 0 || base?.extra) {
			out.extra = nextExtra;
		}
	}

	return out;
}
