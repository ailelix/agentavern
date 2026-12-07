<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { page } from '$app/state';
	import { api, ApiError, postSSE, subscribeJobs } from '#lib/api.ts';
	import { compatReport, type CompatReportSnapshot } from '#lib/compatReport.ts';
	import {
		emitIfCompatLoaded,
		ensureCompatLoaded,
		getLoadedCompat,
		refreshCompatIfLoaded,
		setCompatHooks
	} from '#lib/display/compatLoader.ts';
	import { runDisplayPipeline } from '#lib/display/pipeline.ts';
	import { shadowHtml } from '#lib/display/shadow.ts';
	import FrameBlock from '#lib/display/FrameBlock.svelte';
	import RunDetails from '#lib/RunDetails.svelte';
	import type {
		AgentRun,
		CardScriptFull,
		ChatDetail,
		ChatMemoryResponse,
		ChatMessage,
		JobInfo,
		MessageStatePayload,
		ToolStep
	} from '#lib/types.ts';

	let chatId = $derived(Number(page.params.id));

	let chat = $state<ChatDetail | null>(null);
	let stateData = $state<MessageStatePayload | null>(null);
	let memoryData = $state<ChatMemoryResponse | null>(null);
	let activeJobs = $state<JobInfo[]>([]);

	let loading = $state(true);
	let pageError = $state('');

	// Title rename
	let renamingTitle = $state(false);
	let titleDraft = $state('');

	// Responsive side drawer & tabs
	let drawerOpen = $state(false);
	let sideTab = $state<'state' | 'compat'>('state');
	let compatSnap = $state<CompatReportSnapshot>(compatReport.snapshot());
	let compatCopied = $state(false);
	let unsubCompat: (() => void) | null = null;
	let compatIssueCount = $derived(
		compatSnap.unimplemented.length + compatSnap.errors.length + compatSnap.writeFailures.length
	);

	// Message editing
	let editingMsgId = $state<number | null>(null);
	let editContent = $state('');
	let savingEdit = $state(false);

	// /polish & /fix prompt box
	let promptMsgId = $state<number | null>(null);
	let promptMode = $state<'polish' | 'fix'>('polish');
	let promptInstruction = $state('');

	// AgentRun details per message
	let runsByMsg = $state<Record<number, AgentRun[] | 'loading'>>({});

	// Input & streaming state
	let inputText = $state('');
	let generating = $state(false);
	let abortCtrl: AbortController | null = null;
	let streamMode = $state<'send' | 'regenerate' | 'polish' | null>(null);
	let polishTargetId = $state<number | null>(null);
	let lastRetryAction = $state<(() => void) | null>(null);

	// Draft streaming bubble state
	let stepTexts = $state<Record<number, string>>({});
	let stepOrder = $state<number[]>([]);
	let streamScratches = $state<string[]>([]);
	let streamTools = $state<string[]>([]);
	let streamError = $state('');
	let polishDraftText = $state('');

	// 2-second highlight for draft_edit
	let flashText = $state('');
	let flashMsgId = $state<number | null>(null);
	let flashTimer: ReturnType<typeof setTimeout> | null = null;

	let messagesEl: HTMLElement | undefined = $state();
	let unsubJobs: (() => void) | null = null;

	// Compat card scripts, buttons, and toasts
	let activeScripts = $state<CardScriptFull[]>([]);
	let compatReady = $state(false);
	let scriptButtons = $state<Array<{ ownerId: string; name: string }>>([]);
	let compatToasts = $state<Array<{ id: number; level: string; message: string }>>([]);
	let toastSeq = 0;

	let draftCombinedText = $derived.by(() => {
		if (streamMode === 'polish') return polishDraftText;
		return stepOrder.map((s) => stepTexts[s] ?? '').join('');
	});

	let jobIndicatorText = $derived.by(() => {
		if (activeJobs.length === 0) return '';
		const current = activeJobs[0];
		if (current.name === 'state_extract') return '后台提取状态中';
		return '后台整理记忆中';
	});

	let lastMessage = $derived(
		chat && chat.messages.length > 0 ? chat.messages[chat.messages.length - 1] : null
	);

	function triggerFlash(text: string, msgId: number | null) {
		if (!text) return;
		flashText = text;
		flashMsgId = msgId;
		if (flashTimer) clearTimeout(flashTimer);
		flashTimer = setTimeout(() => {
			flashText = '';
			flashMsgId = null;
			flashTimer = null;
		}, 2000);
	}

	async function scrollToBottom() {
		await tick();
		if (messagesEl) {
			messagesEl.scrollTop = messagesEl.scrollHeight;
		}
	}

	async function refreshSidePanels(targetChat: ChatDetail | null) {
		if (!targetChat) return;
		const leafId = targetChat.current_leaf_id;
		const [memRes, stRes] = await Promise.allSettled([
			api.getChatMemory(targetChat.id),
			leafId ? api.getMessageState(leafId) : Promise.resolve(null)
		]);
		if (memRes.status === 'fulfilled') memoryData = memRes.value;
		if (stRes.status === 'fulfilled') stateData = stRes.value;
	}

	function pushCompatToast(level: string, message: string) {
		const id = ++toastSeq;
		compatToasts = [...compatToasts.slice(-4), { id, level, message }];
		setTimeout(() => {
			compatToasts = compatToasts.filter((t) => t.id !== id);
		}, 3500);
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

	function configureCompatHooks() {
		setCompatHooks({
			onToast: (level: string, msg: string) => pushCompatToast(level, msg),
			onRefreshChat: async () => {
				if (!chat) return;
				const fresh = await api.getChat(chat.id);
				chat = fresh;
				await refreshSidePanels(fresh);
			},
			onTriggerTurn: async () => {
				handleRegenerate();
			},
			onScriptButtonsChange: () => {
				syncScriptButtons();
			}
		});
	}

	function buildHiddenScriptSrcdoc(sc: CardScriptFull): string {
		const endScript = '</scr' + 'ipt>';
		const iframeId = `script-${sc.id}`;
		const safeContent = (sc.content ?? '').replace(/<\/script/gi, '<\\/scr' + 'ipt');
		const safeIframeId = JSON.stringify(iframeId).replace(/</g, '\\u003c');
		const safeScriptId = JSON.stringify(String(sc.id)).replace(/</g, '\\u003c');
		const safeScriptName = JSON.stringify(sc.name || `script-${sc.id}`).replace(/</g, '\\u003c');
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
			`<script src="/compat/predefine.js">${endScript}`,
			'</head><body>',
			`<script type="module">${safeContent}${endScript}`,
			'</body></html>'
		].join('');
	}

	async function loadChat() {
		if (!chatId || Number.isNaN(chatId)) return;
		loading = true;
		pageError = '';
		compatReady = false;
		activeScripts = [];
		scriptButtons = [];
		compatReport.reset();
		configureCompatHooks();
		try {
			const detail = await api.getChat(chatId);
			chat = detail;
			await refreshSidePanels(detail);
			try {
				const scripts = await api.listCharacterScripts(detail.character_id);
				const runnable = scripts.filter(
					(s) => s.enabled && !s.is_mvu_bundle && !s.is_mvu_zod && s.content.trim() !== ''
				);
				activeScripts = runnable;
				if (runnable.length > 0 || getLoadedCompat()) {
					await ensureCompatLoaded(detail.id);
					compatReady = true;
					syncScriptButtons();
					await emitIfCompatLoaded('chat_id_changed', String(detail.id));
				}
			} catch {
				activeScripts = [];
			}
			await scrollToBottom();
		} catch (err) {
			pageError = err instanceof ApiError ? err.message : '加载聊天失败';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		unsubCompat = compatReport.subscribe((s) => {
			compatSnap = s;
		});
		void loadChat();
		if (chatId && !Number.isNaN(chatId)) {
			unsubJobs = subscribeJobs(chatId, (jobs) => {
				const prevCount = activeJobs.length;
				activeJobs = jobs;
				// Refresh state & memory when background jobs finish.
				if (prevCount > 0 && jobs.length === 0 && chat) {
					void refreshSidePanels(chat);
				}
			});
		}
	});

	async function copyCompatReport() {
		const txt = compatReport.formatAsText();
		try {
			await navigator.clipboard.writeText(txt);
			compatCopied = true;
			setTimeout(() => {
				compatCopied = false;
			}, 1500);
		} catch {
			pushCompatToast('warning', '复制失败，请检查剪贴板权限');
		}
	}

	onDestroy(() => {
		if (unsubCompat) unsubCompat();
		if (unsubJobs) unsubJobs();
		if (abortCtrl) abortCtrl.abort();
		if (flashTimer) clearTimeout(flashTimer);
		const compat = getLoadedCompat();
		if (compat?.unregisterIframe) {
			for (const sc of activeScripts) {
				compat.unregisterIframe(`script-${sc.id}`);
			}
		}
	});

	function speakerName(m: ChatMessage): string {
		if (m.role === 'user') return chat?.persona_name || 'User';
		if (m.role === 'assistant') return chat?.character_name || '角色';
		return '系统';
	}

	function toolSummaryLine(scratch: string, tools: ToolStep[]): string {
		const parts: string[] = [];
		if (tools.length > 0) {
			parts.push(...tools.map((t) => t.summary || t.name));
		}
		if (scratch.trim() && parts.length === 0) {
			parts.push('过程文字');
		}
		return parts.join(' · ');
	}

	async function saveChatTitle() {
		if (!chat || !titleDraft.trim()) {
			renamingTitle = false;
			return;
		}
		try {
			const res = await api.patchChat(chat.id, titleDraft.trim());
			chat = { ...chat, title: res.title };
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '修改标题失败');
		} finally {
			renamingTitle = false;
		}
	}

	async function switchSwipe(targetId: number) {
		if (generating) return;
		try {
			const updated = await api.selectMessage(targetId);
			chat = updated;
			await refreshSidePanels(updated);
			await refreshCompatIfLoaded(updated.id);
			await emitIfCompatLoaded('message_swiped', Math.max(0, updated.messages.length - 1));
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '切换 Swipe 失败');
		}
	}

	function startEdit(m: ChatMessage) {
		editingMsgId = m.id;
		editContent = m.content;
	}

	async function saveEdit(msgId: number) {
		if (!chat) return;
		savingEdit = true;
		try {
			const updated = await api.patchMessage(msgId, editContent);
			chat = {
				...chat,
				messages: chat.messages.map((m) => (m.id === msgId ? updated : m))
			};
			editingMsgId = null;
			await refreshSidePanels(chat);
			await refreshCompatIfLoaded(chat.id);
			await emitIfCompatLoaded('message_edited', updated.floor);
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '保存消息失败');
		} finally {
			savingEdit = false;
		}
	}

	async function removeMessage(m: ChatMessage) {
		if (!chat) return;
		if (!confirm(`确定删除 #${m.floor} 消息及其后续分支吗？`)) return;
		try {
			await api.deleteMessage(m.id);
			const fresh = await api.getChat(chat.id);
			chat = fresh;
			await refreshSidePanels(fresh);
			await refreshCompatIfLoaded(fresh.id);
			await emitIfCompatLoaded('message_deleted', m.floor);
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '删除消息失败');
		}
	}

	async function loadRuns(msgId: number) {
		if (runsByMsg[msgId]) {
			const next = { ...runsByMsg };
			delete next[msgId];
			runsByMsg = next;
			return;
		}
		runsByMsg = { ...runsByMsg, [msgId]: 'loading' };
		try {
			const runs = await api.getMessageRuns(msgId);
			runsByMsg = { ...runsByMsg, [msgId]: runs };
		} catch {
			const next = { ...runsByMsg };
			delete next[msgId];
			runsByMsg = next;
		}
	}

	function resetStreamState() {
		stepTexts = {};
		stepOrder = [];
		streamScratches = [];
		streamTools = [];
		streamError = '';
		polishDraftText = '';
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
		triggerFlash(newText, polishTargetId);
	}

	async function runSSEStream(
		mode: 'send' | 'regenerate' | 'polish',
		endpoint: string,
		body: unknown,
		optimisticUserText?: string,
		targetMsgForPolish?: ChatMessage
	) {
		if (!chat || generating) return;

		generating = true;
		streamMode = mode;
		polishTargetId = targetMsgForPolish ? targetMsgForPolish.id : null;
		resetStreamState();
		if (targetMsgForPolish) {
			polishDraftText = targetMsgForPolish.content;
		}

		const prevMessages = chat.messages;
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
				swipe: { index: 1, total: 1, siblings: [] }
			};
			chat = { ...chat, messages: [...prevMessages, tempUser] };
		}

		abortCtrl = new AbortController();
		await scrollToBottom();
		void emitIfCompatLoaded('generation_started', mode);
		if (optimisticUserText !== undefined) {
			void emitIfCompatLoaded('message_sent');
		}

		let receivedAnyEvent = false;
		try {
			for await (const ev of postSSE(endpoint, body, abortCtrl.signal)) {
				receivedAnyEvent = true;
				const data = (ev.data ?? {}) as Record<string, unknown>;
				switch (ev.event) {
					case 'delta': {
						const step = typeof data.step === 'number' ? data.step : 1;
						const txt = typeof data.text === 'string' ? data.text : '';
						if (!stepOrder.includes(step)) {
							stepOrder = [...stepOrder, step];
						}
						stepTexts = { ...stepTexts, [step]: (stepTexts[step] ?? '') + txt };
						await scrollToBottom();
						break;
					}
					case 'scratch': {
						const step = typeof data.step === 'number' ? data.step : 1;
						const txt = typeof data.text === 'string' ? data.text : '';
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
						break;
					}
					case 'tool_call': {
						const summary =
							typeof data.summary === 'string' && data.summary
								? data.summary
								: String(data.name ?? 'tool_call');
						streamTools = [...streamTools, `调用：${summary}`];
						break;
					}
					case 'tool_result': {
						const summary =
							typeof data.summary === 'string' && data.summary
								? data.summary
								: String(data.name ?? 'tool_result');
						streamTools = [...streamTools, `结果：${summary}`];
						break;
					}
					case 'draft_edit': {
						const oldStr = typeof data.old === 'string' ? data.old : '';
						const newStr = typeof data.new === 'string' ? data.new : '';
						if (oldStr) applyDraftEdit(oldStr, newStr);
						break;
					}
					case 'done': {
						const saved = data.message as ChatMessage | undefined;
						if (saved && flashText) {
							flashMsgId = saved.id;
						}
						const fresh = await api.getChat(chat.id);
						chat = fresh;
						await refreshSidePanels(fresh);
						await refreshCompatIfLoaded(fresh.id);
						await emitIfCompatLoaded('generation_ended', saved?.content ?? '');
						await emitIfCompatLoaded(
							'message_received',
							saved?.floor ?? Math.max(0, fresh.messages.length - 1)
						);
						resetStreamState();
						await scrollToBottom();
						break;
					}
					case 'error': {
						streamError =
							typeof data.error === 'string' && data.error ? data.error : '生成过程中发生错误';
						break;
					}
				}
			}
		} catch (err) {
			if (err instanceof DOMException && err.name === 'AbortError') {
				if (!receivedAnyEvent && optimisticUserText !== undefined) {
					chat = { ...chat, messages: prevMessages };
				}
				const fresh = await api.getChat(chat.id);
				chat = fresh;
				resetStreamState();
			} else {
				if (!receivedAnyEvent && optimisticUserText !== undefined) {
					chat = { ...chat, messages: prevMessages };
					inputText = optimisticUserText;
				}
				streamError = err instanceof ApiError ? err.message : '请求失败';
			}
		} finally {
			generating = false;
			abortCtrl = null;
			streamMode = null;
			polishTargetId = null;
		}
	}

	function handleSend() {
		if (!chat || generating) return;
		const text = inputText.trim();
		if (!text) return;
		inputText = '';
		lastRetryAction = () => {
			if (!chat) return;
			void runSSEStream('send', `/api/chats/${chat.id}/send`, { text }, text);
		};
		void runSSEStream('send', `/api/chats/${chat.id}/send`, { text }, text);
	}

	function handleRegenerate() {
		if (!chat || generating) return;
		lastRetryAction = () => {
			if (!chat) return;
			void runSSEStream('regenerate', `/api/chats/${chat.id}/regenerate`, undefined);
		};
		void runSSEStream('regenerate', `/api/chats/${chat.id}/regenerate`, undefined);
	}

	function openPolishBox(m: ChatMessage, mode: 'polish' | 'fix') {
		if (promptMsgId === m.id && promptMode === mode) {
			promptMsgId = null;
			return;
		}
		promptMsgId = m.id;
		promptMode = mode;
		promptInstruction = '';
	}

	function handlePolish(m: ChatMessage, mode: 'polish' | 'fix', instruction = '') {
		if (!chat || generating) return;
		if (mode === 'fix' && !instruction.trim()) return;
		promptMsgId = null;
		promptInstruction = '';
		const body = { mode, instruction: instruction.trim() };
		lastRetryAction = () => {
			void runSSEStream('polish', `/api/messages/${m.id}/polish`, body, undefined, m);
		};
		void runSSEStream('polish', `/api/messages/${m.id}/polish`, body, undefined, m);
	}

	function stopGeneration() {
		if (abortCtrl) abortCtrl.abort();
	}

	function handleInputKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			handleSend();
		}
	}
