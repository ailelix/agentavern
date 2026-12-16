import { api, ApiError } from '../lib/api.ts';
import { compatReport } from '../lib/compatReport.ts';
import type {
	CharacterDetail,
	ChatDetail,
	ChatLorebook,
	ChatMessage,
	LorebookItem
} from '../lib/types.ts';
import type { CompatChatMessage } from './types.ts';

export interface CachedFloor extends CompatChatMessage {
	dbId: number;
	swipeTotal: number;
	siblingIds: number[];
}

export function deepClone<T>(val: T): T {
	if (val === null || typeof val !== 'object') return val;
	try {
		return structuredClone(val);
	} catch {
		return JSON.parse(JSON.stringify(val)) as T;
	}
}

export function parsePathSegments(path: string): string[] {
	const segments: string[] = [];
	let cur = '';
	let i = 0;
	while (i < path.length) {
		const ch = path[i];
		if (ch === '.') {
			if (cur !== '') {
				segments.push(cur);
				cur = '';
			}
			i++;
		} else if (ch === '[') {
			if (cur !== '') {
				segments.push(cur);
				cur = '';
			}
			const close = path.indexOf(']', i + 1);
			if (close === -1) {
				cur += path.slice(i);
				break;
			}
			let inner = path.slice(i + 1, close).trim();
			if (
				(inner.startsWith('"') && inner.endsWith('"')) ||
				(inner.startsWith("'") && inner.endsWith("'"))
			) {
				inner = inner.slice(1, -1);
			}
			segments.push(inner);
			i = close + 1;
		} else {
			cur += ch;
			i++;
		}
	}
	if (cur !== '') segments.push(cur);
	return segments;
}

export function getByPath(obj: unknown, path: string): unknown {
	if (!path) return obj;
	const segs = parsePathSegments(path);
	let cur: unknown = obj;
	for (const seg of segs) {
		if (cur === null || typeof cur !== 'object') return undefined;
		if (Array.isArray(cur)) {
			const idx = Number(seg);
			if (!Number.isInteger(idx) || idx < 0 || idx >= cur.length) return undefined;
			cur = cur[idx];
		} else {
			cur = (cur as Record<string, unknown>)[seg];
		}
	}
	return cur;
}

export function setByPath(obj: Record<string, unknown>, path: string, value: unknown): void {
	const segs = parsePathSegments(path);
	if (segs.length === 0) return;
	let cur: Record<string, unknown> | unknown[] = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		const seg = segs[i];
		const nextSeg = segs[i + 1];
		const nextIsIndex = /^\d+$/.test(nextSeg);
		if (Array.isArray(cur)) {
			const idx = Number(seg);
			if (!cur[idx] || typeof cur[idx] !== 'object') {
				cur[idx] = nextIsIndex ? [] : {};
			}
			cur = cur[idx] as Record<string, unknown> | unknown[];
		} else {
			if (!cur[seg] || typeof cur[seg] !== 'object') {
				cur[seg] = nextIsIndex ? [] : {};
			}
			cur = cur[seg] as Record<string, unknown> | unknown[];
		}
	}
	const last = segs[segs.length - 1];
	if (Array.isArray(cur)) {
		cur[Number(last)] = value;
	} else {
		cur[last] = value;
	}
}

export function deleteByPath(obj: Record<string, unknown>, path: string): boolean {
	const segs = parsePathSegments(path);
	if (segs.length === 0) return false;
	let cur: unknown = obj;
	for (let i = 0; i < segs.length - 1; i++) {
		if (cur === null || typeof cur !== 'object') return false;
		const seg = segs[i];
		cur = Array.isArray(cur) ? cur[Number(seg)] : (cur as Record<string, unknown>)[seg];
	}
	if (cur === null || typeof cur !== 'object') return false;
	const last = segs[segs.length - 1];
	if (Array.isArray(cur)) {
		const idx = Number(last);
		if (!Number.isInteger(idx) || idx < 0 || idx >= cur.length) return false;
		cur.splice(idx, 1);
		return true;
	}
	const rec = cur as Record<string, unknown>;
	if (!(last in rec)) return false;
	delete rec[last];
	return true;
}

export function mergeDeep(
	target: Record<string, unknown>,
	source: Record<string, unknown>,
	insertOnly = false
): Record<string, unknown> {
	for (const [k, v] of Object.entries(source)) {
		if (
			v !== null &&
			typeof v === 'object' &&
			!Array.isArray(v) &&
			target[k] !== null &&
			typeof target[k] === 'object' &&
			!Array.isArray(target[k])
		) {
			mergeDeep(target[k] as Record<string, unknown>, v as Record<string, unknown>, insertOnly);
		} else if (!insertOnly || !(k in target)) {
			target[k] = deepClone(v);
		}
	}
	return target;
}

