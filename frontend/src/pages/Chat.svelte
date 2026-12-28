<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import Icon from '../components/Icon.svelte';
	import Modal from '../components/Modal.svelte';
	import NotFound from './NotFound.svelte';
	import Composer from './chat/Composer.svelte';
	import DraftText from './chat/DraftText.svelte';
	import MessageItem from './chat/MessageItem.svelte';
	import RunDetails from './chat/RunDetails.svelte';
	import ToolMenu from './chat/ToolMenu.svelte';
	import ToolRail, { type ChatToolPanel } from './chat/ToolRail.svelte';
	import ChatSettingsPanel from './chat/panels/ChatSettingsPanel.svelte';
	import LorebookPanel from './chat/panels/LorebookPanel.svelte';
	import SkillsPanel from './chat/panels/SkillsPanel.svelte';
	import MemoryPanel from './chat/panels/MemoryPanel.svelte';
	import ScriptsPanel from './chat/panels/ScriptsPanel.svelte';
	import StatePanel from './chat/panels/StatePanel.svelte';
	import UsagePanel from './chat/panels/UsagePanel.svelte';
	import { activityLabel } from './chat/activity.ts';
	import { DraftEditPlayer, type EditFrame } from './chat/draftEditPlayer.ts';
	import { nextFollowBottom } from './chat/followBottom.ts';
	import {
		consumeChatSSE,
		formatToolEventLine,
		isDraftTool,
		type StreamMode
	} from './chat/stream.ts';
	import { t } from '../i18n/index.ts';
	import { api, ApiError, openGetSSE, postSSE, subscribeJobs } from '../lib/api.ts';
	import { compatReport, type CompatReportSnapshot } from '../lib/compatReport.ts';
	import { backDismiss } from '../lib/backDismiss.ts';
	import { clearChatDraft, getChatDraft, setChatDraft } from '../lib/navMemory.ts';
	import { overlayIn, overlayOut, toolPanelIn, toolPanelOut } from '../lib/motion.ts';
	import {
		captureMvuDataIfLoaded,
		consumeInjectedPromptsIfLoaded,
		emitEraWriteDoneIfLoaded,
		emitIfCompatLoaded,
		emitMvuVariableUpdatesIfLoaded,
		emitStickyHostEventIfLoaded,
		ensureCompatLoaded,
		getLoadedCompat,
		maybeAutoParseMvuMessageIfLoaded,
		refreshCompatIfLoaded,
		setCompatHooks
	} from '../lib/display/compatLoader.ts';
	import type { DisplayPTRender } from '../lib/display/pipeline.ts';
	import type {
		AgentRun,
		ChatDetail,
		ChatListItem,
		ChatLorebook,
		ChatMemoryResponse,
		ChatMessage,
		ChatUsage,
		CompatRenderItem,
		JobInfo,
		LiveInfo,
		LorebookItem,
		MessageStatePayload,
		ModelProfile,
		Persona
	} from '../lib/types.ts';
	import { navigate } from '../router.svelte.ts';
	import { appearance, settingsStore, wallpaperUrl } from '../stores/settings.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	interface Props {
		id: number;
	}

	let { id }: Props = $props();

	let chat = $state<ChatDetail | null>(null);
	let profiles = $state<ModelProfile[]>([]);
	let loading = $state(true);
	let notFound = $state(false);
	let noProfileError = $state(false);

	// Right tool rail & panels
	let activePanel = $state<ChatToolPanel | null>(null);
	let stateData = $state<MessageStatePayload | null>(null);
	let chatVars = $state<Record<string, unknown>>({});
	let charVars = $state<Record<string, unknown>>({});
	let globalVars = $state<Record<string, unknown>>({});
	let memoryData = $state<ChatMemoryResponse | null>(null);
	let usageData = $state<ChatUsage | null>(null);
	let activeJobs = $state<JobInfo[]>([]);
	let personas = $state<Persona[]>([]);
	let allLorebooks = $state<LorebookItem[]>([]);
	let chatLorebooks = $state<ChatLorebook[]>([]);
	let otherChats = $state<ChatListItem[]>([]);
	let unsubJobs: (() => void) | null = null;

	// Compat hidden scripts & log
	let allScriptsCount = $state(0);
	// Hidden-iframe scripts: the character's plus those carried by the chat's preset.
	interface RunnableScript {
		id: string;
		name: string;
		content: string;
		buttons: Array<{ name: string; visible?: boolean }>;
	}
	let activeScripts = $state<RunnableScript[]>([]);
	let scriptsPresetId: number | null = null;
	let compatReady = $state(false);
	let scriptButtons = $state<Array<{ ownerId: string; name: string }>>([]);
	let compatSnap = $state<CompatReportSnapshot>(compatReport.snapshot());
	let unsubCompat: (() => void) | null = null;

	// Scheme 3 batch PT [RENDER] fragments & per-floor refresh versions
	let ptRenderMap = $state<Record<number, DisplayPTRender>>({});
	let ptNoRenderEntriesChatId = $state<number | null>(null);
	let ptRenderEpoch = $state(0);
	let ptFloorVersions = $state<Record<number, number>>({});
	let ptLastBatchKey = '';
	let ptRequestSeq = 0;

	const VISIBILITY_REFRESH_MIN_MS = 10_000;
	let lastVisibilityRefreshAt = 0;
	let visibilityRefreshTimer: ReturnType<typeof setTimeout> | null = null;

	// Editing / prompts / runs / delete confirmation
	let editingMsgId = $state<number | null>(null);
	let savingEdit = $state(false);
	let promptMsgId = $state<number | null>(null);
	let promptMode = $state<'polish' | 'fix'>('polish');
	let runsMsg = $state<ChatMessage | null>(null);
	let runsData = $state<AgentRun[] | 'loading'>('loading');
	let deleteTarget = $state<ChatMessage | null>(null);

	// Composer & streaming
	let inputText = $state('');
	let generating = $state(false);
	let resuming = $state(false);
	let abortCtrl: AbortController | null = null;
	let destroyed = false;
	let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
	let wakeReconnect: ((reason: 'retry' | 'abort') => void) | null = null;
	const RECONNECT_BACKOFF_MS = [1000, 2000, 4000, 8000, 10000];
	let streamMode = $state<StreamMode | null>(null);
	let polishTargetId = $state<number | null>(null);
	let lastRetryAction = $state<(() => void) | null>(null);

	let stepTexts = $state<Record<number, string>>({});
	let stepOrder = $state<number[]>([]);
	let streamScratches = $state<string[]>([]);
	let streamTools = $state<string[]>([]);
	let activityTool = $state<string | null>(null);
	let compactingChunk = $state<number | null>(null);
	let completedToolSteps = $state(0);
	let streamError = $state('');
	let polishDraftText = $state('');
	// Assistant message being regenerated in place (new swipe); its container shows the progress.
	let regenInPlaceId = $state<number | null>(null);
	let liveOpen = $state(true);
	let editFrame = $state<EditFrame | null>(null);

	let messagesEl: HTMLElement | undefined = $state();
	let workspaceEl: HTMLElement | undefined = $state();
	let messagesInnerEl: HTMLElement | undefined = $state();
	/**
	 * Pin the view to the newest content while it grows (card iframes settling, streamed text)
	 * only while the user is at the bottom; scrolling up releases it. See nextFollowBottom.
	 */
	let followBottom = false;
	let lastScrollTop = 0;
	let composerWrapEl: HTMLElement | undefined = $state();
	let menuAnchorEl: HTMLElement | undefined = $state();
	let toolMenuOpen = $state(false);
	let sheetDragOffset = $state(0);
	let sheetPointerId = $state<number | null>(null);
	let sheetStartY = 0;

	let activeProfile = $derived.by(() => {
		if (!chat) return null;
		const targetId = chat.profile_id ?? settingsStore.data.default_profile_id;
		if (!targetId) return null;
		return profiles.find((p) => p.id === targetId) ?? null;
	});

	let maxSteps = $derived(activeProfile?.max_steps ?? 16);
	let noProfile = $derived(profiles.length === 0 || noProfileError);
	let lastMessage = $derived(
		chat && chat.messages.length > 0 ? chat.messages[chat.messages.length - 1] : null
	);
	let effectiveRenderDepth = $derived(
		settingsStore.data.render_depth || chat?.display?.render_depth || 5
	);
	// The last turn was stopped or failed before a reply: an empty send answers that user message.
	let endsOnUnansweredUser = $derived(lastMessage?.role === 'user' && lastMessage.id > 0);
	let streamText = $derived(stepOrder.map((s) => stepTexts[s] ?? '').join(''));
	let chatWidthStyle = $derived(
		appearance.chatWidth > 0 ? `max-width:${appearance.chatWidth}px` : ''
	);
	let chatShellStyle = $derived(`--msg-alpha:${appearance.messageOpacity / 100};`);

	// Don't leave the state panel open on a chat that has no state (e.g. after switching chats).
	$effect(() => {
		if (activePanel === 'state' && chat && !chat.has_state) activePanel = null;
	});

	// On phones the tool menu and panels cover the chat, so back closes them instead of leaving the page.
	let overlayOpen = $derived(toolMenuOpen || activePanel !== null);
	$effect(() => {
		if (!overlayOpen || !window.matchMedia('(max-width: 767px)').matches) return;
		return backDismiss?.open(() => {
			toolMenuOpen = false;
			activePanel = null;
		});
	});

	let showScriptsTool = $derived(
		Boolean(
			allScriptsCount > 0 ||
			scriptButtons.length > 0 ||
			chat?.display?.footer_widget ||
			compatSnap.unimplemented.length > 0 ||
			compatSnap.errors.length > 0 ||
			compatSnap.writeFailures.length > 0 ||
			chat?.messages.some((m) => /```html|<html|<iframe/i.test(m.content))
		)
	);

	function panelTitle(panel: ChatToolPanel): string {
		switch (panel) {
			case 'state':
				return t('panel.stateTitle');
			case 'memory':
				return t('panel.memoryTitle');
			case 'lorebook':
				return t('chat.toolLorebook');
			case 'skills':
				return t('chat.toolSkills');
			case 'usage':
				return t('panel.usageTitle');
			case 'settings':
				return t('chat.toolSettings');
			case 'scripts':
				return t('chat.toolScripts');
		}
	}

	function syncScriptButtons() {
		const groups = getLoadedCompat()?.getAllScriptButtons?.() ?? [];
		const flat: Array<{ ownerId: string; name: string }> = [];
		for (const g of groups) {
			for (const b of g.buttons ?? []) {
				if (b.visible !== false && b.name) {
					flat.push({ ownerId: g.scriptId, name: b.name });
				}
			}
		}
		scriptButtons = flat;
	}

	async function refreshSidePanels(targetChat: ChatDetail | null) {
		if (!targetChat) return;
		const leafId = targetChat.current_leaf_id;
		const [memRes, stRes, cvRes, chvRes, gvRes, usageRes] = await Promise.allSettled([
			api.getChatMemory(targetChat.id),
			leafId ? api.getMessageState(leafId) : Promise.resolve(null),
			api.getVariables('chat', targetChat.id),
			api.getVariables('character', targetChat.character_id),
			api.getVariables('global', 0),
			api.getChatUsage(targetChat.id)
		]);
		if (memRes.status === 'fulfilled') memoryData = memRes.value;
		if (stRes.status === 'fulfilled') stateData = stRes.value;
		if (cvRes.status === 'fulfilled') chatVars = cvRes.value;
		if (chvRes.status === 'fulfilled') charVars = chvRes.value;
		if (gvRes.status === 'fulfilled') globalVars = gvRes.value;
		if (usageRes.status === 'fulfilled') usageData = usageRes.value;
	}

	async function refreshSettingsPanelData(targetChat: ChatDetail) {
		const [ps, allBooks, boundBooks, peers] = await Promise.allSettled([
			api.listPersonas(),
			api.listLorebooks(),
			api.getChatLorebooks(targetChat.id),
			api.listCharacterChats(targetChat.character_id)
		]);
		if (ps.status === 'fulfilled') personas = ps.value;
		if (allBooks.status === 'fulfilled') allLorebooks = allBooks.value;
		if (boundBooks.status === 'fulfilled') chatLorebooks = boundBooks.value;
		if (peers.status === 'fulfilled') otherChats = peers.value;
	}

	function isMvuPendingMessage(msg: ChatMessage | null | undefined): msg is ChatMessage {
		if (!msg || msg.role !== 'assistant') return false;
		const mvu = (msg.extra as { mvu?: { status?: unknown } } | undefined)?.mvu;
		return mvu?.status === 'pending';
	}

	function hashMessageContent(text: string): string {
		let h1 = 0x811c9dc5;
		let h2 = 0x01000193;
		for (let i = 0; i < text.length; i++) {
			const c = text.charCodeAt(i);
			h1 ^= c;
			h1 = Math.imul(h1, 0x01000193);
			h2 ^= c + i;
			h2 = Math.imul(h2, 0x85ebca6b);
		}
		return `${text.length}:${(h1 >>> 0).toString(16).padStart(8, '0')}${(h2 >>> 0).toString(16).padStart(8, '0')}`;
	}

	function invalidatePtRender() {
		ptNoRenderEntriesChatId = null;
		ptLastBatchKey = '';
		ptRenderEpoch += 1;
	}

	async function fetchBatchPtRender(
		targetChat: ChatDetail,
		items: CompatRenderItem[],
		options?: { merge?: boolean; refreshWorldInfo?: boolean }
	) {
		if (items.length === 0) return;
		if (!options?.merge && ptNoRenderEntriesChatId === targetChat.id) return;
		const seq = options?.merge ? ptRequestSeq : ++ptRequestSeq;
		try {
			const res = await api.renderChatEjs(targetChat.id, {
				...(targetChat.current_leaf_id ? { leaf_id: targetChat.current_leaf_id } : {}),
				items,
				...(options?.refreshWorldInfo ? { refresh_world_info: true } : {})
			});
			if (chat?.id !== targetChat.id) return;
			if (!options?.merge && seq !== ptRequestSeq) return;
			const results = Array.isArray(res?.results) ? res.results : [];
			const hasAnyHit = results.some(
				(r) => Boolean(r.before || r.after || r.message_formatting || r.is_iframe || r.error)
			);
			if (res?.has_render_entries === false) {
				if (!options?.merge) {
					ptNoRenderEntriesChatId = targetChat.id;
					ptRenderMap = {};
				}
				return;
			}
			if (res?.has_render_entries === true || hasAnyHit) {
				ptNoRenderEntriesChatId = null;
			}
			const next: Record<number, DisplayPTRender> = options?.merge ? { ...ptRenderMap } : {};
			for (const r of results) {
				next[r.message_id] = {
					before: r.before ?? '',
					after: r.after ?? '',
					messageFormatting: Boolean(r.message_formatting),
					isIframe: Boolean(r.is_iframe)
				};
			}
			ptRenderMap = next;
		} catch {
			// Keep existing rendered output if batch PT render fails.
		}
	}

	function cancelReconnectWait() {
		if (reconnectTimer) {
			clearTimeout(reconnectTimer);
			reconnectTimer = null;
		}
		const wake = wakeReconnect;
		wakeReconnect = null;
		if (wake) wake('abort');
	}

	function triggerReconnectNow() {
		if (reconnectTimer) {
			clearTimeout(reconnectTimer);
			reconnectTimer = null;
		}
		const wake = wakeReconnect;
		wakeReconnect = null;
		if (wake) wake('retry');
	}

	function waitForReconnect(delayMs: number, signal: AbortSignal): Promise<'retry' | 'abort'> {
		if (signal.aborted) return Promise.resolve('abort');
		return new Promise((resolve) => {
			const onAbort = () => {
				cancelReconnectWait();
			};
			const finish = (reason: 'retry' | 'abort') => {
				signal.removeEventListener('abort', onAbort);
				if (reconnectTimer) {
					clearTimeout(reconnectTimer);
					reconnectTimer = null;
				}
				if (wakeReconnect === finish) {
					wakeReconnect = null;
				}
				resolve(reason);
			};
			wakeReconnect = finish;
			signal.addEventListener('abort', onAbort, { once: true });
			if (typeof document === 'undefined' || document.visibilityState === 'visible') {
				reconnectTimer = setTimeout(() => finish('retry'), delayMs);
			}
		});
	}

	function handleOnline() {
		if (resuming && generating) {
			triggerReconnectNow();
		}
	}

	function handleVisibilityChange() {
		if (typeof document === 'undefined' || document.visibilityState !== 'visible') return;
		if (resuming && generating) {
			triggerReconnectNow();
			return;
		}
		if (!chat || generating || !getLoadedCompat()) return;
		const now = Date.now();
		if (now - lastVisibilityRefreshAt < VISIBILITY_REFRESH_MIN_MS) return;
		if (visibilityRefreshTimer) clearTimeout(visibilityRefreshTimer);
		visibilityRefreshTimer = setTimeout(() => {
			visibilityRefreshTimer = null;
			if (document.visibilityState !== 'visible' || !chat || generating) return;
			const compat = getLoadedCompat() as {
				cache?: { refreshBootstrap?: () => Promise<void> };
			} | null;
			if (!compat) return;
			lastVisibilityRefreshAt = Date.now();
			if (typeof compat.cache?.refreshBootstrap === 'function') {
				void compat.cache.refreshBootstrap();
			} else {
				void refreshCompatIfLoaded(chat.id);
			}
		}, 300);
	}

	function configureCompatHooks() {
		setCompatHooks({
			onToast: (level: string, msg: string) => {
				const mapped =
					level === 'error'
						? 'error'
						: level === 'warning' || level === 'warn'
							? 'warn'
							: level === 'success'
								? 'ok'
								: 'info';
				toast(mapped, msg);
			},
			onRefreshChat: async () => {
				if (!chat) return;
				const fresh = await api.getChat(chat.id);
				chat = fresh;
				await refreshSidePanels(fresh);
			},
			onRefreshOneMessage: async (messageId: number) => {
				if (!chat) return;
				const target = chat.messages.find((m) => m.floor === messageId);
				if (!target) {
					const fresh = await api.getChat(chat.id);
					chat = fresh;
					return;
				}
				ptFloorVersions = {
					...ptFloorVersions,
					[messageId]: (ptFloorVersions[messageId] ?? 0) + 1
				};
				if (!generating && target.id > 0 && ptNoRenderEntriesChatId !== chat.id) {
					await fetchBatchPtRender(
						chat,
						[{ message_id: target.id, content_hash: hashMessageContent(target.content) }],
						{ merge: true }
					);
				}
			},
			onTriggerTurn: async () => {
				handleRegenerate();
			},
			onGenerate: async (type: CompatMessageRenderType) => {
				if (!chat) throw new Error(t('chat.streamError'));
				if (noProfile) throw new Error(t('chat.noProfileBanner'));
				if (generating) throw new Error(t('chat.generationBusy'));
				// Pick up messages the script just added (e.g. its createChatMessages user turn).
				chat = await api.getChat(chat.id);
				const last = chat.messages[chat.messages.length - 1];
				if (type === 'normal' && last?.role !== 'user') {
					throw new Error(t('chat.generateNeedsUserLast'));
				}
				const chatId = chat.id;
				const run = () =>
					runSSEStream(
						'regenerate',
						`/api/chats/${chatId}/regenerate`,
						undefined,
						undefined,
						undefined,
						type
					);
				lastRetryAction = () => void run();
				const failure = await run();
				if (failure) throw new Error(failure);
			},
			onStopGeneration: () => {
				if (!chat || (!generating && !abortCtrl)) return false;
				void api.stopChatGeneration(chat.id).catch(() => {});
				editPlayer.clear();
				cancelReconnectWait();
				abortCtrl?.abort();
				return true;
			},
			onSetInput: (text: string) => {
				inputText = text;
				if (chat) setChatDraft(chat.id, text);
			},
			onNewChat: async () => {
				if (!chat) return;
				const created = await api.createCharacterChat(chat.character_id, {
					persona_id: chat.persona_id,
					profile_id: chat.profile_id
				});
				navigate(`/chats/${created.id}`);
			},
			onScriptButtonsChange: () => {
				syncScriptButtons();
			},
			onVariablesChanged: (scope: string, data: Record<string, unknown>) => {
				if (scope === 'chat') chatVars = data;
				else if (scope === 'character') charVars = data;
				else if (scope === 'global') globalVars = data;
				if (scope === 'chat' || scope === 'character' || scope === 'global') {
					ptNoRenderEntriesChatId = null;
					ptRenderEpoch += 1;
				}
			},
			onStateChanged: (floor: number, statData: Record<string, unknown>) => {
				if (!chat || chat.messages.length === 0) return;
				const leafFloor = chat.messages[chat.messages.length - 1]?.floor;
				if (floor === leafFloor) {
					stateData = stateData
						? { ...stateData, data: statData }
						: { view: '', data: statData, schema: null };
				}
			},
			onLorebooksChange: (next: ChatLorebook[]) => {
				chatLorebooks = next;
				invalidatePtRender();
			}
		});
	}

	function stableScriptIdOf(sc: RunnableScript): string {
		return sc.id.startsWith('script-') ? sc.id : `script-${sc.id}`;
	}

	function buildHiddenScriptSrcdoc(sc: RunnableScript): string {
		const endScript = '</scr' + 'ipt>';
		const stableScriptId = stableScriptIdOf(sc);
		const iframeId = stableScriptId;
		const safeContent = (sc.content ?? '').replace(/<\/script/gi, '<\\/scr' + 'ipt');
		const safeIframeId = JSON.stringify(iframeId).replace(/</g, '\\u003c');
		const safeScriptId = JSON.stringify(stableScriptId).replace(/</g, '\\u003c');
		const safeScriptName = JSON.stringify(sc.name || stableScriptId).replace(/</g, '\\u003c');
		const safeButtons = JSON.stringify(sc.buttons ?? []).replace(/</g, '\\u003c');
		return [
			'<!doctype html><html><head><meta charset="utf-8">',
			'<script>',
			`window.__AT_IFRAME_ID__=${safeIframeId};`,
			`window.__AT_SCRIPT_ID__=${safeScriptId};`,
			`window.__AT_SCRIPT_NAME__=${safeScriptName};`,
			`window.__AT_SCRIPT_BUTTONS__=${safeButtons};`,
			'window.addEventListener("error",function(e){try{window.parent&&window.parent.AgenTavernCompat&&window.parent.AgenTavernCompat.reportIframeError({iframeId:window.__AT_IFRAME_ID__,message:e.message||"Script error",stack:e.error&&e.error.stack});}catch(_){}});',
			'window.addEventListener("unhandledrejection",function(e){try{var r=e.reason;window.parent&&window.parent.AgenTavernCompat&&window.parent.AgenTavernCompat.reportIframeError({iframeId:window.__AT_IFRAME_ID__,message:(r&&r.message)||String(r||"Unhandled rejection"),stack:r&&r.stack});}catch(_){}});',
			endScript,
			`<script src="/compat/vendor/jquery.min.js">${endScript}`,
			`<script src="/compat/vendor/lodash.min.js">${endScript}`,
			`<script src="/compat/vendor/toastr.min.js">${endScript}`,
			`<script src="/compat/vendor/yaml.min.js">${endScript}`,
			`<script src="/compat/vendor/zod.min.js">${endScript}`,
			`<script src="/compat/vendor/vue.runtime.global.prod.js">${endScript}`,
			`<script src="/compat/vendor/vue-router.global.prod.js">${endScript}`,
			`<script src="/compat/predefine.js">${endScript}`,
			'</head><body>',
			`<script type="module">${safeContent}${endScript}`,
			'</body></html>'
		].join('');
	}

	async function scrollToBottom() {
		followBottom = true;
		await tick();
		if (messagesEl) {
			messagesEl.scrollTop = messagesEl.scrollHeight;
		}
	}

	function handleMessagesScroll() {
		if (!messagesEl) return;
		followBottom = nextFollowBottom(followBottom, lastScrollTop, messagesEl);
		lastScrollTop = messagesEl.scrollTop;
	}

	type CompatMessageRenderType = 'normal' | 'swipe' | 'regenerate';

	async function emitMessagesRendered(
		messages: ChatMessage[],
		type: CompatMessageRenderType = 'normal'
	): Promise<void> {
		if (!getLoadedCompat()) return;
		await tick();
		for (const message of messages) {
			if (message.role === 'user') {
				await emitIfCompatLoaded('user_message_rendered', message.floor);
			} else if (message.role === 'assistant') {
				await emitIfCompatLoaded('character_message_rendered', message.floor, type);
			}
		}
	}

	let pendingScriptLoads = new Map<string, () => void>();

	function resetScriptLoadWaiters() {
		for (const resolve of pendingScriptLoads.values()) resolve();
		pendingScriptLoads.clear();
	}

	function markScriptLoaded(scriptId: string) {
		const resolve = pendingScriptLoads.get(scriptId);
		if (resolve) {
			pendingScriptLoads.delete(scriptId);
			resolve();
		}
	}

	function waitForActiveScriptsLoaded(scripts: RunnableScript[], timeoutMs = 1500): Promise<void> {
		if (scripts.length === 0) return Promise.resolve();
		const waiters = scripts.map(
			(sc) =>
				new Promise<void>((resolve) => {
					pendingScriptLoads.set(sc.id, resolve);
				})
		);
		return new Promise<void>((resolve) => {
			let settled = false;
			const finish = () => {
				if (settled) return;
				settled = true;
				clearTimeout(timer);
				for (const sc of scripts) {
					pendingScriptLoads.delete(sc.id);
				}
				resolve();
			};
			const timer = setTimeout(finish, timeoutMs);
			void Promise.all(waiters).then(finish);
		});
	}

	function finishGenerationInjectsIfLoaded() {
		const fn = getLoadedCompat()?.finishGenerationInjects;
		if (typeof fn === 'function') fn();
	}

	function cleanupScripts() {
		resetScriptLoadWaiters();
		const compat = getLoadedCompat();
		if (compat?.unregisterIframe) {
			for (const sc of activeScripts) {
				compat.unregisterIframe(stableScriptIdOf(sc));
			}
		}
	}

	function presetIdOf(target: ChatDetail): number | null {
		const profileId = target.profile_id ?? settingsStore.data.default_profile_id;
		return profiles.find((p) => p.id === profileId)?.preset_id ?? null;
	}

	/** (Re)loads the hidden scripts for the chat's character and its current preset. */
	async function loadScripts(target: ChatDetail) {
		cleanupScripts();
		compatReady = false;
		const presetId = presetIdOf(target);
		scriptsPresetId = presetId;
		const [charRes, presetRes] = await Promise.allSettled([
			api.listCharacterScripts(target.character_id),
			presetId ? api.listPresetScripts(presetId) : Promise.resolve([])
		]);
		const charScripts = charRes.status === 'fulfilled' ? charRes.value : [];
		const presetScripts = presetRes.status === 'fulfilled' ? presetRes.value : [];
		allScriptsCount = charScripts.length + presetScripts.length;
		const runnable: RunnableScript[] = [
			...charScripts
				.filter(
					(sc) =>
						sc.enabled &&
						!sc.is_mvu_bundle &&
						!sc.is_mvu_zod &&
						!sc.is_era_bundle &&
						sc.content.trim()
				)
				.map((sc) => ({
					id: String(sc.id),
					name: sc.name,
					content: sc.content,
					buttons: sc.buttons
				})),
			...presetScripts
				.filter((sc) => sc.enabled && sc.content.trim())
				.map((sc) => ({ id: sc.key, name: sc.name, content: sc.content, buttons: sc.buttons }))
		];
		activeScripts = runnable;
		if (runnable.length > 0 || charScripts.some((sc) => sc.is_era_bundle) || getLoadedCompat()) {
			const compat = await ensureCompatLoaded(target.id);
			await Promise.all([
				compat.setActivePreset?.(presetId),
				compat.preloadScriptVars?.(runnable.map(stableScriptIdOf))
			]);
			compatReady = true;
			syncScriptButtons();
		}
	}

	async function loadChat(targetChatId: number) {
		cancelReconnectWait();
		if (abortCtrl) {
			abortCtrl.abort();
			abortCtrl = null;
		}
		generating = false;
		resuming = false;
		streamMode = null;
		polishTargetId = null;
		cleanupScripts();
		if (unsubJobs) {
			unsubJobs();
			unsubJobs = null;
		}
		loading = true;
		notFound = false;
		noProfileError = false;
		compatReady = false;
		allScriptsCount = 0;
		activeScripts = [];
		scriptButtons = [];
		editingMsgId = null;
		promptMsgId = null;
		runsMsg = null;
		regenInPlaceId = null;
		streamError = '';
		activeJobs = [];
		usageData = null;
		ptRenderMap = {};
		ptNoRenderEntriesChatId = null;
		ptFloorVersions = {};
		ptLastBatchKey = '';
		ptRequestSeq += 1;
		inputText = getChatDraft(targetChatId);
		compatReport.reset();
		configureCompatHooks();

		try {
			const [detail, profList] = await Promise.all([api.getChat(targetChatId), api.listProfiles()]);
			chat = detail;
			profiles = profList;
			void refreshSidePanels(detail);
			void refreshSettingsPanelData(detail);

			unsubJobs = subscribeJobs(targetChatId, (jobs) => {
				const prevCount = activeJobs.length;
				activeJobs = jobs;
				if (prevCount > 0 && jobs.length === 0 && chat) {
					void refreshSidePanels(chat);
				}
			});

			await loadScripts(detail);
			if (chat?.id !== targetChatId) return;
			const lastMsgOnLoad =
				detail.messages.length > 0 ? detail.messages[detail.messages.length - 1] : null;
			if (!getLoadedCompat() && isMvuPendingMessage(lastMsgOnLoad)) {
				await ensureCompatLoaded(targetChatId);
				if (chat?.id !== targetChatId) return;
				compatReady = true;
			}
			if (getLoadedCompat()) {
				await emitStickyHostEventIfLoaded('app_initialized');
				await emitStickyHostEventIfLoaded('app_ready');
			}
			const scriptsLoaded =
				compatReady && activeScripts.length > 0
					? waitForActiveScriptsLoaded([...activeScripts], 1500)
					: Promise.resolve();
			loading = false;
			await scrollToBottom();
			await scriptsLoaded;
			if (chat?.id !== targetChatId) return;
			await emitIfCompatLoaded('chat_id_changed', String(detail.id));
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				notFound = true;
			} else {
				toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
			}
		} finally {
			loading = false;
		}
		if (chat?.id === targetChatId && !notFound) {
			const latestMsg = chat.messages.length > 0 ? chat.messages[chat.messages.length - 1] : null;
			if (isMvuPendingMessage(latestMsg)) {
				await maybeAutoParseMvuMessageIfLoaded(latestMsg.floor);
			}
			if (chat?.id === targetChatId) {
				await emitMessagesRendered(chat.messages);
			}
			if (chat?.id === targetChatId && !destroyed && !generating && chat.live && !chat.live.done) {
				resumeLiveFromDetail(chat, chat.live);
			}
		}
	}

	onMount(() => {
		unsubCompat = compatReport.subscribe((s) => {
			compatSnap = s;
		});
		document.addEventListener('visibilitychange', handleVisibilityChange);
		window.addEventListener('online', handleOnline);
	});

	// Only `id` may be a dependency: loadChat reads and resets a lot of component state
	// synchronously, and tracking any of it re-runs the effect forever (chat re-entry hang).
	$effect(() => {
		const target = id;
		untrack(() => void loadChat(target));
	});

	// --composer-h: room the floating composer takes at the bottom (its height + 12px offset + 12px gap).
	// --scrollbar-w: the message list's scrollbar, so the composer centres on the same axis as the messages.
	$effect(() => {
		const wrap = composerWrapEl;
		const list = messagesEl;
		const workspace = workspaceEl;
		if (!wrap || !list || !workspace) return;
		const observer = new ResizeObserver(() => {
			workspace.style.setProperty('--composer-h', `${wrap.offsetHeight + 24}px`);
			workspace.style.setProperty('--scrollbar-w', `${list.offsetWidth - list.clientWidth}px`);
		});
		observer.observe(wrap);
		observer.observe(list);
		return () => {
			observer.disconnect();
			workspace.style.removeProperty('--composer-h');
			workspace.style.removeProperty('--scrollbar-w');
		};
	});

	$effect(() => {
		const inner = messagesInnerEl;
		if (!inner) return;
		const observer = new ResizeObserver(() => {
			if (followBottom && messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
		});
		observer.observe(inner);
		return () => observer.disconnect();
	});

	// Batch PT [RENDER] fetch for recent floors within renderDepth (Scheme 3).
	$effect(() => {
		const currentChat = chat;
		const isGen = generating;
		const depthLimit = effectiveRenderDepth;
		const epoch = ptRenderEpoch;
		const noRenderChatId = ptNoRenderEntriesChatId;
		if (!currentChat || isGen || loading || notFound) return;
		if (noRenderChatId === currentChat.id) return;

		const msgs = currentChat.messages;
		const items: CompatRenderItem[] = [];
		const parts: string[] = [];
		for (let i = 0; i < msgs.length; i++) {
			const m = msgs[i];
			const depth = msgs.length - 1 - i;
			if (m.id > 0 && depth < depthLimit) {
				const contentHash = hashMessageContent(m.content);
				items.push({ message_id: m.id, content_hash: contentHash });
				parts.push(`${m.id}:${contentHash}`);
			}
		}
		if (items.length === 0) return;
		const batchKey = `${currentChat.id}|${currentChat.current_leaf_id ?? 0}|${depthLimit}|${epoch}|${parts.join(',')}`;
		if (batchKey === ptLastBatchKey) return;

		const timer = setTimeout(() => {
			ptLastBatchKey = batchKey;
			untrack(() => {
				void fetchBatchPtRender(currentChat, items);
			});
		}, 80);
		return () => clearTimeout(timer);
	});

	onDestroy(() => {
		destroyed = true;
		document.removeEventListener('visibilitychange', handleVisibilityChange);
		window.removeEventListener('online', handleOnline);
		cancelReconnectWait();
		if (visibilityRefreshTimer) {
			clearTimeout(visibilityRefreshTimer);
			visibilityRefreshTimer = null;
		}
		if (unsubCompat) unsubCompat();
		if (unsubJobs) unsubJobs();
		if (abortCtrl) abortCtrl.abort();
		editPlayer.clear();
		cleanupScripts();
		// Top-level scripts (e.g. a preset's floating console) only belong on the chat page.
		getLoadedCompat()?.setHooks?.({});
		void getLoadedCompat()?.setActivePreset?.(null);
	});

	function togglePanel(panel: ChatToolPanel) {
		if (activePanel === panel) {
			activePanel = null;
			return;
		}
		if (activePanel === null) sheetDragOffset = 0;
		activePanel = panel;
		if (chat) {
			if (panel === 'state' || panel === 'memory' || panel === 'usage') {
				void refreshSidePanels(chat);
			} else if (panel === 'settings' || panel === 'lorebook') {
				void refreshSettingsPanelData(chat);
			}
		}
	}

	function handleToolPick(panel: ChatToolPanel) {
		if (panel !== activePanel) togglePanel(panel);
		toolMenuOpen = false;
	}

	function startSheetDrag(e: PointerEvent) {
		if (e.pointerType === 'mouse' && e.button !== 0) return;
		sheetPointerId = e.pointerId;
		sheetStartY = e.clientY;
		sheetDragOffset = 0;
		(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
	}

	function moveSheetDrag(e: PointerEvent) {
		if (sheetPointerId !== e.pointerId) return;
		sheetDragOffset = Math.max(0, e.clientY - sheetStartY);
	}

	function endSheetDrag(e: PointerEvent) {
		if (sheetPointerId !== e.pointerId) return;
		if (sheetDragOffset > 80) activePanel = null;
		else sheetDragOffset = 0;
		sheetPointerId = null;
	}

	function cancelSheetDrag() {
		sheetPointerId = null;
		sheetDragOffset = 0;
	}

	function resetStreamState() {
		editPlayer.clear();
		stepTexts = {};
		stepOrder = [];
		streamScratches = [];
		streamTools = [];
		activityTool = null;
		compactingChunk = null;
		completedToolSteps = 0;
		streamError = '';
		polishDraftText = '';
		liveOpen = true;
	}

	function applyDraftEdit(oldText: string, newText: string) {
		if (streamMode === 'polish') {
			if (oldText && polishDraftText.includes(oldText)) {
				polishDraftText = polishDraftText.replace(oldText, newText);
			}
		} else {
			for (let i = stepOrder.length - 1; i >= 0; i--) {
				const st = stepOrder[i];
				if ((stepTexts[st] ?? '').includes(oldText)) {
					stepTexts = { ...stepTexts, [st]: stepTexts[st].replace(oldText, newText) };
					break;
				}
			}
		}
	}

	function polishDisplayText(originalContent: string): string {
		const trimmed = streamText.trim();
		if (trimmed && trimmed.length >= 0.3 * originalContent.length) {
			return streamText;
		}
		return polishDraftText;
	}

	const editPlayer = new DraftEditPlayer({
		getText: () =>
			streamMode === 'polish'
				? polishDisplayText(
						chat?.messages.find((m) => m.id === polishTargetId)?.content ?? polishDraftText
					)
				: streamText,
		apply: applyDraftEdit,
		onframe: (frame) => {
			editFrame = frame;
		}
	});

	function resumeLiveFromDetail(detail: ChatDetail, live: LiveInfo) {
		if (destroyed || chat?.id !== detail.id || generating) return;
		const targetPolish =
			live.kind === 'polish'
				? detail.messages.find((m) => m.id === live.target_message_id)
				: undefined;
		void runSSEStream(
			live.kind,
			`/api/chats/${detail.id}/live`,
			undefined,
			undefined,
			targetPolish,
			undefined,
			true
		);
	}

	async function runSSEStream(
		mode: StreamMode,
		endpoint: string,
		body: unknown,
		optimisticUserText?: string,
		targetMsgForPolish?: ChatMessage,
		requestedCompatType?: CompatMessageRenderType,
		resumeLive = false
	): Promise<string | null> {
		if (!chat || generating) return t('chat.generationBusy');
		let failure: string | null = null;
		const chatId = chat.id;
		const prevMessages = chat.messages;
		const previousLastMessage = prevMessages[prevMessages.length - 1];
		let prevLastAssistantId: number | null = null;
		for (let i = prevMessages.length - 1; i >= 0; i--) {
			if (prevMessages[i].role === 'assistant' && prevMessages[i].id > 0) {
				prevLastAssistantId = prevMessages[i].id;
				break;
			}
		}
		const optimisticUserFloor = optimisticUserText !== undefined ? prevMessages.length : null;
		// MVU reports one update per AI floor; "before" is the state the turn started from.
		const mvuBaseFloor = targetMsgForPolish?.floor ?? prevMessages.length - 1;
		const turnStartMvu = mvuBaseFloor >= 0 ? captureMvuDataIfLoaded([mvuBaseFloor]) : null;
		const generatedFloor =
			targetMsgForPolish?.floor ??
			(mode === 'send'
				? prevMessages.length + 1
				: mode === 'regenerate'
					? previousLastMessage?.role === 'assistant'
						? previousLastMessage.floor
						: prevMessages.length
					: null);
		const compatRenderType: CompatMessageRenderType =
			requestedCompatType ?? (mode === 'regenerate' ? 'regenerate' : 'normal');

		generating = true;
		resuming = resumeLive;
		streamMode = mode;
		polishTargetId = targetMsgForPolish ? targetMsgForPolish.id : null;
		resetStreamState();
		if (targetMsgForPolish) {
			polishDraftText = targetMsgForPolish.content;
		}
		regenInPlaceId =
			mode === 'regenerate' &&
			previousLastMessage?.role === 'assistant' &&
			previousLastMessage.floor > 0
				? previousLastMessage.id
				: null;

		if (optimisticUserText !== undefined) {
			const tempUser: ChatMessage = {
				id: -Date.now(),
				role: 'user',
				content: optimisticUserText,
				status: 'committed',
				floor: prevMessages.length,
				created_at: new Date().toISOString(),
				scratch: '',
				tool_steps: [],
				swipe: { index: 1, total: 1, siblings: [] },
				metrics: null
			};
			chat = { ...chat, messages: [...prevMessages, tempUser] };
		}

		const localCtrl = new AbortController();
		abortCtrl = localCtrl;
		const signal = localCtrl.signal;

		// Sending shows the user's own message; other modes leave the view where the user put it.
		if (!resumeLive && mode === 'send') await scrollToBottom();
		let requestBody = body;
		if (!resumeLive) {
			const compatGenType =
				mode === 'send' ? 'normal' : mode === 'regenerate' ? 'regenerate' : 'polish';
			if (optimisticUserFloor !== null) {
				await emitIfCompatLoaded('message_sent', optimisticUserFloor, compatRenderType);
				const optimisticUser = chat.messages[optimisticUserFloor];
				if (optimisticUser) await emitMessagesRendered([optimisticUser]);
			}
			await emitIfCompatLoaded('generation_started', compatGenType, {}, false);
			await emitIfCompatLoaded('GENERATION_AFTER_COMMANDS', compatGenType, {}, false);
			await getLoadedCompat()?.flushWrites?.();

			if (mode === 'send' || mode === 'regenerate') {
				const injects = consumeInjectedPromptsIfLoaded();
				if (injects.length > 0) {
					requestBody = body && typeof body === 'object' ? { ...body, injects } : { injects };
				}
			}
		}

		const finishCompletedTurn = async (fresh: ChatDetail, saved: ChatMessage | undefined) => {
			const mvuFloor = saved?.floor ?? generatedFloor;
			const turnStartData = turnStartMvu?.[mvuBaseFloor];
			const oldMvuData = mvuFloor !== null && turnStartData ? { [mvuFloor]: turnStartData } : null;
			chat = fresh;
			await refreshSidePanels(fresh);
			await refreshCompatIfLoaded(fresh.id);
			await emitEraWriteDoneIfLoaded();
			const mvuTargetFloor = saved?.floor ?? generatedFloor;
			const mvuTargetMsg =
				fresh.messages.find((message) => message.floor === mvuTargetFloor) ?? saved ?? null;
			let mvuCommitted = false;
			if (mode !== 'polish') {
				if (!getLoadedCompat() && isMvuPendingMessage(mvuTargetMsg)) {
					await ensureCompatLoaded(fresh.id);
				}
				mvuCommitted = await maybeAutoParseMvuMessageIfLoaded(saved?.floor);
			}
			const currentChat = mvuCommitted && chat?.id === chatId ? chat : fresh;
			await emitMvuVariableUpdatesIfLoaded(oldMvuData);
			finishGenerationInjectsIfLoaded();
			await emitIfCompatLoaded('generation_ended', currentChat.messages.length);
			await emitIfCompatLoaded(
				'message_received',
				saved?.floor ?? Math.max(0, currentChat.messages.length - 1),
				compatRenderType
			);
			resetStreamState();
			regenInPlaceId = null;
			const renderedMessage =
				currentChat.messages.find(
					(message) => message.floor === (saved?.floor ?? generatedFloor)
				) ?? saved;
			if (renderedMessage) {
				await emitMessagesRendered([renderedMessage], compatRenderType);
			}
		};

		const handleStreamError = async (
			msg: string,
			_receivedAnyEvent: boolean,
			status?: number,
			code?: string
		) => {
			editPlayer.clear();
			failure = msg;
			if (destroyed || chat?.id !== chatId) return;
			if (status !== undefined) {
				if (status === 409 && code === 'no_profile') {
					noProfileError = true;
				}
				if (optimisticUserText !== undefined && chat) {
					chat = { ...chat, messages: prevMessages };
					inputText = optimisticUserText;
					setChatDraft(chatId, optimisticUserText);
				}
			} else {
				try {
					const fresh = await api.getChat(chatId);
					if (destroyed || chat?.id !== chatId) return;
					chat = fresh;
					const last = fresh.messages[fresh.messages.length - 1];
					if (last?.role === 'user' && last.id > 0) {
						lastRetryAction = () => handleRegenerate();
					}
				} catch {
					// keep existing messages if refresh fails
				}
			}
			streamError = msg;
			finishGenerationInjectsIfLoaded();
			await emitIfCompatLoaded('generation_stopped');
		};

		const handleAbortCleanup = async (receivedAnyEvent: boolean) => {
			failure = t('chat.generationAborted');
			if (destroyed || chat?.id !== chatId) return;
			if (!receivedAnyEvent && optimisticUserText !== undefined && chat) {
				chat = { ...chat, messages: prevMessages };
			}
			try {
				const fresh = await api.getChat(chatId);
				if (destroyed || chat?.id !== chatId) return;
				chat = fresh;
			} catch {
				// ignore
			}
			resetStreamState();
			regenInPlaceId = null;
			finishGenerationInjectsIfLoaded();
			await emitIfCompatLoaded('generation_stopped');
		};

		const handleNoLiveOnResume = async () => {
			try {
				const fresh = await api.getChat(chatId);
				if (destroyed || chat?.id !== chatId) return;
				const latest = fresh.messages[fresh.messages.length - 1];
				if (latest?.role === 'assistant' && latest.id > 0 && latest.id !== prevLastAssistantId) {
					await finishCompletedTurn(fresh, latest);
				} else {
					chat = fresh;
					await refreshSidePanels(fresh);
					await refreshCompatIfLoaded(fresh.id);
					resetStreamState();
					regenInPlaceId = null;
					finishGenerationInjectsIfLoaded();
					await emitIfCompatLoaded('generation_stopped');
				}
			} catch {
				// ignore refresh failure
			}
		};

		try {
			let currentMode: 'initial' | 'reconnect' = resumeLive ? 'reconnect' : 'initial';
			let reconnectAttempt = 0;
			let doneProcessing = false;

			while (!doneProcessing && !signal.aborted && !destroyed) {
				let source;
				if (currentMode === 'initial') {
					source = postSSE(endpoint, requestBody, signal);
				} else {
					resuming = true;
					try {
						source = await openGetSSE(`/api/chats/${chatId}/live`, signal);
					} catch (err) {
						if (
							signal.aborted ||
							destroyed ||
							(err instanceof DOMException && err.name === 'AbortError')
						) {
							await handleAbortCleanup(false);
							break;
						}
						if (err instanceof ApiError) {
							await handleStreamError(err.message, false, err.status, err.code);
							break;
						}
						const delay =
							RECONNECT_BACKOFF_MS[Math.min(reconnectAttempt, RECONNECT_BACKOFF_MS.length - 1)];
						reconnectAttempt += 1;
						const wake = await waitForReconnect(delay, signal);
						if (wake === 'abort' || destroyed) {
							await handleAbortCleanup(false);
							break;
						}
						continue;
					}
					if (source === null) {
						await handleNoLiveOnResume();
						break;
					}
					resetStreamState();
					if (targetMsgForPolish) {
						polishDraftText = targetMsgForPolish.content;
					}
					resuming = false;
					reconnectAttempt = 0;
				}

				let shouldReconnect = false;
				let retryImmediately = false;
				let disconnectedAfterEvent = false;
				await consumeChatSSE(source, signal, {
					onDelta: (step, txt) => {
						activityTool = null;
						compactingChunk = null;
						if (!stepOrder.includes(step)) {
							stepOrder = [...stepOrder, step];
						}
						stepTexts = { ...stepTexts, [step]: (stepTexts[step] ?? '') + txt };
						const accumulated = stepOrder.map((s) => stepTexts[s] ?? '').join('');
						void emitIfCompatLoaded('stream_token_received', accumulated);
					},
					onScratch: (step, txt) => {
						const moved = txt || stepTexts[step] || '';
						if (moved.trim()) {
							streamScratches = [...streamScratches, moved];
						}
						if (step in stepTexts) {
							const next = { ...stepTexts };
							delete next[step];
							stepTexts = next;
							stepOrder = stepOrder.filter((s) => s !== step);
						}
					},
					onToolCall: (_step, name, summary) => {
						activityTool = name;
						compactingChunk = null;
						if (streamMode === 'polish' && isDraftTool(name)) return;
						streamTools = [...streamTools, formatToolEventLine(name, summary)];
					},
					onToolResult: () => {
						completedToolSteps += 1;
					},
					onDraftEdit: (oldStr, newStr) => {
						editPlayer.enqueue(oldStr, newStr);
					},
					onCompacting: (chunk) => {
						compactingChunk = chunk;
					},
					onDone: async (saved) => {
						doneProcessing = true;
						await editPlayer.whenIdle();
						if (destroyed || chat?.id !== chatId) return;
						const fresh = await api.getChat(chatId);
						if (destroyed || chat?.id !== chatId) return;
						await finishCompletedTurn(fresh, saved);
					},
					onError: async (msg, receivedAnyEvent, status, code) => {
						if (status === 409 && code === 'busy') {
							shouldReconnect = true;
							retryImmediately = true;
							reconnectAttempt = 0;
							return;
						}
						doneProcessing = true;
						await handleStreamError(msg, receivedAnyEvent, status, code);
					},
					onDisconnect: async (receivedAnyEvent) => {
						shouldReconnect = true;
						retryImmediately = false;
						disconnectedAfterEvent = receivedAnyEvent;
					},
					onAbort: async (receivedAnyEvent) => {
						doneProcessing = true;
						await handleAbortCleanup(receivedAnyEvent);
					}
				});

				if (doneProcessing || !shouldReconnect || signal.aborted || destroyed) {
					break;
				}
				currentMode = 'reconnect';
				resuming = true;
				if (!retryImmediately) {
					const delay =
						RECONNECT_BACKOFF_MS[Math.min(reconnectAttempt, RECONNECT_BACKOFF_MS.length - 1)];
					reconnectAttempt += 1;
					const wake = await waitForReconnect(delay, signal);
					if (wake === 'abort' || destroyed) {
						await handleAbortCleanup(disconnectedAfterEvent);
						break;
					}
				}
			}
		} finally {
			cancelReconnectWait();
			if (abortCtrl === localCtrl) {
				generating = false;
				resuming = false;
				abortCtrl = null;
				streamMode = null;
				polishTargetId = null;
			}
		}
		return failure;
	}

	function handleSend() {
		if (!chat || generating || noProfile) return;
		const text = inputText.trim();
		if (!text) return;
		inputText = '';
		clearChatDraft(chat.id);
		lastRetryAction = () => {
			if (!chat) return;
			void runSSEStream('send', `/api/chats/${chat.id}/send`, { text }, text);
		};
		void runSSEStream('send', `/api/chats/${chat.id}/send`, { text }, text);
	}

	function handleRegenerate(type: 'swipe' | 'regenerate' = 'regenerate') {
		if (!chat || generating || noProfile) return;
		lastRetryAction = () => {
			if (!chat) return;
			void runSSEStream(
				'regenerate',
				`/api/chats/${chat.id}/regenerate`,
				undefined,
				undefined,
				undefined,
				type
			);
		};
		void runSSEStream(
			'regenerate',
			`/api/chats/${chat.id}/regenerate`,
			undefined,
			undefined,
			undefined,
			type
		);
	}

	function handlePolish(m: ChatMessage, mode: 'polish' | 'fix', instruction: string) {
		if (!chat || generating || noProfile) return;
		if (mode === 'fix' && !instruction.trim()) return;
		promptMsgId = null;
		const body = { mode, instruction: instruction.trim() };
		lastRetryAction = () => {
			void runSSEStream('polish', `/api/messages/${m.id}/polish`, body, undefined, m);
		};
		void runSSEStream('polish', `/api/messages/${m.id}/polish`, body, undefined, m);
	}

	async function switchSwipe(targetId: number) {
		if (generating) return;
		const floor = lastMessage?.floor;
		const oldMvuData = floor === undefined ? null : captureMvuDataIfLoaded([floor]);
		try {
			const updated = await api.selectMessage(targetId);
			chat = updated;
			await refreshSidePanels(updated);
			await refreshCompatIfLoaded(updated.id);
			await emitMvuVariableUpdatesIfLoaded(oldMvuData);
			await emitEraWriteDoneIfLoaded({ resync: true });
			await emitIfCompatLoaded('message_swiped', Math.max(0, updated.messages.length - 1));
			const selected = updated.messages.find((message) => message.id === targetId);
			if (selected) await emitMessagesRendered([selected], 'swipe');
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function swipePrev() {
		if (!lastMessage || lastMessage.role !== 'assistant' || lastMessage.swipe.index <= 1) return;
		const target = lastMessage.swipe.siblings[lastMessage.swipe.index - 2];
		if (target) void switchSwipe(target);
	}

	function swipeNext() {
		if (!lastMessage || lastMessage.role !== 'assistant') return;
		if (lastMessage.swipe.index >= lastMessage.swipe.total) {
			// Right of the last swipe = generate a new one (not for the greeting).
			if (lastMessage.floor > 0) handleRegenerate('swipe');
			return;
		}
		const target = lastMessage.swipe.siblings[lastMessage.swipe.index];
		if (target) void switchSwipe(target);
	}

	async function saveEdit(msgId: number, content: string) {
		if (!chat) return;
		savingEdit = true;
		try {
			const updated = await api.patchMessage(msgId, content);
			chat = {
				...chat,
				messages: chat.messages.map((m) => (m.id === msgId ? updated : m))
			};
			editingMsgId = null;
			await refreshSidePanels(chat);
			await refreshCompatIfLoaded(chat.id);
			await emitIfCompatLoaded('message_edited', updated.floor);
			await emitMessagesRendered([updated]);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			savingEdit = false;
		}
	}

	async function confirmDeleteMessage() {
		if (!chat || !deleteTarget) return;
		const m = deleteTarget;
		deleteTarget = null;
		const affectedFloors = chat.messages
			.filter((message) => message.floor >= m.floor)
			.map((message) => message.floor);
		const oldMvuData = captureMvuDataIfLoaded(affectedFloors);
		try {
			await api.deleteMessage(m.id);
			const fresh = await api.getChat(chat.id);
			chat = fresh;
			await refreshSidePanels(fresh);
			await refreshCompatIfLoaded(fresh.id);
			await emitMvuVariableUpdatesIfLoaded(oldMvuData);
			await emitIfCompatLoaded('message_deleted', m.floor);
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function branchMessage(m: ChatMessage) {
		const affectedFloors = (chat?.messages ?? [])
			.filter((message) => message.floor <= m.floor)
			.map((message) => message.floor);
		const oldMvuData = captureMvuDataIfLoaded(affectedFloors);
		try {
			const branched = await api.branchFromMessage(m.id);
			await refreshCompatIfLoaded(branched.id);
			await emitMvuVariableUpdatesIfLoaded(oldMvuData);
			toast('ok', t('chat.branchCreated'));
			navigate(`/chats/${branched.id}`);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function openRuns(m: ChatMessage) {
		runsMsg = m;
		runsData = 'loading';
		try {
			const runs = await api.getMessageRuns(m.id);
			if (runsMsg?.id === m.id) runsData = runs;
		} catch (err) {
			runsMsg = null;
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		}
	}

	async function copyText(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toast('ok', t('common.copied'));
		} catch {
			toast('error', t('common.saveFailed'));
		}
	}

	function handleWindowKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			if (toolMenuOpen) {
				toolMenuOpen = false;
			} else if (editingMsgId !== null) {
				editingMsgId = null;
			} else if (activePanel !== null) {
				activePanel = null;
			}
		}
	}
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if notFound}
	<div class="not-found-pad">
		<NotFound />
	</div>
{:else if loading}
	<div class="pad muted">{t('common.loading')}</div>
{:else if chat}
	<div class="chat-shell" style={chatShellStyle}>
		{#if appearance.wallpaper}
			<div
				class="chat-bg"
				data-at-sm-skip="1"
				style={`background-image:url("${wallpaperUrl(appearance.wallpaper)}")`}
				aria-hidden="true"
			></div>
		{/if}
		<div class="chat-workspace" bind:this={workspaceEl}>
			<div class="chat-main">
				<header class="chat-head">
					<a
						href={`/characters/${chat.character_id}`}
						class="back-btn"
						aria-label={t('common.back')}
					>
						<Icon name="back" size={17} />
					</a>
					<div class="head-title">
						<span class="char-name muted">{chat.character_name}</span>
						<span class="sep muted">·</span>
						<strong class="chat-title">{chat.title}</strong>
					</div>
				</header>

				<div class="messages" bind:this={messagesEl} onscroll={handleMessagesScroll}>
					<div id="chat" class="messages-inner" style={chatWidthStyle} bind:this={messagesInnerEl}>
						{#each chat.messages as msg, idx (msg.id)}
							{@const depth = chat.messages.length - 1 - idx}
							{@const isLastMessage = lastMessage?.id === msg.id}
							{@const isPolishing =
								generating && streamMode === 'polish' && polishTargetId === msg.id}
							<MessageItem
								{msg}
								{chat}
								{depth}
								{isLastMessage}
								{generating}
								{isPolishing}
								polishDraftText={isPolishing ? polishDisplayText(msg.content) : polishDraftText}
								liveTools={isPolishing ? streamTools : []}
								live={regenInPlaceId === msg.id && (generating || streamError)
									? liveProgress
									: undefined}
								editFrame={isPolishing ? editFrame : null}
								editing={editingMsgId === msg.id}
								{savingEdit}
								ptRender={ptRenderMap[msg.id]}
								refreshVersion={ptFloorVersions[msg.floor] ?? 0}
								isEraCard={compatReady && Boolean(getLoadedCompat()?.isEraCard?.())}
								eraStat={compatReady && getLoadedCompat()?.isEraCard?.()
									? getLoadedCompat()?.getEraStatAt?.(msg.floor)
									: undefined}
								promptMode={promptMsgId === msg.id ? promptMode : null}
								oncopy={() => copyText(msg.content)}
								onstartEdit={() => (editingMsgId = msg.id)}
								onsaveEdit={(content) => saveEdit(msg.id, content)}
								oncancelEdit={() => (editingMsgId = null)}
								ondelete={() => (deleteTarget = msg)}
								onbranch={() => branchMessage(msg)}
								onregenerate={handleRegenerate}
								onopenPrompt={(mode) => {
									if (promptMsgId === msg.id && promptMode === mode) {
										promptMsgId = null;
									} else {
										promptMsgId = msg.id;
										promptMode = mode;
									}
								}}
								onsubmitPrompt={(mode, instruction) => handlePolish(msg, mode, instruction)}
								oncancelPrompt={() => (promptMsgId = null)}
								onopenRuns={() => openRuns(msg)}
								onswitchSwipe={switchSwipe}
							/>
						{/each}

						{#if regenInPlaceId === null && ((generating && streamMode !== 'polish') || streamError)}
							<article class="msg draft-msg">
								<div class="draft-head">
									<strong>{chat.character_name}</strong>
								</div>
								{@render liveProgress()}
							</article>
						{/if}
					</div>
				</div>

				{#snippet liveProgress()}
					{#if generating && streamMode !== 'polish'}
						{#if appearance.processDisplay === 'compact'}
							<div class="live-compact muted">
								<span class="dot"></span>
								<span>
									{t('chat.generatingCompact', { k: completedToolSteps, max: maxSteps })}
								</span>
							</div>
						{:else}
							<details class="live-detailed" bind:open={liveOpen}>
								<summary class="live-compact muted">
									<span class="dot"></span>
									<span>
										{t('chat.toolCallsProgress', { k: completedToolSteps, max: maxSteps })}
									</span>
								</summary>
								{#each streamScratches as sc, i (i)}
									<div class="live-line muted">{sc}</div>
								{/each}
								{#each streamTools as line, i (i)}
									<div class="live-line muted">{line}</div>
								{/each}
							</details>
						{/if}
					{/if}

					{#if streamText && streamMode !== 'polish'}
						<DraftText text={streamText} frame={editFrame} />
					{/if}

					{#if streamError}
						<div class="stream-error">
							<span>{streamError}</span>
							{#if lastRetryAction}
								<button
									type="button"
									onclick={() => {
										streamError = '';
										lastRetryAction?.();
									}}
								>
									{t('chat.retry')}
								</button>
							{/if}
						</div>
					{/if}
				{/snippet}

				<div class="composer-wrap" style={chatWidthStyle} bind:this={composerWrapEl}>
					<Composer
						bind:value={inputText}
						bind:menuButton={menuAnchorEl}
						{generating}
						activity={compactingChunk !== null
							? t('chat.compactingChunk', { chunk: compactingChunk })
							: resuming
								? t('chat.resumingGeneration')
								: activityLabel(activityTool)}
						{noProfile}
						onsend={handleSend}
						oninput={(text) => {
							if (chat) setChatDraft(chat.id, text);
						}}
						onstop={() => {
							if (chat) {
								void api.stopChatGeneration(chat.id).catch(() => {});
							}
							editPlayer.clear();
							cancelReconnectWait();
							abortCtrl?.abort();
						}}
						onmenu={() => (toolMenuOpen = !toolMenuOpen)}
						onswipePrev={swipePrev}
						onswipeNext={swipeNext}
						oncontinue={endsOnUnansweredUser ? () => handleRegenerate() : undefined}
					/>
				</div>

				<ToolMenu
					open={toolMenuOpen}
					anchor={menuAnchorEl}
					{activePanel}
					showScripts={showScriptsTool}
					showState={Boolean(chat?.has_state)}
					onpick={handleToolPick}
					onclose={() => (toolMenuOpen = false)}
				/>
			</div>

			{#if activePanel !== null}
				<button
					type="button"
					in:overlayIn
					out:overlayOut
					class="panel-backdrop"
					aria-label={t('common.close')}
					onclick={() => (activePanel = null)}
				></button>
				<aside
					class="tool-panel"
					class:dragging={sheetPointerId !== null}
					in:toolPanelIn
					out:toolPanelOut
					style={`--sheet-drag:${sheetDragOffset}px`}
					aria-label={panelTitle(activePanel)}
				>
					<div
						class="sheet-handle"
						aria-hidden="true"
						onpointerdown={startSheetDrag}
						onpointermove={moveSheetDrag}
						onpointerup={endSheetDrag}
						onpointercancel={cancelSheetDrag}
					>
						<span></span>
					</div>
					<header class="panel-head">
						<h3>{panelTitle(activePanel)}</h3>
						<button
							type="button"
							class="panel-close"
							aria-label={t('common.close')}
							onclick={() => (activePanel = null)}
						>
							<Icon name="close" size={15} />
						</button>
					</header>
					<div class="panel-body">
						{#if activePanel === 'state'}
							<StatePanel {stateData} {chatVars} {charVars} {globalVars} />
						{:else if activePanel === 'memory'}
							<MemoryPanel {memoryData} {activeJobs} />
						{:else if activePanel === 'lorebook'}
							<LorebookPanel {chatLorebooks} />
						{:else if activePanel === 'skills'}
							<SkillsPanel chatId={chat.id} />
						{:else if activePanel === 'usage'}
							<UsagePanel {usageData} />
						{:else if activePanel === 'settings'}
							<ChatSettingsPanel
								{chat}
								{profiles}
								{personas}
								{allLorebooks}
								{chatLorebooks}
								{otherChats}
								onchatUpdated={(next) => {
									chat = next;
									void refreshSettingsPanelData(next);
									if (presetIdOf(next) !== scriptsPresetId) void loadScripts(next);
								}}
								onlorebooksChange={(next) => {
									chatLorebooks = next;
									invalidatePtRender();
									if (chat) void refreshCompatIfLoaded(chat.id);
								}}
								onreloadBooks={() => refreshSettingsPanelData(chat!)}
							/>
						{:else}
							<ScriptsPanel {scriptButtons} {compatSnap} />
						{/if}
					</div>
				</aside>
			{/if}

			<ToolRail
				{activePanel}
				showScripts={showScriptsTool}
				showState={Boolean(chat?.has_state)}
				ontoggle={togglePanel}
			/>
		</div>

		{#if compatReady && activeScripts.length > 0}
			<div class="hidden-scripts" aria-hidden="true">
				{#each activeScripts as sc (sc.id)}
					<iframe
						title={sc.name || `Card script ${sc.id}`}
						style="display:none;width:0;height:0;border:0;"
						srcdoc={buildHiddenScriptSrcdoc(sc)}
						onload={() => markScriptLoaded(sc.id)}
						onerror={() => markScriptLoaded(sc.id)}
					></iframe>
				{/each}
			</div>
		{/if}
	</div>

	<Modal
		open={runsMsg !== null}
		wide
		title={runsMsg ? `${t('chat.actionDetails')} · #${runsMsg.floor}` : t('chat.actionDetails')}
		onclose={() => (runsMsg = null)}
	>
		{#if runsData === 'loading'}
			<p class="muted">{t('common.loading')}</p>
		{:else if runsData.length === 0}
			<p class="muted">{t('chat.noRuns')}</p>
		{:else}
			<div class="runs-list">
				{#each runsData as run (run.id)}
					<div class="run-card">
						<div class="run-top">
							<span class="badge">{run.kind}</span>
							<span class="badge">{run.status}</span>
							{#if run.profile_name}
								<span class="muted">{run.profile_name}</span>
							{/if}
						</div>
						{#if run.error}
							<div class="run-err">{run.error}</div>
						{/if}
						{#if run.steps}
							<RunDetails {run} />
						{/if}
					</div>
				{/each}
			</div>
		{/if}
	</Modal>

	<Modal
		open={deleteTarget !== null}
		title={t('chat.deleteMsgTitle')}
		onclose={() => (deleteTarget = null)}
	>
		{#if deleteTarget}
			<p>{t('chat.deleteMsgConfirm', { floor: deleteTarget.floor })}</p>
		{/if}
		{#snippet footer()}
			<button type="button" onclick={() => (deleteTarget = null)}>{t('common.cancel')}</button>
			<button type="button" class="danger" onclick={confirmDeleteMessage}>
				{t('common.confirmDelete')}
			</button>
		{/snippet}
	</Modal>
{/if}

<style>
	.not-found-pad,
	.pad {
		padding: 20px;
	}

	.chat-shell {
		position: relative;
		overflow: hidden;
		background: var(--bg);
		display: flex;
		flex-direction: column;
		height: 100%;
		min-height: 0;
		width: 100%;
	}

	.chat-bg {
		position: absolute;
		inset: 0;
		pointer-events: none;
		background-position: center;
		background-size: cover;
		background-repeat: no-repeat;
		z-index: 0;
	}

	:global(:root[data-safe-mode]) .chat-bg {
		inset: -24px;
		filter: blur(16px);
	}

	.chat-head {
		position: absolute;
		top: 10px;
		left: 12px;
		z-index: 20;
		display: inline-flex;
		align-items: center;
		gap: 10px;
		max-width: min(60%, 520px);
		padding: 4px 14px 4px 6px;
		border-radius: var(--radius-pill);
		background: var(--surface-float);
		box-shadow: var(--shadow-float);
		min-width: 0;
	}

	.back-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 28px;
		height: 28px;
		border-radius: var(--radius-pill);
		color: var(--muted);
		flex-shrink: 0;
	}

	.back-btn:hover {
		color: var(--text);
		background: var(--surface-float-hover);
	}

	.head-title {
		flex: 1;
		min-width: 0;
		display: flex;
		align-items: center;
		gap: 6px;
		overflow: hidden;
	}

	.char-name {
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		max-width: 40%;
	}

	.sep {
		flex-shrink: 0;
	}

	.chat-title {
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		min-width: 0;
	}

	.chat-workspace {
		flex: 1;
		min-height: 0;
		display: flex;
		position: relative;
		overflow: hidden;
	}

	.chat-main {
		position: relative;
		flex: 1;
		min-width: 0;
		min-height: 0;
		display: flex;
		flex-direction: column;
	}

	.messages {
		flex: 1;
		min-height: 0;
		overflow-x: hidden;
		overflow-y: auto;
	}

	.messages-inner,
	.composer-wrap {
		width: 100%;
		margin: 0 auto;
	}

	.messages-inner {
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: 60px 12px var(--composer-h, 96px);
	}

	/* Same box as .messages-inner (max-width incl. 12px side padding, centred on the list's content area). */
	.composer-wrap {
		position: absolute;
		left: calc((100% - var(--scrollbar-w, 0px)) / 2);
		bottom: 12px;
		transform: translateX(-50%);
		width: calc(100% - var(--scrollbar-w, 0px));
		padding: 0 12px;
		z-index: 20;
	}

	.runs-list {
		display: flex;
		flex-direction: column;
		gap: 10px;
		font-size: 12.5px;
	}

	.run-card {
		border-top: 1px solid var(--line);
		padding-top: 10px;
	}

	.run-card:first-child {
		border-top: none;
		padding-top: 0;
	}

	.run-top {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-wrap: wrap;
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.run-err {
		margin-top: 4px;
		color: var(--danger);
	}

	.draft-msg {
		padding: 12px 16px;
		border-radius: var(--radius-float);
		background: rgba(var(--surface-float-rgb), var(--msg-alpha, 0.85));
	}

	.draft-head {
		margin-bottom: 6px;
	}

	.live-compact {
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: 12.5px;
		margin-bottom: 6px;
	}

	.dot {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: var(--accent);
		flex-shrink: 0;
	}

	.live-detailed {
		display: flex;
		flex-direction: column;
		gap: 3px;
		margin-bottom: 8px;
		border-left: 2px solid var(--accent);
		padding-left: 10px;
	}

	.live-detailed > summary {
		cursor: pointer;
		list-style: none;
	}

	.live-detailed > summary::-webkit-details-marker {
		display: none;
	}

	.live-line {
		font-size: 12.5px;
		white-space: pre-wrap;
	}

	.stream-error {
		margin-top: 8px;
		padding: 8px 10px;
		border: 1px solid var(--danger);
		border-radius: var(--radius);
		color: var(--danger);
		background: rgba(226, 93, 112, 0.08);
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		font-size: 13px;
	}

	.tool-panel {
		position: absolute;
		right: 68px;
		top: 12px;
		bottom: var(--composer-h, 96px);
		width: 340px;
		display: flex;
		flex-direction: column;
		min-height: 0;
		border-radius: var(--radius-float);
		background: var(--surface-float);
		box-shadow: var(--shadow-float);
		overflow: hidden;
		z-index: 25;
	}

	.panel-backdrop,
	.sheet-handle {
		display: none;
	}

	.panel-head {
		height: 40px;
		flex-shrink: 0;
		padding: 0 12px;
		border-bottom: 1px solid var(--line);
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.panel-head h3 {
		margin: 0;
		font-size: 13px;
		font-weight: 600;
		color: var(--muted);
	}

	.panel-close {
		padding: 4px;
		border-color: transparent;
		color: var(--muted);
	}

	.panel-body {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 12px;
	}

	@media (max-width: 767px) {
		.char-name,
		.sep {
			display: none;
		}

		.chat-head {
			max-width: calc(100% - 24px);
		}

		.panel-backdrop {
			position: fixed;
			inset: 0;
			display: block;
			width: 100%;
			height: 100%;
			padding: 0;
			border: none;
			border-radius: 0;
			background: rgba(0, 0, 0, 0.45);
			z-index: 29;
		}

		.panel-backdrop:hover:not(:disabled) {
			border: none;
			background: rgba(0, 0, 0, 0.45);
		}

		.tool-panel {
			position: fixed;
			left: 0;
			right: 0;
			bottom: 0;
			top: auto;
			width: 100%;
			max-height: 75vh;
			border-radius: var(--radius-float) var(--radius-float) 0 0;
			transform: translateY(var(--sheet-drag, 0px));
			transition: transform 160ms cubic-bezier(0.2, 0, 0, 1);
			z-index: 30;
		}

		.tool-panel.dragging {
			transition: none;
		}

		.sheet-handle {
			display: flex;
			align-items: center;
			justify-content: center;
			height: 22px;
			flex-shrink: 0;
			cursor: grab;
			touch-action: none;
		}

		.sheet-handle span {
			width: 40px;
			height: 4px;
			border-radius: var(--radius-pill);
			background: var(--muted);
		}
	}

	@media (prefers-reduced-motion: reduce) {
		.tool-panel {
			transition: none;
		}
	}
</style>
