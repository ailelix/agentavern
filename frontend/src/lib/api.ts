import { navigate } from '../router.svelte.ts';
import type {
	AgentRun,
	AuthStatus,
	BackendVariableScope,
	CardScriptFull,
	CardScriptSummary,
	CatalogModel,
	CatalogStatus,
	CharacterDetail,
	CharacterListItem,
	CharacterPatch,
	ChatDetail,
	ChatListItem,
	ChatLorebook,
	ChatMemoryResponse,
	ChatMessage,
	ChatUsage,
	ContextPreview,
	CompatBootstrapData,
	CompatFileUploadResponse,
	CompatGenerateRequest,
	CompatGenerateResult,
	CompatGenerateSSECallbacks,
	CompatGenerateToolCall,
	CompatGenerateToolCallEvent,
	CompatModelsResponse,
	CompatRenderRequest,
	CompatRenderResponse,
	ImportResult,
	JobInfo,
	LorebookItem,
	LoreEntry,
	LoreSTConfig,
	MessageStatePayload,
	ModelProfile,
	MvuCommitRequest,
	MvuCommitResponse,
	Persona,
	PresetEntry,
	PresetItem,
	Provider,
	ProviderConfig,
	ProviderModelItem,
	ProviderModelOverrides,
	ProviderSecretsInput,
	ProviderSource,
	PresetScript,
	STChatCompletionSettings,
	RawStatePayload,
	RegexPatch,
	RegexScript,
	RotateMessagesRequest,
	RotateMessagesResponse,
	ScopePatch,
	Settings,
	Skill,
	SkillInstallResult,
	SpliceDeleteMessagesRequest,
	SpliceDeleteMessagesResponse,
	UserProfileResponse,
	UserProfileScopeCard,
	WallpaperItem
} from './types.ts';
import type { CharacterStateTemplate } from './types.ts';

import { ApiError } from './apiError.ts';

export { ApiError };

const variableRevisions = new Map<string, number>();

function variableRevKey(scope: BackendVariableScope, owner: number, key = ''): string {
	return `${scope}:${owner}:${key}`;
}

function parseRevisionHeader(res: Response): number | undefined {
	const raw = res.headers?.get?.('X-Variable-Revision');
	if (!raw) return undefined;
	const parsed = Number.parseInt(raw, 10);
	return Number.isFinite(parsed) && parsed >= 0 ? parsed : undefined;
}

function buildVariablesUrl(
	scope: BackendVariableScope,
	owner = 0,
	key?: string,
	expectedRevision?: number
): string {
	const q = new URLSearchParams();
	q.set('scope', scope);
	q.set('owner', String(owner));
	if (key) {
		q.set('key', key);
	}
	if (expectedRevision !== undefined && expectedRevision !== null) {
		q.set('expected_revision', String(expectedRevision));
	}
	return `/api/variables?${q.toString()}`;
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
	if (
		res.status === 401 &&
		typeof window !== 'undefined' &&
		window.location.pathname !== '/login'
	) {
		navigate('/login');
	}
	return new ApiError(res.status, code, msg, parseRevisionHeader(res));
}

async function fetchVariablesWithRev(
	scope: BackendVariableScope,
	owner: number,
	key: string | undefined,
	init: RequestInit = {},
	expectedRevision?: number
): Promise<{ data: Record<string, unknown>; revision: number | undefined }> {
	const headers = new Headers(init.headers);
	if (typeof init.body === 'string' && !headers.has('Content-Type')) {
		headers.set('Content-Type', 'application/json');
	}
	const url = buildVariablesUrl(scope, owner, key, expectedRevision);
	const res = await fetch(url, { ...init, headers });
	const rev = parseRevisionHeader(res);
	if (rev !== undefined) {
		variableRevisions.set(variableRevKey(scope, owner, key ?? ''), rev);
	}
	if (!res.ok) {
		throw await parseErrorResponse(res);
	}
	const text = await res.text();
	const data = text ? (JSON.parse(text) as Record<string, unknown>) : {};
	return { data, revision: rev };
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
	if (res.status === 204 || res.status === 202) {
		return undefined as T;
	}
	const text = await res.text();
	if (!text) {
		return undefined as T;
	}
	return JSON.parse(text) as T;
}