export class CompatSyncCache {
	chatId = 0;
	characterId = 0;
	chatDetail: ChatDetail | null = null;
	characterDetail: CharacterDetail | null = null;
	/** The card as SillyTavern stores it, for getContext().characters; null if unavailable. */
	stCharacter: Record<string, unknown> | null = null;
	chatLorebooks: ChatLorebook[] = [];
	lorebooks: LorebookItem[] = [];
	floors: CachedFloor[] = [];
	variables: {
		global: Record<string, unknown>;
		character: Record<string, unknown>;
		chat: Record<string, unknown>;
	} = {
		global: {},
		character: {},
		chat: {}
	};

	async load(chatId: number): Promise<void> {
		this.chatId = chatId;
		const chat = await api.getChat(chatId);
		this.chatDetail = chat;
		this.characterId = chat.character_id;

		const [
			charDetail,
			stCharacter,
			globalVars,
			charVars,
			chatVars,
			chatLorebooks,
			lorebooks,
			rawStates
		] = await Promise.all([
			api.getCharacter(chat.character_id),
			api.getSTCharacter(chat.character_id).catch(() => null),
			api.getVariables('global', 0),
			api.getVariables('character', chat.character_id),
			api.getVariables('chat', chat.id),
			api.getChatLorebooks(chat.id),
			api.listLorebooks(),
			Promise.all(
				chat.messages.map((m) =>
					api.getMessageRawState(m.id).catch(() => ({ data: {}, schema: null }))
				)
			)
		]);

		this.characterDetail = charDetail;
		this.stCharacter = stCharacter;
		this.chatLorebooks = chatLorebooks;
		this.lorebooks = lorebooks;
		this.variables = {
			global: globalVars ?? {},
			character: charVars ?? {},
			chat: chatVars ?? {}
		};

		this.floors = chat.messages.map((m: ChatMessage, idx: number) => {
			const statData = (rawStates[idx]?.data ?? {}) as Record<string, unknown>;
			const name = m.role === 'user' ? chat.persona_name || 'User' : chat.character_name;
			return {
				dbId: m.id,
				message_id: m.floor,
				name,
				role: m.role,
				is_hidden: false,
				message: m.content,
				data: { stat_data: statData },
				extra: {},
				swipe_id: Math.max(0, (m.swipe?.index ?? 1) - 1),
				swipes: [m.content],
				swipes_data: [{ stat_data: deepClone(statData) }],
				swipeTotal: m.swipe?.total ?? 1,
				siblingIds: m.swipe?.siblings ?? [m.id]
			};
		});
	}

	resolveFloorIndex(idOrDepth?: number | 'latest'): number {
		const n = this.floors.length;
		if (n === 0) return -1;
		if (idOrDepth === undefined || idOrDepth === 'latest') return n - 1;
		const idx = idOrDepth < 0 ? n + idOrDepth : idOrDepth;
		if (idx < 0 || idx >= n) return -1;
		return idx;
	}

	getScopeVars(scope: 'global' | 'character' | 'chat'): Record<string, unknown> {
		return deepClone(this.variables[scope]);
	}

	setScopeVars(scope: 'global' | 'character' | 'chat', next: Record<string, unknown>): void {
		const copy = deepClone(next);
		this.variables[scope] = copy;
		const owner = scope === 'global' ? 0 : scope === 'character' ? this.characterId : this.chatId;
		void api.putVariables(scope, owner, copy).catch((err) => {
			const msg = err instanceof ApiError ? err.message : String(err);
			compatReport.recordWriteFailure(`putVariables(${scope})`, msg);
		});
	}

	getMessageStateData(idOrDepth?: number | 'latest'): Record<string, unknown> {
		const idx = this.resolveFloorIndex(idOrDepth);
		if (idx === -1) return {};
		return deepClone((this.floors[idx].data?.stat_data as Record<string, unknown>) ?? {});
	}

	setMessageStateData(
		idOrDepth: number | 'latest' | undefined,
		statData: Record<string, unknown>
	): number {
		const idx = this.resolveFloorIndex(idOrDepth);
		if (idx === -1) return -1;
		const floor = this.floors[idx];
		const copy = deepClone(statData);
		floor.data = { ...(floor.data ?? {}), stat_data: copy };
		void api.putMessageRawState(floor.dbId, copy).catch((err) => {
			const msg = err instanceof ApiError ? err.message : String(err);
			compatReport.recordWriteFailure(`putMessageRawState(#${floor.message_id})`, msg);
		});
		return floor.message_id;
	}
}
