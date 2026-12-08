import { navigate } from '../router.svelte.ts';
import type {
	AgentRun,
	AppSettings,
	AuthStatus,
	CharacterDetail,
	CharacterListItem,
	ChatDetail,
	ChatListItem,
	ChatMemoryResponse,
	ChatMessage,
	ConnectionParams,
	ConnectionTestResult,
	ConnectionView,
	ImportResult,
	JobInfo,
	LoreEntry,
	MessageStatePayload,
	Persona,
	PresetEntry,
	PresetItem,
	RawStatePayload,
	RegexScript,
	CardScriptFull,
	CardScriptSummary
} from './types';

export class ApiError extends Error {
	status: number;
	code: string;

	constructor(status: number, code: string, message: string) {
		super(message);
		this.status = status;
		this.code = code;
	}
}

async function parseErrorResponse(res: Response): Promise<ApiError> {
	let code = 'internal';
	let msg = `请求失败 (${res.status})`;
	try {
		const data = (await res.json()) as { error?: string; code?: string };
		if (data?.error) msg = data.error;
		if (data?.code) code = data.code;
	} catch {
		// ignore non-JSON error body
	}
	if (res.status === 401 && typeof window !== 'undefined' && window.location.pathname !== '/login') {
		void navigate('/login');
	}
	return new ApiError(res.status, code, msg);
}

export async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
	const headers = new Headers(init.headers);
	if (typeof init.body === 'string' && !headers.has('Content-Type')) {
		headers.set('Content-Type', 'application/json');
	}
	const res = await fetch(path, { ...init, headers });
	if (!res.ok) {
		throw await parseErrorResponse(res);
	}
	return (await res.json()) as T;
}

export interface SSEEvent {
	event: string;
	data: unknown;
}

export async function* postSSE(
	path: string,
	body?: unknown,
	signal?: AbortSignal
): AsyncGenerator<SSEEvent> {
	const headers: Record<string, string> = {};
	let encoded: string | undefined;
	if (body !== undefined) {
		headers['Content-Type'] = 'application/json';
		encoded = JSON.stringify(body);
	}

	const res = await fetch(path, {
		method: 'POST',
		headers,
		body: encoded,
		signal
	});

	if (!res.ok) {
		throw await parseErrorResponse(res);
	}
	if (!res.body) {
		throw new ApiError(500, 'internal', '服务器未返回流式响应');
	}

	const reader = res.body.getReader();
	const decoder = new TextDecoder('utf-8');
	let buffer = '';
	let curEvent = '';
	let curData: string[] = [];

	const flushFrame = (): SSEEvent | null => {
		if (!curEvent && curData.length === 0) return null;
		const eventName = curEvent || 'message';
		const rawData = curData.join('\n');
		curEvent = '';
		curData = [];
		let parsed: unknown = rawData;
		if (rawData) {
			try {
				parsed = JSON.parse(rawData);
			} catch {
				parsed = rawData;
			}
		}
		return { event: eventName, data: parsed };
	};

	try {
		while (true) {
			const { value, done } = await reader.read();
			if (done) break;
			buffer += decoder.decode(value, { stream: true });

			let nlIdx: number;
			while ((nlIdx = buffer.indexOf('\n')) !== -1) {
				let line = buffer.slice(0, nlIdx);
				buffer = buffer.slice(nlIdx + 1);
				if (line.endsWith('\r')) {
					line = line.slice(0, -1);
				}

				if (line === '') {
					const frame = flushFrame();
					if (frame) yield frame;
					continue;
				}
				if (line.startsWith(':')) {
					continue;
				}
				if (line.startsWith('event:')) {
					curEvent = line.slice(6).trim();
				} else if (line.startsWith('data:')) {
					curData.push(line.slice(5).trimStart());
				}
			}
		}

		const tail = decoder.decode();
		if (tail) buffer += tail;
		if (buffer.trim()) {
			for (const rawLine of buffer.split(/\r?\n/)) {
				if (rawLine.startsWith('event:')) {
					curEvent = rawLine.slice(6).trim();
				} else if (rawLine.startsWith('data:')) {
					curData.push(rawLine.slice(5).trimStart());
				}
			}
		}
		const lastFrame = flushFrame();
		if (lastFrame) yield lastFrame;
	} finally {
		reader.releaseLock();
	}
}

