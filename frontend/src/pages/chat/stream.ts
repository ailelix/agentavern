import { t } from '../../i18n/index.ts';
import { ApiError } from '../../lib/apiError.ts';
import type { ChatMessage, MessageRevision } from '../../lib/types.ts';

export type StreamMode = 'send' | 'regenerate' | 'polish';

export interface SSEEvent {
	event: string;
	data: unknown;
	id?: string;
}

export interface StreamHandlers {
	onDelta: (step: number, text: string) => void;
	onScratch: (step: number, text: string) => void;
	onToolCall: (step: number, name: string, summary: string) => void;
	onToolResult: (step: number, name: string, summary: string) => void;
	onDraftEdit: (oldText: string, newText: string) => void;
	onCompacting?: (chunk: number, total: number) => void;
	onDone: (saved: ChatMessage | undefined) => Promise<void> | void;
	onError: (msg: string, receivedAnyEvent: boolean, status?: number, code?: string) => Promise<void> | void;
	onDisconnect: (receivedAnyEvent: boolean) => Promise<void> | void;
	onAbort: (receivedAnyEvent: boolean) => Promise<void> | void;
}

const KNOWN_TOOLS = new Set([
	'lore_read',
	'lore_search',
	'history_search',
	'history_read',
	'dice_roll',
	'state_get',
	'state_patch',
	'wiki_search',
	'web_search',
	'web_fetch'
]);

const DRAFT_TOOLS = new Set(['read_draft', 'edit_draft', 'commit_draft']);

export function isDraftTool(name: string): boolean {
	return DRAFT_TOOLS.has(name);
}

export function processSummary(
	toolCount: number,
	revisions: readonly MessageRevision[] = []
): string {
	const parts: string[] = [];
	if (toolCount > 0) {
		parts.push(t('chat.toolCallsCount', { count: toolCount }));
	}
	let polishCount = 0;
	let fixCount = 0;
	for (const rev of revisions) {
		if (rev.kind === 'fix') fixCount += 1;
		else polishCount += 1;
	}
	if (polishCount > 0) {
		parts.push(t('chat.revisionPolishCount', { count: polishCount }));
	}
	if (fixCount > 0) {
		parts.push(t('chat.revisionFixCount', { count: fixCount }));
	}
	return parts.length > 0 ? parts.join(' · ') : t('chat.processLabel');
}

export function revisionLines(rev: MessageRevision): {
	title: string;
	fullInstruction: string;
	items: string[];
} {
	const instruction = (rev.instruction ?? '').trim();
	const title =
		rev.kind === 'fix'
			? instruction
				? t('chat.revisionFixTitle', { instruction })
				: t('chat.revisionFixPlain')
			: instruction
				? t('chat.revisionPolishTitle', { instruction })
				: t('chat.revisionPolishPlain');
	const items: string[] = [];
	for (const step of rev.tool_steps ?? []) {
		if (isDraftTool(step.name)) continue;
		items.push(formatToolEventLine(step.name, step.summary));
	}
	if (rev.rewrite) {
		items.push(t('chat.revisionRewrite'));
	} else if (rev.edit_count > 0) {
		items.push(t('chat.revisionEdited', { count: rev.edit_count }));
	}
	return { title, fullInstruction: instruction, items };
}

export function formatToolEventLine(name: string, summary: string): string {
	const label = KNOWN_TOOLS.has(name) ? t(`tool.${name}`) : name || 'tool';
	const trimmed = summary.trim();
	if (!trimmed) return label;
	if (name && (trimmed.startsWith(`${name}：`) || trimmed.startsWith(`${name}:`))) {
		const rest = trimmed.slice(name.length + 1).trim();
		return rest ? `${label}：${rest}` : label;
	}
	if (trimmed === name) return label;
	return `${label}：${trimmed}`;
}

export async function consumeChatSSE(
	source: AsyncIterable<SSEEvent>,
	signal: AbortSignal,
	handlers: StreamHandlers
): Promise<void> {
	let receivedAnyEvent = false;
	let sawDoneOrError = false;
	try {
		for await (const ev of source) {
			receivedAnyEvent = true;
			const data = (ev.data ?? {}) as Record<string, unknown>;
			switch (ev.event) {
				case 'delta': {
					const step = typeof data.step === 'number' ? data.step : 1;
					const txt = typeof data.text === 'string' ? data.text : '';
					handlers.onDelta(step, txt);
					break;
				}
				case 'scratch': {
					const step = typeof data.step === 'number' ? data.step : 1;
					const txt = typeof data.text === 'string' ? data.text : '';
					handlers.onScratch(step, txt);
					break;
				}
				case 'tool_call': {
					const step = typeof data.step === 'number' ? data.step : 1;
					const name = typeof data.name === 'string' ? data.name : '';
					const summary = typeof data.summary === 'string' ? data.summary : '';
					handlers.onToolCall(step, name, summary);
					break;
				}
				case 'tool_result': {
					const step = typeof data.step === 'number' ? data.step : 1;
					const name = typeof data.name === 'string' ? data.name : '';
					const summary = typeof data.summary === 'string' ? data.summary : '';
					handlers.onToolResult(step, name, summary);
					break;
				}
				case 'draft_edit': {
					const oldStr = typeof data.old === 'string' ? data.old : '';
					const newStr = typeof data.new === 'string' ? data.new : '';
					if (oldStr) handlers.onDraftEdit(oldStr, newStr);
					break;
				}
				case 'compacting': {
					const chunk = typeof data.chunk === 'number' && data.chunk > 0 ? data.chunk : 1;
					const total = typeof data.total === 'number' && data.total > 0 ? data.total : 0;
					handlers.onCompacting?.(chunk, total);
					break;
				}
				case 'done': {
					sawDoneOrError = true;
					const saved = data.message as ChatMessage | undefined;
					await handlers.onDone(saved);
					break;
				}
				case 'error': {
					sawDoneOrError = true;
					const msg =
						typeof data.error === 'string' && data.error ? data.error : t('chat.streamError');
					await handlers.onError(msg, receivedAnyEvent);
					break;
				}
			}
		}
		if (!sawDoneOrError) {
			if (signal.aborted) {
				await handlers.onAbort(receivedAnyEvent);
			} else {
				await handlers.onDisconnect(receivedAnyEvent);
			}
		}
	} catch (err) {
		if (err instanceof DOMException && err.name === 'AbortError') {
			await handlers.onAbort(receivedAnyEvent);
		} else if (err instanceof ApiError) {
			await handlers.onError(err.message, receivedAnyEvent, err.status, err.code);
		} else {
			await handlers.onDisconnect(receivedAnyEvent);
		}
	}
}