export interface SSEEvent {
	event: string;
	data: unknown;
	id?: string;
}

async function* readSSEStream(res: Response): AsyncGenerator<SSEEvent> {
	if (!res.body) {
		throw new ApiError(500, 'internal', '服务器未返回流式响应');
	}

	const reader = res.body.getReader();
	const decoder = new TextDecoder('utf-8');
	let buffer = '';
	let curEvent = '';
	let curId = '';
	let curData: string[] = [];

	const flushFrame = (): SSEEvent | null => {
		if (!curEvent && !curId && curData.length === 0) return null;
		const eventName = curEvent || 'message';
		const rawData = curData.join('\n');
		const id = curId || undefined;
		curEvent = '';
		curId = '';
		curData = [];
		let parsed: unknown = rawData;
		if (rawData) {
			try {
				parsed = JSON.parse(rawData);
			} catch {
				parsed = rawData;
			}
		}
		return id !== undefined ? { event: eventName, data: parsed, id } : { event: eventName, data: parsed };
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
				if (line.startsWith('id:')) {
					curId = line.slice(3).trim();
				} else if (line.startsWith('event:')) {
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
				if (rawLine.startsWith('id:')) {
					curId = rawLine.slice(3).trim();
				} else if (rawLine.startsWith('event:')) {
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
	yield* readSSEStream(res);
}

export async function* getSSE(path: string, signal?: AbortSignal): AsyncGenerator<SSEEvent> {
	const stream = await openGetSSE(path, signal);
	if (!stream) return;
	yield* stream;
}

/** Opens a GET SSE stream, returning null on 204 No Content so callers can distinguish idle from EOF. */
export async function openGetSSE(
	path: string,
	signal?: AbortSignal
): Promise<AsyncGenerator<SSEEvent> | null> {
	const res = await fetch(path, {
		method: 'GET',
		signal
	});
	if (res.status === 204) {
		return null;
	}
	if (!res.ok) {
		throw await parseErrorResponse(res);
	}
	return readSSEStream(res);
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

function uploadImageForm(url: string, file: File) {
	const fd = new FormData();
	fd.append('file', file);
	return apiFetch<{ avatar: string; avatar_path: string }>(url, {
		method: 'PUT',
		body: fd
	});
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
	importRawResource: (file: File | Blob, filename: string): Promise<Response> => {
		const fd = new FormData();
		fd.append('file', file, filename);
		return fetch('/api/import', { method: 'POST', body: fd });
	},

	listCharacters: () => apiFetch<CharacterListItem[]>('/api/characters'),
	getCharacter: (id: number) => apiFetch<CharacterDetail>(`/api/characters/${id}`),
	createCharacter: (body: Record<string, unknown>) =>
		apiFetch<CharacterDetail>('/api/characters', {
			method: 'POST',
			body: JSON.stringify(body)
		}),
	patchCharacter: (id: number, patch: CharacterPatch) =>
		apiFetch<CharacterDetail>(`/api/characters/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	uploadAvatar: (charId: number, file: File) =>
		uploadImageForm(`/api/characters/${charId}/avatar`, file),
	uploadPersonaAvatar: (personaId: number, file: File) =>
		uploadImageForm(`/api/personas/${personaId}/avatar`, file),
	deleteCharacter: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/characters/${id}`, { method: 'DELETE' }),

	listLorebooks: () => apiFetch<LorebookItem[]>('/api/lorebooks'),
	createLorebook: (name: string) =>
		apiFetch<LorebookItem>('/api/lorebooks', {
			method: 'POST',
			body: JSON.stringify({ name })
		}),
	patchLorebook: (id: number, name: string) =>
		apiFetch<{ id: number; name: string; updated_at: string }>(`/api/lorebooks/${id}`, {
			method: 'PATCH',
			body: JSON.stringify({ name })
		}),
	deleteLorebook: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/lorebooks/${id}`, { method: 'DELETE' }),

	listLoreEntries: (lorebookId: number) =>
		apiFetch<LoreEntry[]>(`/api/lorebooks/${lorebookId}/entries`),
	createLoreEntry: (
		lorebookId: number,
		data: {
			title: string;
			content: string;
			keys: string[];
			secondary_keys?: string[];
			enabled?: boolean;
			constant?: boolean;
			zone?: 'prefix' | 'tail' | 'search';
			mvu_role?: '' | 'initvar' | 'rule' | 'output_format';
			position?: number;
			source_uid?: number;
			order?: number;
			st_config?: LoreSTConfig | null;
		}
	) =>
		apiFetch<LoreEntry>(`/api/lorebooks/${lorebookId}/entries`, {
			method: 'POST',
			body: JSON.stringify(data)
		}),
	patchLoreEntry: (
		id: number,
		patch: Partial<
			Pick<
				LoreEntry,
				| 'title'
				| 'content'
				| 'keys'
				| 'secondary_keys'
				| 'enabled'
				| 'constant'
				| 'zone'
				| 'position'
				| 'source_uid'
				| 'order'
				| 'mvu_role'
				| 'st_config'
			>
		>
	) =>
		apiFetch<LoreEntry>(`/api/lore-entries/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deleteLoreEntry: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/lore-entries/${id}`, { method: 'DELETE' }),

	listPresets: () => apiFetch<PresetItem[]>('/api/presets'),
	createPreset: (body: { name: string; raw_json?: unknown; entries?: unknown[] }) =>
		apiFetch<PresetItem>('/api/presets', {
			method: 'POST',
			body: JSON.stringify(body)
		}),
	patchPreset: (id: number, body: { name?: string; raw_json?: unknown }) =>
		apiFetch<PresetItem>(`/api/presets/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(body)
		}),
	listPresetEntries: (presetId: number) =>
		apiFetch<PresetEntry[]>(`/api/presets/${presetId}/entries`),
	createPresetEntry: (
		presetId: number,
		data: {
			identifier?: string;
			name: string;
			content: string;
			enabled?: boolean;
			zone: 'before' | 'after';
			original_role?: string;
		}
	) =>
		apiFetch<PresetEntry>(`/api/presets/${presetId}/entries`, {
			method: 'POST',
			body: JSON.stringify(data)
		}),
	patchPresetEntry: (id: number, patch: { name?: string; enabled?: boolean; content?: string }) =>
		apiFetch<PresetEntry>(`/api/preset-entries/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deletePresetEntry: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/preset-entries/${id}`, { method: 'DELETE' }),
	reorderPresetEntries: (
		presetId: number,
		entries: Array<{ id: number; zone: 'before' | 'after' }>
	) =>
		apiFetch<PresetEntry[]>(`/api/presets/${presetId}/order`, {
			method: 'PUT',
			body: JSON.stringify({ entries })
		}),
	deletePreset: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/presets/${id}`, { method: 'DELETE' }),
	resetPreset: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/presets/${id}/reset`, { method: 'POST' }),
	copyPreset: (id: number) => apiFetch<PresetItem>(`/api/presets/${id}/copy`, { method: 'POST' }),

	listRegex: (scope?: string, owner?: number) => {
		const q = new URLSearchParams();
		if (scope) q.set('scope', scope);
		if (owner !== undefined) q.set('owner', String(owner));
		const qs = q.toString();
		return apiFetch<RegexScript[]>(`/api/regex${qs ? `?${qs}` : ''}`);
	},
	createRegex: (data: Omit<RegexScript, 'id'>) =>
		apiFetch<RegexScript>('/api/regex', {
			method: 'POST',
			body: JSON.stringify(data)
		}),
	patchRegex: (id: number, patch: boolean | RegexPatch) =>
		apiFetch<RegexScript>(`/api/regex/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(typeof patch === 'boolean' ? { disabled: patch } : patch)
		}),
	deleteRegex: (id: number) => apiFetch<{ ok: boolean }>(`/api/regex/${id}`, { method: 'DELETE' }),
	replaceRegexScripts: (
		scope: 'global' | 'character' | 'preset',
		ownerId: number,
		scripts: unknown[]
	) => {
		const q = new URLSearchParams();
		q.set('scope', scope);
		q.set('owner_id', String(ownerId));
		return apiFetch<RegexScript[]>(`/api/regex?${q.toString()}`, {
			method: 'PUT',
			body: JSON.stringify(scripts)
		});
	},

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

	listProviders: () => apiFetch<Provider[]>('/api/providers'),
	createProvider: (data: {
		name: string;
		source: ProviderSource;
		base_url?: string;
		config?: ProviderConfig;
		secrets?: ProviderSecretsInput;
	}) => apiFetch<Provider>('/api/providers', { method: 'POST', body: JSON.stringify(data) }),
	patchProvider: (
		id: number,
		patch: {
			name?: string;
			source?: ProviderSource;
			base_url?: string;
			config?: ProviderConfig;
			secrets?: ProviderSecretsInput;
			clear_secrets?: string[];
		}
	) =>
		apiFetch<Provider>(`/api/providers/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deleteProvider: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/providers/${id}`, { method: 'DELETE' }),
	/** Locally cached model list (no upstream request). */
	listProviderModels: (id: number) => apiFetch<ProviderModelItem[]>(`/api/providers/${id}/models`),
	/** Fetch the model list upstream and replace the local cache. */
	refreshProviderModels: (id: number) =>
		apiFetch<ProviderModelItem[]>(`/api/providers/${id}/models/refresh`, { method: 'POST' }),
	/** Set overrides; a null value resets that field to the catalog value. */
	patchProviderModel: (id: number, modelId: string, patch: Partial<ProviderModelOverrides>) =>
		apiFetch<ProviderModelItem>(`/api/providers/${id}/models`, {
			method: 'PATCH',
			body: JSON.stringify({ model_id: modelId, ...patch })
		}),

	listProfiles: () => apiFetch<ModelProfile[]>('/api/profiles'),
	createProfile: (data: {
		name: string;
		provider_id: number;
		model_id: string;
		preset_id: number | null;
		temperature?: number | null;
		top_p?: number | null;
		max_output_tokens?: number | null;
		reasoning_effort?: string;
		max_steps?: number;
		review_enabled?: boolean;
		state_extractor_enabled?: boolean;
	}) => apiFetch<ModelProfile>('/api/profiles', { method: 'POST', body: JSON.stringify(data) }),
	patchProfile: (
		id: number,
		patch: {
			name?: string;
			provider_id?: number;
			model_id?: string;
			preset_id?: number | null;
			temperature?: number | null;
			top_p?: number | null;
			max_output_tokens?: number | null;
			reasoning_effort?: string;
			max_steps?: number;
			review_enabled?: boolean;
			state_extractor_enabled?: boolean;
		}
	) =>
		apiFetch<ModelProfile>(`/api/profiles/${id}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deleteProfile: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/profiles/${id}`, { method: 'DELETE' }),

	getCatalogStatus: () => apiFetch<CatalogStatus>('/api/catalog'),
	refreshCatalog: () =>
		apiFetch<{ ok: boolean; updated_at: string | null; count: number }>('/api/catalog/refresh', {
			method: 'POST'
		}),
	searchCatalogModels: (q: string) =>
		apiFetch<CatalogModel[]>(`/api/catalog/models?q=${encodeURIComponent(q)}`),

	getSettings: () => apiFetch<Settings>('/api/settings'),
	putSettings: (patch: Partial<Settings>) =>
		apiFetch<Settings>('/api/settings', { method: 'PUT', body: JSON.stringify(patch) }),

	listWallpapers: () => apiFetch<WallpaperItem[]>('/api/wallpapers'),
	uploadWallpaper: (file: File) => {
		const fd = new FormData();
		fd.append('file', file);
		return apiFetch<WallpaperItem>('/api/wallpapers', { method: 'POST', body: fd });
	},
	deleteWallpaper: (path: string) =>
		apiFetch<{ ok: boolean; cleared: boolean }>(`/api/wallpapers/${path}`, {
			method: 'DELETE'
		}),

	/** The character as SillyTavern's getContext().characters entry (original card JSON). */
	getSTCharacter: (charId: number) =>
		apiFetch<Record<string, unknown>>(`/api/characters/${charId}/st-character`),
	listCharacterChats: (charId: number) =>
		apiFetch<ChatListItem[]>(`/api/characters/${charId}/chats`),
	createCharacterChat: (
		charId: number,
		data: { persona_id?: number | null; profile_id?: number | null } = {}
	) =>
		apiFetch<ChatDetail>(`/api/characters/${charId}/chats`, {
			method: 'POST',
			body: JSON.stringify(data)
		}),
	getChat: (chatId: number, options?: { includeSwipes?: boolean }) =>
		apiFetch<ChatDetail>(
			`/api/chats/${chatId}${options?.includeSwipes ? '?include_swipes=1' : ''}`
		),
	patchChat: (
		chatId: number,
		patch: { title?: string; persona_id?: number | null; profile_id?: number | null }
	) =>
		apiFetch<{
			id: number;
			title: string;
			persona_id: number | null;
			profile_id: number | null;
			updated_at: string;
		}>(`/api/chats/${chatId}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	deleteChat: (chatId: number) =>
		apiFetch<{ ok: boolean }>(`/api/chats/${chatId}`, { method: 'DELETE' }),
	getChatMemory: (chatId: number) => apiFetch<ChatMemoryResponse>(`/api/chats/${chatId}/memory`),
	getChatContextPreview: (chatId: number, profileId?: number | null) =>
		apiFetch<ContextPreview>(
			`/api/chats/${chatId}/context-preview${
				profileId !== undefined ? `?profile_id=${profileId ?? 0}` : ''
			}`
		),
	getChatUsage: (chatId: number) => apiFetch<ChatUsage>(`/api/chats/${chatId}/usage`),
	getChatLorebooks: (chatId: number) => apiFetch<ChatLorebook[]>(`/api/chats/${chatId}/lorebooks`),
	setChatLorebooks: (chatId: number, ids: number[]) =>
		apiFetch<ChatLorebook[]>(`/api/chats/${chatId}/lorebooks`, {
			method: 'PUT',
			body: JSON.stringify({ ids })
		}),
	copyChatLorebook: (chatId: number, lorebookId: number) =>
		apiFetch<{ id: number; name: string; created_at: string; updated_at: string }>(
			`/api/chats/${chatId}/lorebooks/${lorebookId}/copy`,
			{ method: 'POST' }
		),

	selectMessage: (msgId: number) =>
		apiFetch<ChatDetail>(`/api/messages/${msgId}/select`, { method: 'POST' }),
	branchFromMessage: (msgId: number) =>
		apiFetch<ChatDetail>(`/api/messages/${msgId}/branch`, { method: 'POST' }),
	patchMessage: (msgId: number, content: string) =>
		apiFetch<ChatMessage>(`/api/messages/${msgId}`, {
			method: 'PATCH',
			body: JSON.stringify({ content })
		}),
	patchMessageMeta: (
		msgId: number,
		patch: {
			content?: string;
			is_hidden?: boolean;
			extra?: Record<string, unknown>;
			source?: 'user' | 'script';
		}
	) =>
		apiFetch<ChatMessage>(`/api/messages/${msgId}`, {
			method: 'PATCH',
			body: JSON.stringify(patch)
		}),
	commitMessageMVU: (msgId: number, body: MvuCommitRequest) =>
		apiFetch<MvuCommitResponse>(`/api/messages/${msgId}/mvu-commit`, {
			method: 'POST',
			body: JSON.stringify(body)
		}),
	eraApply: (msgId: number, text: string) =>
		apiFetch<{ data: unknown; issues: Array<{ kind?: string; path?: string; reason?: string }> }>(
			`/api/messages/${msgId}/era-apply`,
			{
				method: 'POST',
				body: JSON.stringify({ text })
			}
		),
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
	getMessageCompatVars: (msgId: number) =>
		apiFetch<Record<string, unknown>>(`/api/messages/${msgId}/compat-vars`),
	putMessageCompatVars: (msgId: number, data: Record<string, unknown>) =>
		apiFetch<Record<string, unknown>>(`/api/messages/${msgId}/compat-vars`, {
			method: 'PUT',
			body: JSON.stringify(data)
		}),

	getVariableRevision: (scope: BackendVariableScope, owner = 0, key = '') =>
		variableRevisions.get(variableRevKey(scope, owner, key)),
	getVariablesWithRevision: (scope: BackendVariableScope, owner = 0, key?: string) =>
		fetchVariablesWithRev(scope, owner, key),
	putVariablesWithRevision: (
		scope: BackendVariableScope,
		owner: number,
		data: Record<string, unknown>,
		key?: string,
		expectedRevision?: number
	) =>
		fetchVariablesWithRev(
			scope,
			owner,
			key,
			{ method: 'PUT', body: JSON.stringify(data) },
			expectedRevision
		),
	getVariables: async (scope: BackendVariableScope, owner = 0, key?: string) =>
		(await fetchVariablesWithRev(scope, owner, key)).data,
	putVariables: async (
		scope: BackendVariableScope,
		owner: number,
		data: Record<string, unknown>,
		key?: string,
		expectedRevision?: number
	) =>
		(
			await fetchVariablesWithRev(
				scope,
				owner,
				key,
				{ method: 'PUT', body: JSON.stringify(data) },
				expectedRevision
			)
		).data,

	appendChatMessage: (
		chatId: number,
		role: 'user' | 'assistant' | 'system',
		content: string,
		compatVars?: Record<string, unknown>,
		options?: {
			is_hidden?: boolean;
			extra?: Record<string, unknown>;
			insert_at?: number;
			insert_before?: number;
			leaf_id?: number;
		}
	) => {
		const payload: Record<string, unknown> = { role, content };
		if (compatVars && Object.keys(compatVars).length > 0) {
			payload.compat_vars = compatVars;
		}
		if (options) {
			if (options.is_hidden !== undefined) payload.is_hidden = options.is_hidden;
			if (options.extra !== undefined) payload.extra = options.extra;
			if (options.insert_at !== undefined) payload.insert_at = options.insert_at;
			if (options.insert_before !== undefined) payload.insert_before = options.insert_before;
			if (options.leaf_id !== undefined) payload.leaf_id = options.leaf_id;
		}
		return apiFetch<ChatMessage>(`/api/chats/${chatId}/messages`, {
			method: 'POST',
			body: JSON.stringify(payload)
		});
	},
	spliceDeleteMessages: (chatId: number, body: SpliceDeleteMessagesRequest) =>
		apiFetch<SpliceDeleteMessagesResponse>(`/api/chats/${chatId}/messages/splice-delete`, {
			method: 'POST',
			body: JSON.stringify(body)
		}),
	rotateChatMessages: (chatId: number, body: RotateMessagesRequest) =>
		apiFetch<RotateMessagesResponse>(`/api/chats/${chatId}/messages/rotate`, {
			method: 'POST',
			body: JSON.stringify(body)
		}),
	getCompatBootstrap: (chatId: number) =>
		apiFetch<CompatBootstrapData>(`/api/chats/${chatId}/compat-bootstrap`),
	renderChatEjs: (chatId: number, req: CompatRenderRequest) =>
		apiFetch<CompatRenderResponse>(`/api/chats/${chatId}/render`, {
			method: 'POST',
			body: JSON.stringify(req)
		}),

	generateCompatText: (
		chatId: number,
		req: {
			mode: 'generate' | 'raw';
			user_input?: string;
			prompts?: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>;
		},
		signal?: AbortSignal
	) =>
		apiFetch<{ text: string }>(`/api/chats/${chatId}/generate`, {
			method: 'POST',
			body: JSON.stringify(req),
			signal
		}),

	generateCompatFull: (
		chatId: number,
		req: CompatGenerateRequest,
		signal?: AbortSignal
	): Promise<CompatGenerateResult> =>
		apiFetch<CompatGenerateResult>(`/api/chats/${chatId}/generate`, {
			method: 'POST',
			body: JSON.stringify({ ...req, stream: false }),
			signal
		}),

	generateCompatStream: async (
		chatId: number,
		req: CompatGenerateRequest,
		callbacks: CompatGenerateSSECallbacks,
		signal?: AbortSignal
	): Promise<CompatGenerateResult> => {
		let fullText = '';
		let fullReasoning = '';
		const toolCalls: CompatGenerateToolCall[] = [];
		let doneResult: CompatGenerateResult | null = null;

		for await (const ev of postSSE(
			`/api/chats/${chatId}/generate`,
			{ ...req, stream: true },
			signal
		)) {
			const payload =
				ev.data && typeof ev.data === 'object' ? (ev.data as Record<string, unknown>) : {};
			switch (ev.event) {
				case 'text': {
					const delta = typeof payload.delta === 'string' ? payload.delta : '';
					fullText += delta;
					callbacks.onText?.(delta, fullText);
					break;
				}
				case 'reasoning': {
					const delta = typeof payload.delta === 'string' ? payload.delta : '';
					fullReasoning += delta;
					callbacks.onReasoning?.(delta, fullReasoning);
					break;
				}
				case 'tool_call': {
					const call: CompatGenerateToolCallEvent = {
						id: typeof payload.id === 'string' ? payload.id : '',
						name: typeof payload.name === 'string' ? payload.name : '',
						arguments: typeof payload.arguments === 'string' ? payload.arguments : ''
					};
					toolCalls.push({
						id: call.id,
						type: 'function',
						function: { name: call.name, arguments: call.arguments }
					});
					callbacks.onToolCall?.(call);
					break;
				}
				case 'done': {
					const result: CompatGenerateResult = {
						text: typeof payload.text === 'string' ? payload.text : fullText
					};
					const reasoning =
						typeof payload.reasoning === 'string' ? payload.reasoning : fullReasoning;
					if (reasoning) result.reasoning = reasoning;
					if (typeof payload.reasoning_signature === 'string') {
						result.reasoning_signature = payload.reasoning_signature;
					}
					if (Array.isArray(payload.tool_calls)) {
						result.tool_calls = payload.tool_calls as CompatGenerateToolCall[];
					} else if (toolCalls.length > 0) {
						result.tool_calls = toolCalls;
					}
					if (typeof payload.finish === 'string') {
						result.finish = payload.finish;
					}
					doneResult = result;
					callbacks.onDone?.(result);
					break;
				}
				case 'error': {
					const code = typeof payload.code === 'string' ? payload.code : 'upstream_error';
					const message =
						typeof payload.message === 'string'
							? payload.message
							: typeof ev.data === 'string'
								? ev.data
								: '生成失败';
					callbacks.onError?.({ code, message });
					throw new ApiError(502, code, message);
				}
			}
		}

		if (doneResult) {
			return doneResult;
		}
		const fallback: CompatGenerateResult = { text: fullText };
		if (fullReasoning) fallback.reasoning = fullReasoning;
		if (toolCalls.length > 0) fallback.tool_calls = toolCalls;
		return fallback;
	},

	getTavernFile: (filename: string): Promise<Response> =>
		fetch(`/api/compat/files?filename=${encodeURIComponent(filename)}`),
	uploadTavernFile: (filename: string, base64: string) =>
		apiFetch<CompatFileUploadResponse>('/api/compat/files', {
			method: 'PUT',
			body: JSON.stringify({ filename, base64 })
		}),
	deleteTavernFile: async (filename: string): Promise<void> => {
		await apiFetch<unknown>(`/api/compat/files?filename=${encodeURIComponent(filename)}`, {
			method: 'DELETE'
		});
	},
	fetchCustomModels: async (apiurl: string, key?: string): Promise<string[]> => {
		const res = await apiFetch<CompatModelsResponse>('/api/compat/models', {
			method: 'POST',
			body: JSON.stringify(key !== undefined ? { apiurl, key } : { apiurl })
		});
		return Array.isArray(res?.models) ? res.models : [];
	},

	listCharacterScripts: (charId: number) =>
		apiFetch<CardScriptFull[]>(`/api/characters/${charId}/scripts`),
	replaceCharacterScripts: (charId: number, scripts: unknown[]) =>
		apiFetch<unknown[]>(`/api/characters/${charId}/scripts`, {
			method: 'PUT',
			body: JSON.stringify(scripts)
		}),

	/** 酒馆助手 scripts carried by a preset (read from its original JSON). */
	listPresetScripts: (presetId: number) =>
		apiFetch<PresetScript[]>(`/api/presets/${presetId}/scripts`),
	replacePresetScripts: (presetId: number, scripts: unknown[]) =>
		apiFetch<unknown[]>(`/api/presets/${presetId}/scripts`, {
			method: 'PUT',
			body: JSON.stringify(scripts)
		}),

	/** The preset as SillyTavern's chatCompletionSettings (prompts + prompt_order). */
	getPresetSTSettings: (presetId: number) =>
		apiFetch<STChatCompletionSettings>(`/api/presets/${presetId}/st-settings`),

	patchCardScript: (id: number, enabled: boolean) =>
		apiFetch<CardScriptSummary>(`/api/card-scripts/${id}`, {
			method: 'PATCH',
			body: JSON.stringify({ enabled })
		}),

	getCharacterStateTemplate: (charId: number) =>
		apiFetch<CharacterStateTemplate>(`/api/characters/${charId}/state-template`),

	putCharacterStateSchema: (charId: number, jsonSchema: unknown) =>
		apiFetch<{
			character_id: number;
			state_template: { field_count: number; tuple_count: number };
		}>(`/api/characters/${charId}/state-schema`, {
			method: 'PUT',
			body: JSON.stringify({ json_schema: jsonSchema })
		}),

	getUserProfile: () => apiFetch<UserProfileResponse>('/api/user-profile'),
	putUserProfile: (content: string) =>
		apiFetch<void>('/api/user-profile', {
			method: 'PUT',
			body: JSON.stringify({ content })
		}),
	deleteUserProfile: () => apiFetch<void>('/api/user-profile', { method: 'DELETE' }),
	runUserProfile: () => apiFetch<void>('/api/user-profile/run', { method: 'POST' }),
	getUserProfileScope: () => apiFetch<UserProfileScopeCard[]>('/api/user-profile/scope'),
	putUserProfileScope: (patch: Partial<ScopePatch>) =>
		apiFetch<void>('/api/user-profile/scope', {
			method: 'PUT',
			body: JSON.stringify(patch)
		}),

	listSkills: () => apiFetch<Skill[]>('/api/skills'),
	getSkill: (id: number) => apiFetch<Skill>(`/api/skills/${id}`),
	installSkillFile: (file: File, opts?: { paths?: string[]; replace?: boolean }) => {
		const fd = new FormData();
		fd.append('file', file);
		for (const p of opts?.paths ?? []) {
			fd.append('paths', p);
		}
		const qs = opts?.replace ? '?replace=true' : '';
		return apiFetch<SkillInstallResult>(`/api/skills${qs}`, { method: 'POST', body: fd });
	},
	installSkillUrl: (url: string, opts?: { paths?: string[]; replace?: boolean }) => {
		const qs = opts?.replace ? '?replace=true' : '';
		return apiFetch<SkillInstallResult>(`/api/skills${qs}`, {
			method: 'POST',
			body: JSON.stringify({ url, paths: opts?.paths })
		});
	},
	installSkillText: (
		body: { name: string; description: string; content: string },
		opts?: { replace?: boolean }
	) => {
		const qs = opts?.replace ? '?replace=true' : '';
		return apiFetch<SkillInstallResult>(`/api/skills${qs}`, {
			method: 'POST',
			body: JSON.stringify(body)
		});
	},
	updateSkill: (id: number, body: { name: string; description: string; content: string }) =>
		apiFetch<Skill>(`/api/skills/${id}`, {
			method: 'PUT',
			body: JSON.stringify(body)
		}),
	deleteSkill: (id: number) =>
		apiFetch<{ ok: boolean }>(`/api/skills/${id}`, { method: 'DELETE' }),
	refreshSkill: (id: number) =>
		apiFetch<Skill>(`/api/skills/${id}/refresh`, { method: 'POST' }),
	getChatSkills: (chatId: number) => apiFetch<Skill[]>(`/api/chats/${chatId}/skills`),
	setChatSkills: (chatId: number, ids: number[]) =>
		apiFetch<Skill[]>(`/api/chats/${chatId}/skills`, {
			method: 'PUT',
			body: JSON.stringify({ ids })
		}),
	stopChatGeneration: (chatId: number) =>
		apiFetch<void>(`/api/chats/${chatId}/stop`, { method: 'POST' })
};