export function subscribeJobs(chatId: number, onUpdate: (jobs: JobInfo[]) => void): () => void {
	const es = new EventSource(`/api/chats/${chatId}/jobs/events`);
	const handler = (ev: MessageEvent<string>) => {
		try {
			const parsed = JSON.parse(ev.data) as JobInfo[];
			onUpdate(Array.isArray(parsed) ? parsed : []);
		} catch {
			// ignore malformed frame
		}
	};
	es.addEventListener('jobs', handler as EventListener);
	return () => {
		es.removeEventListener('jobs', handler as EventListener);
		es.close();
	};
}

export const api = {
	authStatus: () => apiFetch<AuthStatus>('/api/auth/status'),
	login: (password: string) =>
		apiFetch<{ ok: boolean }>('/api/auth/login', {
			method: 'POST',
			body: JSON.stringify({ password })
		}),
	logout: () => apiFetch<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),

	importFile: (file: File) => {
		const fd = new FormData();
		fd.append('file', file);
		return apiFetch<ImportResult>('/api/import', { method: 'POST', body: fd });
	},

	listCharacters: () => apiFetch<CharacterListItem[]>('/api/characters'),
	getCharacter: (id: number) => apiFetch<CharacterDetail>(`/api/characters/${id}`),
	deleteCharacter: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/characters/${id}`, { method: 'DELETE' }),

	listLoreEntries: (lorebookId: number) =>
		apiFetch<LoreEntry[]>(`/api/lorebooks/${lorebookId}/entries`),
	patchLoreEntry: (
		id: number,
		patch: Partial<Pick<LoreEntry, 'title' | 'content' | 'keys' | 'enabled' | 'constant' | 'zone' | 'mvu_role'>>
	) =>
		apiFetch<LoreEntry>(`/api/lore-entries/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),

	listPresets: () => apiFetch<PresetItem[]>('/api/presets'),
	listPresetEntries: (presetId: number) =>
		apiFetch<PresetEntry[]>(`/api/presets/${presetId}/entries`),
	patchPresetEntry: (id: number, patch: { enabled?: boolean; content?: string }) =>
		apiFetch<PresetEntry>(`/api/preset-entries/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deletePreset: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/presets/${id}`, { method: 'DELETE' }),

	listRegex: (scope?: string, owner?: number) => {
		const q = new URLSearchParams();
		if (scope) q.set('scope', scope);
		if (owner !== undefined) q.set('owner', String(owner));
		const qs = q.toString();
		return apiFetch<RegexScript[]>(`/api/regex${qs ? `?${qs}` : ''}`);
	},
	patchRegex: (id: number, disabled: boolean) =>
		apiFetch<RegexScript>(`/api/regex/${id}`, {
			method: 'PATCH',
			body: JSON.stringify({ disabled })
		}),

	listPersonas: () => apiFetch<Persona[]>('/api/personas'),
	createPersona: (data: { name: string; description: string; is_default: boolean }) =>
		apiFetch<Persona>('/api/personas', { method: 'POST', body: JSON.stringify(data) }),
	patchPersona: (
		id: number,
		patch: Partial<Pick<Persona, 'name' | 'description' | 'is_default'>>
	) =>
		apiFetch<Persona>(`/api/personas/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deletePersona: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/personas/${id}`, { method: 'DELETE' }),

	listConnections: () => apiFetch<ConnectionView[]>('/api/connections'),
	createConnection: (data: {
		name: string;
		provider: ConnectionView['provider'];
		base_url: string;
		api_key: string;
		model: string;
		params?: ConnectionParams;
	}) => apiFetch<ConnectionView>('/api/connections', { method: 'POST', body: JSON.stringify(data) }),
	patchConnection: (
		id: number,
		patch: {
			name?: string;
			provider?: ConnectionView['provider'];
			base_url?: string;
			api_key?: string;
			model?: string;
			params?: ConnectionParams;
		}
	) =>
		apiFetch<ConnectionView>(`/api/connections/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deleteConnection: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/connections/${id}`, { method: 'DELETE' }),
	testConnection: (id: number) =>
		apiFetch<ConnectionTestResult>(`/api/connections/${id}/test`, { method: 'POST' }),

	getSettings: () => apiFetch<AppSettings>('/api/settings'),
	putSettings: (patch: Partial<AppSettings>) =>
		apiFetch<AppSettings>('/api/settings', { method: 'PUT', body: JSON.stringify(patch) }),

	listCharacterChats: (charId: number) =>
		apiFetch<ChatListItem[]>(`/api/characters/${charId}/chats`),
	createCharacterChat: (charId: number, data: { persona_id?: number | null; greeting: number }) =>
		apiFetch<ChatDetail>(`/api/characters/${charId}/chats`, {
			method: 'POST',
			body: JSON.stringify(data)
		}),
	getChat: (chatId: number) => apiFetch<ChatDetail>(`/api/chats/${chatId}`),
	patchChat: (chatId: number, title: string) =>
		apiFetch<{ id: number; title: string; updated_at: string }>(`/api/chats/${chatId}`, {
			method: 'PATCH',
			body: JSON.stringify({ title })
		}),
	deleteChat: (chatId: number) =>
		apiFetch<{ ok: boolean }>(`/api/chats/${chatId}`, { method: 'DELETE' }),
	getChatMemory: (chatId: number) => apiFetch<ChatMemoryResponse>(`/api/chats/${chatId}/memory`),

	selectMessage: (msgId: number) =>
		apiFetch<ChatDetail>(`/api/messages/${msgId}/select`, { method: 'POST' }),
	patchMessage: (msgId: number, content: string) =>
		apiFetch<ChatMessage>(`/api/messages/${msgId}`, {
			method: 'PATCH',
			body: JSON.stringify({ content })
		}),
	deleteMessage: (msgId: number) =>
		apiFetch<{ deleted_ids: number[]; current_leaf_id: number | null }>(`/api/messages/${msgId}`, {
			method: 'DELETE'
		}),
	getMessageRuns: (msgId: number) => apiFetch<AgentRun[]>(`/api/messages/${msgId}/runs`),
	getMessageState: (msgId: number) =>
		apiFetch<MessageStatePayload | null>(`/api/messages/${msgId}/state`),
	getMessageRawState: (msgId: number) =>
		apiFetch<RawStatePayload>(`/api/messages/${msgId}/state/raw`),
	putMessageRawState: (msgId: number, data: Record<string, unknown>) =>
		apiFetch<RawStatePayload>(`/api/messages/${msgId}/state/raw`, {
			method: 'PUT',
			body: JSON.stringify({ data })
		}),

	getVariables: (scope: 'global' | 'character' | 'chat', owner = 0) =>
		apiFetch<Record<string, unknown>>(`/api/variables?scope=${scope}&owner=${owner}`),
	putVariables: (
		scope: 'global' | 'character' | 'chat',
		owner: number,
		data: Record<string, unknown>
	) =>
		apiFetch<Record<string, unknown>>(`/api/variables?scope=${scope}&owner=${owner}`, {
			method: 'PUT',
			body: JSON.stringify(data)
		}),

	appendChatMessage: (chatId: number, role: 'user' | 'assistant' | 'system', content: string) =>
		apiFetch<ChatMessage>(`/api/chats/${chatId}/messages`, {
			method: 'POST',
			body: JSON.stringify({ role, content })
		}),

	generateCompatText: (
		chatId: number,
		req: {
			mode: 'generate' | 'raw';
			user_input?: string;
			prompts?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
		}
	) =>
		apiFetch<{ text: string }>(`/api/chats/${chatId}/generate`, {
			method: 'POST',
			body: JSON.stringify(req)
		}),

	listCharacterScripts: (charId: number) =>
		apiFetch<CardScriptFull[]>(`/api/characters/${charId}/scripts`),

	patchCardScript: (id: number, enabled: boolean) =>
		apiFetch<CardScriptSummary>(`/api/card-scripts/${id}`, {
			method: 'PATCH',
			body: JSON.stringify({ enabled })
		}),

	putCharacterStateSchema: (charId: number, jsonSchema: unknown) =>
		apiFetch<{ character_id: number; state_template: { field_count: number; tuple_count: number } }>(
			`/api/characters/${charId}/state-schema`,
			{
				method: 'PUT',
				body: JSON.stringify({ json_schema: jsonSchema })
			}
		)
};