</script>

<div class="chat-layout">
	{#if compatToasts.length > 0}
		<div class="toast-stack" role="status" aria-live="polite">
			{#each compatToasts as t (t.id)}
				<div class={`toast-item toast-${t.level}`}>{t.message}</div>
			{/each}
		</div>
	{/if}
	<div class="chat-main">
		<header class="chat-header">
			<div class="header-left">
				{#if chat}
					<a class="back-link" href={`/characters/${chat.character_id}`}>← 角色</a>
					{#if renamingTitle}
						<form
							class="rename-form"
							onsubmit={(e) => {
								e.preventDefault();
								void saveChatTitle();
							}}
						>
							<input type="text" bind:value={titleDraft} />
							<button type="submit" class="small">保存</button>
							<button type="button" class="small" onclick={() => (renamingTitle = false)}>取消</button>
						</form>
					{:else}
						<button
							type="button"
							class="ghost title-btn"
							onclick={() => {
								if (!chat) return;
								titleDraft = chat.title;
								renamingTitle = true;
							}}
							title="点击重命名聊天"
						>
							<strong>{chat.title}</strong>
						</button>
					{/if}
					<span class="badge">{chat.persona_name}</span>
				{:else}
					<strong>聊天</strong>
				{/if}

				{#if jobIndicatorText}
					<span class="job-pill" aria-live="polite">
						<span class="spinner"></span>
						<span>{jobIndicatorText}</span>
					</span>
				{/if}
			</div>

			<button type="button" class="drawer-toggle" onclick={() => (drawerOpen = !drawerOpen)}>
				{drawerOpen ? '关闭面板' : '状态 / 记忆'}
			</button>
		</header>

		{#if pageError}
			<div class="pad">
				<div class="error-banner">{pageError}</div>
			</div>
		{:else if loading}
			<div class="pad muted">正在加载对话…</div>
		{:else if chat}
			<div class="messages" bind:this={messagesEl}>
				{#each chat.messages as msg, msgIdx (msg.id)}
					{@const depth = chat.messages.length - 1 - msgIdx}
					{@const isLastAI = lastMessage?.id === msg.id && msg.role === 'assistant'}
					{@const isPolishingThis =
						generating && streamMode === 'polish' && polishTargetId === msg.id}
					{@const summaryLine = toolSummaryLine(msg.scratch, msg.tool_steps)}
					<article class="msg {msg.role}" class:flash-updated={flashMsgId === msg.id && Boolean(flashText)}>
						<div class="msg-head">
							<div class="msg-meta">
								<span class="floor">#{msg.floor}</span>
								<strong>{speakerName(msg)}</strong>
								{#if msg.swipe.total > 1}
									<span class="swipe-ctrl">
										<button
											type="button"
											class="ghost small"
											disabled={generating || msg.swipe.index <= 1}
											onclick={() => switchSwipe(msg.swipe.siblings[msg.swipe.index - 2])}
											aria-label="上一条 Swipe"
										>
											‹
										</button>
										<span>{msg.swipe.index}/{msg.swipe.total}</span>
										<button
											type="button"
											class="ghost small"
											disabled={generating || msg.swipe.index >= msg.swipe.total}
											onclick={() => switchSwipe(msg.swipe.siblings[msg.swipe.index])}
											aria-label="下一条 Swipe"
										>
											›
										</button>
									</span>
								{/if}
							</div>

							<div class="msg-actions">
								{#if msg.id > 0 && !generating}
									<button type="button" class="ghost small" onclick={() => startEdit(msg)}>
										编辑
									</button>
									{#if msg.floor > 0}
										<button
											type="button"
											class="ghost small danger-text"
											onclick={() => removeMessage(msg)}
										>
											删除
										</button>
									{/if}
								{/if}
							</div>
						</div>

						{#if msg.role === 'assistant' && (summaryLine || msg.id > 0)}
							<details class="tool-fold">
								<summary>{summaryLine || '运行详情'}</summary>
								<div class="tool-fold-body">
									{#if msg.scratch.trim()}
										<div class="scratch-block">
											<span class="badge">过程文字</span>
											<p>{msg.scratch}</p>
										</div>
									{/if}
									{#if msg.tool_steps.length > 0}
										<ul class="tool-list">
											{#each msg.tool_steps as step}
												<li>{step.summary || step.name}</li>
											{/each}
										</ul>
									{/if}
									{#if msg.id > 0}
										<div class="runs-wrap">
											<button type="button" class="small" onclick={() => loadRuns(msg.id)}>
												{runsByMsg[msg.id] ? '收起运行详情' : '运行详情'}
											</button>
											{#if runsByMsg[msg.id] === 'loading'}
												<span class="muted">加载中…</span>
											{:else if Array.isArray(runsByMsg[msg.id])}
												{@const runList = runsByMsg[msg.id] as AgentRun[]}
												<div class="runs-list">
													{#each runList as run (run.id)}
														<div class="run-card">
															<div class="run-top">
																<span class="badge accent">{run.kind}</span>
																<span class="badge">{run.status}</span>
																{#if !run.steps || (run.kind !== 'turn' && run.kind !== 'state_extract')}
																	<span class="muted">
																		输入 {run.usage.input} · 缓存命中 {run.usage.cache_read} · 输出 {run.usage.output} · 推理 {run.usage.reasoning}
																	</span>
																{/if}
															</div>
															{#if run.error}
																<div class="err-inline">{run.error}</div>
															{/if}
															{#if run.steps}
																<RunDetails {run} />
															{/if}
														</div>
													{:else}
														<span class="muted">这条消息没有运行记录</span>
													{/each}
												</div>
											{/if}
										</div>
									{/if}
								</div>
							</details>
						{/if}

						{#if editingMsgId === msg.id}
							<div class="edit-box">
								<textarea rows="5" bind:value={editContent}></textarea>
								<div class="row-actions">
									<button
										type="button"
										class="primary small"
										disabled={savingEdit}
										onclick={() => saveEdit(msg.id)}
									>
										{savingEdit ? '保存中…' : '保存'}
									</button>
									<button type="button" class="small" onclick={() => (editingMsgId = null)}>
										取消
									</button>
								</div>
							</div>
						{:else if isPolishingThis}
							<pre class="streaming-pre">{polishDraftText}</pre>
						{:else}
							{@const segments = runDisplayPipeline(msg.content, {
								role: msg.role,
								isStreaming: false,
								depth,
								macros: {
									charName: chat.display?.char_name ?? chat.character_name,
									userName: chat.display?.user_name ?? chat.persona_name
								},
								footerWidget: chat.display?.footer_widget ?? '',
								regexes: chat.display?.regex ?? []
							})}
							<div class="msg-segments">
								{#each segments as seg}
									{#if seg.kind === 'html'}
										<div class="shadow-host" use:shadowHtml={seg.html}></div>
									{:else}
										<FrameBlock
											frame={seg.frame}
											chatId={chat.id}
											floor={msg.floor}
											{depth}
											renderDepth={chat.display?.render_depth ?? 5}
											charAvatar={chat.character_avatar}
										/>
									{/if}
								{/each}
							</div>
						{/if}

						{#if isLastAI && !generating && msg.id > 0}
							<div class="last-ai-actions">
								{#if msg.floor > 0}
									<button type="button" class="small" onclick={handleRegenerate}>重新生成</button>
								{/if}
								<button type="button" class="small" onclick={() => openPolishBox(msg, 'polish')}>
									润色
								</button>
								<button type="button" class="small" onclick={() => openPolishBox(msg, 'fix')}>
									修改…
								</button>
							</div>
							{#if promptMsgId === msg.id}
								<form
									class="fix-form"
									onsubmit={(e) => {
										e.preventDefault();
										handlePolish(msg, promptMode, promptInstruction);
									}}
								>
									<input
										type="text"
										bind:value={promptInstruction}
										placeholder={promptMode === 'polish'
											? '可选：例如 节奏更紧凑、少用比喻'
											: '例如：第二段他的名字写错了'}
										required={promptMode === 'fix'}
									/>
									<button
										type="submit"
										class="primary small"
										disabled={promptMode === 'fix' && !promptInstruction.trim()}
									>
										{promptMode === 'polish' ? '开始润色' : '提交修改'}
									</button>
									<button type="button" class="small" onclick={() => (promptMsgId = null)}>
										取消
									</button>
								</form>
							{/if}
						{/if}
					</article>
				{/each}

				{#if (generating && streamMode !== 'polish') || streamError}
					<article class="msg assistant draft-msg">
						<div class="msg-head">
							<div class="msg-meta">
								<span class="badge accent">草稿</span>
								<strong>{chat.character_name}</strong>
							</div>
						</div>

						{#if streamScratches.length > 0 || streamTools.length > 0}
							<details class="tool-fold" open>
								<summary>
									过程文字与工具步骤（{streamTools.length} 步）
								</summary>
								<div class="tool-fold-body">
									{#each streamScratches as sc}
										<div class="scratch-block">
											<span class="badge">过程文字</span>
											<p>{sc}</p>
										</div>
									{/each}
									{#if streamTools.length > 0}
										<ul class="tool-list">
											{#each streamTools as line}
												<li>{line}</li>
											{/each}
										</ul>
									{/if}
								</div>
							</details>
						{/if}

						{#if draftCombinedText}
							<pre class="streaming-pre">{draftCombinedText}</pre>
						{:else if generating}
							<div class="muted">正在思考与生成…</div>
						{/if}

						{#if streamError}
							<div class="error-banner stream-err">
								<span>{streamError}</span>
								{#if lastRetryAction}
									<button
										type="button"
										class="small"
										onclick={() => {
											streamError = '';
											lastRetryAction?.();
										}}
									>
										重试
									</button>
								{/if}
							</div>
						{/if}
					</article>
				{/if}
			</div>

			{#if compatReady && activeScripts.length > 0}
				<div class="hidden-scripts" aria-hidden="true">
					{#each activeScripts as sc (sc.id)}
						<iframe
							title={sc.name || `Card script ${sc.id}`}
							style="display:none;width:0;height:0;border:0;"
							srcdoc={buildHiddenScriptSrcdoc(sc)}
						></iframe>
					{/each}
				</div>
			{/if}

			{#if scriptButtons.length > 0}
				<div class="script-buttons-bar">
					{#each scriptButtons as btn (`${btn.ownerId}:${btn.name}`)}
						<button
							type="button"
							class="secondary small"
							onclick={() => void getLoadedCompat()?.triggerScriptButton?.(btn.ownerId, btn.name)}
						>
							{btn.name}
						</button>
					{/each}
				</div>
			{/if}

			<footer class="composer">
				<!-- id="send_textarea" / "send_but" match SillyTavern so card scripts can fill and send. -->
				<textarea
					id="send_textarea"
					rows="2"
					bind:value={inputText}
					disabled={generating}
					placeholder="输入消息…（Enter 发送，Shift+Enter 换行）"
					onkeydown={handleInputKeydown}
				></textarea>
				<div class="composer-btns">
					{#if generating}
						<button type="button" class="danger" onclick={stopGeneration}>停止</button>
					{:else}
						<button
							id="send_but"
							type="button"
							class="primary"
							disabled={!inputText.trim()}
							onclick={handleSend}
						>
							发送
						</button>
					{/if}
				</div>
			</footer>
		{/if}
	</div>

	<aside class="side-panel" class:open={drawerOpen} aria-label="状态与记忆面板">
		<div class="side-head">
			<strong>{sideTab === 'state' ? '状态与记忆' : '兼容性'}</strong>
			<button type="button" class="ghost small drawer-close" onclick={() => (drawerOpen = false)}>
				✕
			</button>
		</div>

		<div class="side-tabs" role="tablist">
			<button
				type="button"
				role="tab"
				aria-selected={sideTab === 'state'}
				class:active={sideTab === 'state'}
				onclick={() => (sideTab = 'state')}
			>
				状态与记忆
			</button>
			<button
				type="button"
				role="tab"
				aria-selected={sideTab === 'compat'}
				class:active={sideTab === 'compat'}
				onclick={() => (sideTab = 'compat')}
			>
				兼容性{#if compatIssueCount > 0} ({compatIssueCount}){/if}
			</button>
		</div>

		{#if sideTab === 'state'}
			{#if stateData}
				<section class="side-section">
					<h3>状态</h3>
					<pre class="state-pre">{stateData.view || '（空）'}</pre>
				</section>
			{/if}

			<section class="side-section">
				<div class="mem-head">
					<h3>记忆</h3>
					{#if memoryData?.latest?.pending}
						<span class="badge warn">待合并</span>
					{/if}
				</div>

				{#if memoryData?.effective}
					{@const doc = memoryData.effective.document}
					{#if doc.abstract}
						<div class="mem-block">
							<strong>摘要</strong>
							<p>{doc.abstract}</p>
						</div>
					{/if}
					{#if doc.profiles?.length}
						<div class="mem-block">
							<strong>人物档案</strong>
							<ul>
								{#each doc.profiles as p}
									<li><strong>{p.name}</strong>：{p.traits}</li>
								{/each}
							</ul>
						</div>
					{/if}
					{#if doc.relationships?.length}
						<div class="mem-block">
							<strong>人物关系</strong>
							<ul>
								{#each doc.relationships as r}
									<li>{r.a} 与 {r.b}：{r.relation}</li>
								{/each}
							</ul>
						</div>
					{/if}
					{#if doc.timeline?.length}
						<div class="mem-block">
							<strong>时间线大纲</strong>
							<ul>
								{#each doc.timeline as ch}
									{#each ch.entries as e}
										<li>
											{#if ch.chapter}[{ch.chapter}] {/if}{e.summary}（#{e.from}–#{e.to}）
										</li>
									{/each}
								{/each}
							</ul>
						</div>
					{/if}
					{#if doc.items?.length}
						<div class="mem-block">
							<strong>道具汇总</strong>
							<ul>
								{#each doc.items as it}
									<li>
										{it.name}{#if it.holder}（{it.holder}）{/if}{#if it.note}：{it.note}{/if}
									</li>
								{/each}
							</ul>
						</div>
					{/if}
				{:else}
					<p class="muted">尚无已生效的压缩记忆。</p>
				{/if}

				{#if memoryData?.latest?.pending}
					<details class="pending-details">
						<summary>查看最新待合并记忆</summary>
						<pre class="state-pre">{memoryData.latest.formatted || memoryData.latest.document.abstract}</pre>
					</details>
				{/if}
			</section>
		{:else}
			<section class="side-section compat-panel">
				<div class="compat-actions">
					<button type="button" class="secondary small" onclick={copyCompatReport}>
						{compatCopied ? '已复制' : '复制为文本'}
					</button>
					{#if compatIssueCount > 0}
						<button type="button" class="ghost small" onclick={() => compatReport.reset()}>
							清空
						</button>
					{/if}
				</div>

				{#if compatIssueCount === 0}
					<p class="muted">当前会话未记录到兼容性问题。</p>
				{:else}
					<div class="compat-block">
						<h4>未实现 API ({compatSnap.unimplemented.length})</h4>
						{#if compatSnap.unimplemented.length === 0}
							<p class="muted">（无）</p>
						{:else}
							<ul class="compat-list">
								{#each compatSnap.unimplemented as item (`${item.card}:${item.api}`)}
									<li>
										<code>{item.api}</code>
										<span class="muted">({item.card}) ×{item.count}</span>
									</li>
								{/each}
							</ul>
						{/if}
					</div>

					<div class="compat-block">
						<h4>脚本 / iframe 错误 ({compatSnap.errors.length})</h4>
						{#if compatSnap.errors.length === 0}
							<p class="muted">（无）</p>
						{:else}
							<ul class="compat-list">
								{#each compatSnap.errors as err, idx (idx)}
									<li>
										<div>
											<strong>[{err.time}] {err.source}</strong>
											{#if err.floor !== undefined}<span class="muted"> #{err.floor}</span>{/if}
										</div>
										<div class="err-msg">{err.message}</div>
										{#if err.stack}
											<details class="pending-details">
												<summary>堆栈</summary>
												<pre class="state-pre">{err.stack}</pre>
											</details>
										{/if}
									</li>
								{/each}
							</ul>
						{/if}
					</div>

					<div class="compat-block">
						<h4>写回失败 ({compatSnap.writeFailures.length})</h4>
						{#if compatSnap.writeFailures.length === 0}
							<p class="muted">（无）</p>
						{:else}
							<ul class="compat-list">
								{#each compatSnap.writeFailures as wf, idx (idx)}
									<li>
										<div><strong>[{wf.time}] {wf.op}</strong></div>
										<div class="err-msg">{wf.message}</div>
									</li>
								{/each}
							</ul>
						{/if}
					</div>
				{/if}
			</section>
		{/if}
	</aside>
</div>

<style>
	.chat-layout {
		display: flex;
		flex: 1;
		min-height: 0;
		height: 100%;
		position: relative;
	}
	.chat-main {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		height: 100%;
	}
	.chat-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		padding: 10px 16px;
		background: var(--surface);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}
	.header-left {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
		min-width: 0;
	}
	.back-link {
		font-size: 13px;
	}
	.title-btn {
		padding: 2px 6px;
	}
	.rename-form {
		display: flex;
		align-items: center;
		gap: 4px;
	}
	.rename-form input {
		width: 180px;
		padding: 3px 8px;
	}
	.job-pill {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 2px 10px;
		border-radius: 999px;
		font-size: 12px;
		background: var(--accent-soft);
		color: var(--accent-hover);
	}
	.drawer-toggle {
		display: none;
	}
	.pad {
		padding: 16px;
	}
	.messages {
		flex: 1;
		overflow-y: auto;
		padding: 16px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.msg {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: 12px 14px;
	}
	.msg.user {
		background: var(--surface-2);
		border-color: rgba(124, 110, 246, 0.35);
	}
	.msg.draft-msg {
		border-style: dashed;
		border-color: var(--accent);
	}
	.msg.flash-updated {
		border-color: var(--accent-hover);
		box-shadow: 0 0 0 2px var(--accent-soft);
	}
	.streaming-pre {
		margin: 0;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: inherit;
		font-size: 14px;
		line-height: 1.6;
	}
	.msg-segments {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.shadow-host {
		display: block;
		width: 100%;
	}
	.msg-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		margin-bottom: 8px;
	}
	.msg-meta {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.floor {
		font-size: 12px;
		color: var(--text-muted);
		font-family: var(--font-mono);
	}
	.swipe-ctrl {
		display: inline-flex;
		align-items: center;
		gap: 2px;
		font-size: 12px;
		color: var(--text-muted);
	}
	.msg-actions {
		display: flex;
		align-items: center;
		gap: 4px;
	}
	button.small {
		padding: 2px 8px;
		font-size: 12px;
	}
	.danger-text {
		color: var(--danger);
	}
	.tool-fold {
		margin-bottom: 10px;
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: 6px 10px;
		font-size: 13px;
	}
	.tool-fold summary {
		cursor: pointer;
		color: var(--text-muted);
	}
	.tool-fold-body {
		margin-top: 8px;
		padding-top: 8px;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.scratch-block p {
		margin: 4px 0 0;
		color: var(--text-muted);
		white-space: pre-wrap;
	}
	.tool-list {
		margin: 0;
		padding-left: 18px;
		color: var(--text-muted);
	}
	.runs-wrap {
		display: flex;
		flex-direction: column;
		gap: 8px;
		align-items: flex-start;
	}
	.runs-list {
		width: 100%;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.run-card {
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: 8px;
		font-size: 12px;
	}
	.run-top {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
	}
	.err-inline {
		color: #f8a7b2;
		margin-top: 4px;
	}
	.edit-box {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.row-actions,
	.last-ai-actions,
	.fix-form {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		align-items: center;
	}
	.last-ai-actions {
		margin-top: 10px;
		padding-top: 8px;
		border-top: 1px solid var(--border);
	}
	.fix-form {
		margin-top: 8px;
	}
	.fix-form input {
		flex: 1;
		min-width: 200px;
	}
	.stream-err {
		margin-top: 10px;
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}
	.composer {
		display: flex;
		gap: 10px;
		align-items: flex-end;
		padding: 12px 16px;
		background: var(--surface);
		border-top: 1px solid var(--border);
		flex-shrink: 0;
	}
	.composer textarea {
		flex: 1;
		resize: vertical;
		min-height: 44px;
		max-height: 180px;
	}
	.composer-btns {
		display: flex;
		gap: 6px;
	}
	.hidden-scripts {
		display: none;
	}
	.script-buttons-bar {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		padding: 8px 16px 0;
		background: var(--surface);
		border-top: 1px solid var(--border);
	}
	.toast-stack {
		position: fixed;
		top: 14px;
		right: 16px;
		z-index: 60;
		display: flex;
		flex-direction: column;
		gap: 8px;
		max-width: 340px;
	}
	.toast-item {
		padding: 8px 12px;
		border-radius: var(--radius-sm);
		background: var(--surface);
		border: 1px solid var(--border);
		box-shadow: 0 6px 18px rgba(0, 0, 0, 0.35);
		font-size: 13px;
	}
	.toast-error {
		border-color: var(--danger);
	}
	.toast-warning {
		border-color: var(--warn);
	}
	.side-panel {
		width: 320px;
		flex-shrink: 0;
		background: var(--surface);
		border-left: 1px solid var(--border);
		overflow-y: auto;
		padding: 14px;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.side-head {
		display: none;
		align-items: center;
		justify-content: space-between;
	}
	.side-section h3 {
		margin: 0 0 8px;
		font-size: 14px;
	}
	.mem-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: 8px;
	}
	.mem-head h3 {
		margin: 0;
	}
	.state-pre {
		margin: 0;
		padding: 10px;
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		font-family: var(--font-mono);
		font-size: 12px;
		white-space: pre-wrap;
		word-break: break-word;
	}
	.mem-block {
		margin-bottom: 10px;
		font-size: 13px;
	}
	.mem-block p {
		margin: 4px 0 0;
		color: var(--text-muted);
	}
	.mem-block ul {
		margin: 4px 0 0 16px;
		padding: 0;
		color: var(--text-muted);
	}
	.pending-details {
		margin-top: 10px;
		font-size: 13px;
	}
	.pending-details summary {
		cursor: pointer;
		color: var(--warn);
		margin-bottom: 6px;
	}
	.side-tabs {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 4px;
		background: var(--bg);
		padding: 4px;
		border-radius: var(--radius-sm);
		border: 1px solid var(--border);
	}
	.side-tabs button {
		padding: 6px 8px;
		font-size: 13px;
		background: transparent;
		border: none;
		color: var(--text-muted);
		border-radius: 4px;
		cursor: pointer;
	}
	.side-tabs button.active {
		background: var(--surface);
		color: var(--text);
		font-weight: 600;
	}
	.compat-actions {
		display: flex;
		gap: 8px;
		align-items: center;
		margin-bottom: 12px;
	}
	.compat-block {
		margin-bottom: 14px;
	}
	.compat-block h4 {
		margin: 0 0 6px;
		font-size: 13px;
	}
	.compat-list {
		margin: 0;
		padding-left: 16px;
		font-size: 12px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.err-msg {
		color: var(--danger);
		word-break: break-word;
	}

	@keyframes editFlash {
		0% {
			background: rgba(124, 110, 246, 0.48);
			color: #fff;
		}
		100% {
			background: transparent;
			color: inherit;
		}
	}

	:global(.md-body mark.diff-flash) {
		border-radius: 3px;
		padding: 0 2px;
		background: transparent;
		color: inherit;
		animation: editFlash 2s ease-out forwards;
	}

	@media (max-width: 960px) {
		.drawer-toggle {
			display: inline-flex;
		}
		.side-panel {
			position: fixed;
			top: 0;
			right: 0;
			bottom: 0;
			z-index: 40;
			transform: translateX(100%);
			transition: transform 0.2s ease;
			box-shadow: -8px 0 24px rgba(0, 0, 0, 0.5);
		}
		.side-panel.open {
			transform: translateX(0);
		}
		.side-head {
			display: flex;
		}
	}
</style>
