import type { ChatLorebook, LorebookItem, LoreEntry } from '../lib/types.ts';

export interface STWorldbookEntry {
	uid: number;
	comment: string;
	name: string;
	content: string;
	key: string[];
	keys: string[];
	keysecondary: string[];
	secondary_keys: string[];
	enabled: boolean;
	disable: boolean;
	constant: boolean;
	order: number;
	position: number;
	depth: number;
	probability: number;
	useProbability: boolean;
	selective: boolean;
	selectiveLogic: number;
	excludeRecursion: boolean;
	preventRecursion: boolean;
	delayUntilRecursion: boolean;
	[key: string]: unknown;
}

export interface MappedLoreEntryInput {
	title: string;
	content: string;
	keys: string[];
	secondary_keys: string[];
	enabled: boolean;
	constant: boolean;
	order: number;
}

export interface CharWorldbookNames {
	primary: string | null;
	additional: string[];
}

function normalizeStringArray(val: unknown): string[] | null {
	if (!Array.isArray(val)) return null;
	return val.map((item) => String(item));
}

export function stringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
	if (a.length !== b.length) return false;
	for (let i = 0; i < a.length; i++) {
		if (a[i] !== b[i]) return false;
	}
	return true;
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

/** Converts an AgenTavern LoreEntry to an ST / TavernHelper worldbook entry (filling both legacy and modern field aliases). */
export function toSTWorldbookEntry(entry: LoreEntry): STWorldbookEntry {
	const enabled = Boolean(entry.enabled);
	const keys = [...(entry.keys ?? [])];
	const secondaryKeys = [...(entry.secondary_keys ?? [])];
	return {
		uid: entry.id,
		comment: entry.title,
		name: entry.title,
		content: entry.content,
		key: keys,
		keys: [...keys],
		keysecondary: secondaryKeys,
		secondary_keys: [...secondaryKeys],
		enabled,
		disable: !enabled,
		constant: Boolean(entry.constant),
		order: entry.order,
		// Sensible defaults for ST-only fields discarded by AgenTavern's storage model.
		position: entry.position ?? 0,
		depth: 4,
		probability: 100,
		useProbability: true,
		selective: true,
		selectiveLogic: 0,
		excludeRecursion: false,
		preventRecursion: false,
		delayUntilRecursion: false
	};
}

/** Converts an ST / TavernHelper worldbook entry back into AgenTavern patch/create fields. */
export function fromSTWorldbookEntry(
	st: Partial<STWorldbookEntry>,
	original?: LoreEntry
): MappedLoreEntryInput {
	const title =
		typeof st.comment === 'string'
			? st.comment
			: typeof st.name === 'string'
				? st.name
				: (original?.title ?? '');

	const content = typeof st.content === 'string' ? st.content : (original?.content ?? '');
	const keys = pickUpdatedStringArray(st.key, st.keys, original?.keys);
	const secondary_keys = pickUpdatedStringArray(
		st.keysecondary,
		st.secondary_keys,
		original?.secondary_keys
	);

	// On conflict between enabled and disable, disable === true wins.
	let enabled: boolean;
	if (st.disable === true) {
		enabled = false;
	} else if (typeof st.enabled === 'boolean') {
		enabled = st.enabled;
	} else if (typeof st.disable === 'boolean') {
		enabled = !st.disable;
	} else {
		enabled = original?.enabled ?? true;
	}

	const constant = typeof st.constant === 'boolean' ? st.constant : (original?.constant ?? false);
	const order =
		typeof st.order === 'number' && Number.isFinite(st.order) ? st.order : (original?.order ?? 100);

	return {
		title,
		content,
		keys,
		secondary_keys,
		enabled,
		constant,
		order
	};
}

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

	const charIdx =
		characterLorebookId !== null ? bound.findIndex((b) => b.id === characterLorebookId) : -1;
	const primaryIdx = charIdx !== -1 ? charIdx : 0;
	const primary = bookName(bound[primaryIdx]);
	const additional: string[] = [];
	for (let i = 0; i < bound.length; i++) {
		if (i !== primaryIdx) {
			additional.push(bookName(bound[i]));
		}
	}
	return { primary, additional };
}
