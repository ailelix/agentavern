<script lang="ts">
	import type { Snippet } from 'svelte';
	import BreakdownBar from '../../components/BreakdownBar.svelte';
	import Icon from '../../components/Icon.svelte';
	import Modal from '../../components/Modal.svelte';
	import { formatCostWithSource } from '../../format.ts';
	import { formatDateTime, formatNumber, t } from '../../i18n/index.ts';
	import { sumTokenUsage } from '../../lib/tokenBreakdown.ts';
	import { registerMessageElementIfLoaded } from '../../lib/display/compatLoader.ts';
	import FrameBlock from '../../lib/display/FrameBlock.svelte';
	import {
		hasInlineStyleTag,
		runDisplayPipeline,
		type DisplayPTRender
	} from '../../lib/display/pipeline.ts';
	import { lightHtml, shadowHtml } from '../../lib/display/shadow.ts';
	import type { ChatDetail, ChatMessage } from '../../lib/types.ts';
	import { appearance, settingsStore } from '../../stores/settings.svelte.ts';
	import DraftText from './DraftText.svelte';
	import type { EditFrame } from './draftEditPlayer.ts';
	import InlinePrompt from './InlinePrompt.svelte';
	import ProcessFold from './ProcessFold.svelte';
	import StatsLine from './StatsLine.svelte';

	interface Props {
		msg: ChatMessage;
		chat: ChatDetail;
		depth: number;
		isLastMessage: boolean;
		generating: boolean;
		isPolishing: boolean;
		polishDraftText: string;
		liveTools?: string[];
		/** While this message is being regenerated in place: replaces the body, keeps header/footer. */
		live?: Snippet;
		editFrame: EditFrame | null;
		editing: boolean;
		savingEdit: boolean;
		ptRender?: DisplayPTRender;
		refreshVersion?: number;
		isEraCard?: boolean;
		eraStat?: unknown;
		promptMode: 'polish' | 'fix' | null;
		oncopy: () => void;
		onstartEdit: () => void;
		onsaveEdit: (content: string) => void;
		oncancelEdit: () => void;
		ondelete: () => void;
		onbranch: () => void;
		onregenerate: (type: 'swipe' | 'regenerate') => void;
		onopenPrompt: (mode: 'polish' | 'fix') => void;
		onsubmitPrompt: (mode: 'polish' | 'fix', instruction: string) => void;
		oncancelPrompt: () => void;
		onopenRuns: () => void;
		onswitchSwipe: (targetId: number) => void;
	}

	let {
		msg,
		chat,
		depth,
		isLastMessage,
		generating,
		isPolishing,
		polishDraftText,
		liveTools = [],
		live,
		editFrame,
		editing,
		savingEdit,
		ptRender,
		refreshVersion = 0,
		isEraCard = false,
		eraStat,
		promptMode,
		oncopy,
		onstartEdit,
		onsaveEdit,
		oncancelEdit,
		ondelete,
		onbranch,
		onregenerate,
		onopenPrompt,
		onsubmitPrompt,
		oncancelPrompt,
		onopenRuns,
		onswitchSwipe
	}: Props = $props();

	let editDraft = $state('');
	let touchActionsOpen = $state(false);
	let breakdownOpen = $state(false);
	let hiddenExpanded = $state(false);
	let articleEl: HTMLElement | undefined = $state();

	$effect(() => {
		if (editing) {
			editDraft = msg.content;
		}
	});

	$effect(() => {
		if (!msg.is_hidden) {
			hiddenExpanded = false;
		}
	});

	$effect(() => {
		const el = articleEl;
		const floor = msg.floor;
		const msgId = msg.id;
		if (!el || msgId <= 0) return;
		registerMessageElementIfLoaded(floor, el);
		return () => {
			registerMessageElementIfLoaded(floor, null);
		};
	});

	let speaker = $derived(
		msg.role === 'user'
			? chat.persona_name || 'User'
			: msg.role === 'assistant'
				? chat.character_name
				: t('chat.systemName')
	);

	let renderDepth = $derived(settingsStore.data.render_depth || chat.display?.render_depth || 5);

	// Swipes live on the last reply. Going right past the last swipe regenerates a new one,
	// which the greeting (#0) can't do: its swipes are the card's alternate greetings, created
	// with the chat, so it only shows arrows when the card has some.
	let canRegenerateSwipe = $derived(msg.floor > 0 && msg.id > 0);
	let showSwipe = $derived(
		isLastMessage &&
			msg.role === 'assistant' &&
			(msg.swipe.total > 1 || canRegenerateSwipe || Boolean(live))
	);
	let atLastSwipe = $derived(msg.swipe.index >= msg.swipe.total);

	function swipeNext() {
		if (atLastSwipe) {
			if (canRegenerateSwipe) onregenerate('swipe');
			return;
		}
		onswitchSwipe(msg.swipe.siblings[msg.swipe.index]);
	}

	let showRegenerate = $derived(
		isLastMessage &&
			!generating &&
			msg.id > 0 &&
			(msg.role === 'user' || (msg.role === 'assistant' && msg.floor > 0))
	);

	let isHiddenCollapsed = $derived(
		Boolean(msg.is_hidden) && !hiddenExpanded && !editing && !isPolishing && !live
	);

	let segments = $derived.by(() => {
		void refreshVersion;
		if (editing || isPolishing || live || isHiddenCollapsed) return [];
		return runDisplayPipeline(msg.content, {
			role: msg.role,
			isStreaming: false,
			depth,
			macros: {
				charName: chat.display?.char_name ?? chat.character_name,
				userName: chat.display?.user_name ?? chat.persona_name
			},
			footerWidget: chat.display?.footer_widget ?? '',
			regexes: chat.display?.regex ?? [],
			ptRender,
			isEraCard,
			eraStat
		});
	});

	function handleMessageClick(e: MouseEvent) {
		if (window.matchMedia('(hover: hover)').matches) return;
		const el = e.target as HTMLElement | null;
		if (el?.closest('button, a, input, textarea, select, summary, iframe, details')) return;
		touchActionsOpen = !touchActionsOpen;
	}
</script>

<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<article
	bind:this={articleEl}
	class="msg mes"
	class:user={msg.role === 'user'}
	class:is-hidden={Boolean(msg.is_hidden)}
	class:is-hidden-collapsed={isHiddenCollapsed}
	class:actions-open={touchActionsOpen}
	data-mesid={msg.floor}
	mesid={msg.floor}
	is_user={String(msg.role === 'user')}
	is_system={String(msg.role === 'system')}
	is_hidden={String(Boolean(msg.is_hidden))}
	onclick={handleMessageClick}
>
	<div class="mes_block">
		<div class="meta-row">
			<div class="meta-left">
				{#if appearance.avatarShape !== 'hidden'}
					<div class="avatar" class:square={appearance.avatarShape === 'square'}>
						{#if msg.role === 'assistant' && chat.character_avatar}
							<img src={chat.character_avatar} alt={speaker} />
						{:else if msg.role === 'user' && chat.persona_avatar}
							<img src={chat.persona_avatar} alt={speaker} />
						{:else}
							<span>{speaker.slice(0, 1).toUpperCase()}</span>
						{/if}
					</div>
				{/if}
				<strong class="speaker">{speaker}</strong>
				{#if appearance.stats.floor}
					<span class="meta-dim muted">#{msg.floor}</span>
				{/if}
				{#if appearance.stats.timestamp && msg.created_at}
					<span class="meta-dim muted">{formatDateTime(msg.created_at)}</span>
				{/if}
				{#if msg.role === 'assistant' && !editing && !live && !isHiddenCollapsed}
					<StatsLine metrics={msg.metrics} charCount={msg.content.length} />
				{/if}
				{#if msg.is_hidden}
					<span class="hidden-badge">{t('chat.hiddenBadge')}</span>
					<button
						type="button"
						class="hidden-toggle"
						onclick={(e) => {
							e.stopPropagation();
							hiddenExpanded = !hiddenExpanded;
						}}
					>
						{hiddenExpanded ? t('chat.hideMessageBody') : t('chat.showMessageBody')}
					</button>
				{/if}
			</div>

			{#if msg.id > 0 && !generating && !live}
				<div class="actions">
					<button type="button" class="act-btn" title={t('common.copy')} onclick={oncopy}>
						<Icon name="copy" size={14} />
					</button>
					<button type="button" class="act-btn" title={t('common.edit')} onclick={onstartEdit}>
						<Icon name="edit" size={14} />
					</button>
					<button type="button" class="act-btn" title={t('chat.actionBranch')} onclick={onbranch}>
						<Icon name="branch" size={14} />
					</button>
					{#if msg.role === 'assistant'}
						<button
							type="button"
							class="act-btn"
							title={t('chat.actionPolish')}
							onclick={() => onopenPrompt('polish')}
						>
							<Icon name="polish" size={14} />
						</button>
						<button
							type="button"
							class="act-btn"
							title={t('chat.actionFix')}
							onclick={() => onopenPrompt('fix')}
						>
							<Icon name="fix" size={14} />
						</button>
						<button
							type="button"
							class="act-btn"
							title={t('chat.actionDetails')}
							onclick={onopenRuns}
						>
							<Icon name="details" size={14} />
						</button>
						{#if msg.metrics}
							<button
								type="button"
								class="act-btn"
								title={t('chat.actionBreakdown')}
								aria-label={t('chat.actionBreakdown')}
								onclick={() => (breakdownOpen = true)}
							>
								<Icon name="usage" size={14} />
							</button>
						{/if}
					{/if}
					{#if showRegenerate}
						<button
							type="button"
							class="act-btn"
							title={t('chat.actionRegenerate')}
							onclick={() => onregenerate('regenerate')}
						>
							<Icon name="regenerate" size={14} />
						</button>
					{/if}
					{#if msg.floor > 0}
						<button
							type="button"
							class="act-btn danger"
							title={t('common.delete')}
							onclick={ondelete}
						>
							<Icon name="delete" size={14} />
						</button>
					{/if}
				</div>
			{/if}
		</div>

		{#if msg.role === 'assistant' && !live && !isHiddenCollapsed}
			<ProcessFold
				scratch={msg.scratch}
				toolSteps={msg.tool_steps}
				revisions={msg.revisions ?? []}
				onopenDetails={msg.id > 0 ? onopenRuns : undefined}
			/>
		{/if}
		{#if isPolishing && liveTools.length > 0}
			<div class="live-tools">
				{#each liveTools as line, i (i)}
					<div class="live-line muted">{line}</div>
				{/each}
			</div>
		{/if}

		{#if live}
			{@render live()}
		{:else if editing}
			<div class="edit-box">
				<textarea
					rows="5"
					bind:value={editDraft}
					onkeydown={(e) => {
						if (e.key === 'Escape') {
							e.preventDefault();
							oncancelEdit();
						}
					}}></textarea>
				<div class="edit-btns">
					<button type="button" onclick={oncancelEdit}>{t('common.cancel')}</button>
					<button
						type="button"
						class="primary"
						disabled={savingEdit}
						onclick={() => onsaveEdit(editDraft)}
					>
						{savingEdit ? t('common.saving') : t('common.save')}
					</button>
				</div>
			</div>
		{:else if isPolishing}
			<DraftText text={polishDraftText} frame={editFrame} />
		{:else if !isHiddenCollapsed}
			<div class="msg-segments mes_text">
				{#each segments as seg, idx (idx)}
					{#if seg.kind === 'html'}
						{#if hasInlineStyleTag(seg.html)}
							<div class="shadow-host" use:shadowHtml={seg.html}></div>
						{:else}
							<div class="shadow-host html-seg" use:lightHtml={seg.html}></div>
						{/if}
					{:else}
						<FrameBlock
							frame={seg.frame}
							chatId={chat.id}
							floor={msg.floor}
							{depth}
							{renderDepth}
							charAvatar={chat.character_avatar}
							userAvatar={chat.persona_avatar}
						/>
					{/if}
				{/each}
			</div>
		{/if}

		{#if showSwipe && !editing && !isPolishing && !isHiddenCollapsed}
			<div class="foot-meta">
				<div class="swipe">
					<button
						type="button"
						class="swipe-btn"
						disabled={generating || msg.swipe.index <= 1}
						aria-label={t('chat.prevSwipe')}
						onclick={() => onswitchSwipe(msg.swipe.siblings[msg.swipe.index - 2])}
					>
						‹
					</button>
					{#if live}
						<span><em class="swipe-cur">{msg.swipe.total + 1}</em>/{msg.swipe.total + 1}</span>
					{:else}
						<span><em class="swipe-cur">{msg.swipe.index}</em>/{msg.swipe.total}</span>
					{/if}
					<button
						type="button"
						class="swipe-btn"
						disabled={generating || (atLastSwipe && !canRegenerateSwipe)}
						aria-label={atLastSwipe ? t('chat.actionRegenerate') : t('chat.nextSwipe')}
						onclick={swipeNext}
					>
						›
					</button>
				</div>
			</div>
		{/if}

		{#if promptMode !== null}
			<InlinePrompt
				mode={promptMode}
				onsubmit={(instruction) => onsubmitPrompt(promptMode, instruction)}
				oncancel={oncancelPrompt}
			/>
		{/if}
	</div>
</article>

{#if msg.metrics}
	<Modal
		open={breakdownOpen}
		title={`${t('chat.actionBreakdown')} · #${msg.floor}`}
		onclose={() => (breakdownOpen = false)}
	>
		{@const m = msg.metrics}
		{@const ctx = m.context}
		<div class="bd-modal">
			{#if ctx}
				<div class="bd-summary">
					<div class="bd-kv">
						<span class="muted">{t('usage.promptTokens')}</span>
						<span class="bd-val mono">
							{formatNumber(ctx.prompt_tokens)}
							{#if !ctx.exact}
								<span class="bd-est">{t('usage.estimated')}</span>
							{/if}
						</span>
					</div>
					<div class="bd-kv">
						<span class="muted">{t('usage.model')}</span>
						<span class="bd-val">{m.model || '—'}</span>
					</div>
				</div>
				<BreakdownBar categories={ctx.categories} />
			{:else}
				<p class="muted bd-legacy">{t('usage.legacyNotice')}</p>
			{/if}

			<div class="bd-billing">
				<h4>{t('usage.billingTitle')}</h4>
				<div class="bd-grid">
					<div class="bd-cell">
						<span class="muted">{t('usage.inputUncached')}</span>
						<span class="mono">{formatNumber(m.usage.input)}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.cacheRead')}</span>
						<span class="mono">{formatNumber(m.usage.cache_read)}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.cacheWrite')}</span>
						<span class="mono">{formatNumber(m.usage.cache_write)}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.output')}</span>
						<span class="mono">{formatNumber(m.usage.output)}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.reasoning')}</span>
						<span class="mono">{formatNumber(m.usage.reasoning)}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.requests')}</span>
						<span class="mono">{ctx ? formatNumber(ctx.requests) : '—'}</span>
					</div>
					<div class="bd-cell">
						<span class="muted">{t('usage.reviewUsage')}</span>
						<span class="mono">{ctx ? formatNumber(sumTokenUsage(ctx.review_usage)) : '—'}</span>
					</div>
					{#if m.cost_usd !== null}
						<div class="bd-cell">
							<span class="muted">{t('usage.cost')}</span>
							<span class="mono">{formatCostWithSource(m.cost_usd, m.cost_source)}</span>
						</div>
					{/if}
				</div>
			</div>
		</div>
	</Modal>
{/if}

<style>
	.msg {
		padding: 12px 16px;
		border-radius: var(--radius-float);
		background: rgba(var(--surface-float-rgb), var(--msg-alpha, 0.85));
	}

	.msg.is-hidden {
		opacity: 0.72;
		border: 1px dashed var(--line);
	}

	.msg.is-hidden-collapsed {
		opacity: 0.58;
		padding-top: 8px;
		padding-bottom: 8px;
		filter: grayscale(0.45);
	}

	.msg.is-hidden-collapsed .meta-row {
		margin-bottom: 0;
	}

	.hidden-badge {
		font-size: 11px;
		line-height: 1.4;
		padding: 0 6px;
		border-radius: var(--radius-pill);
		border: 1px solid var(--line);
		color: var(--muted);
		background: var(--surface-2);
		flex-shrink: 0;
	}

	.hidden-toggle {
		font-size: 11px;
		line-height: 1.4;
		padding: 1px 7px;
		border-radius: var(--radius-pill);
		border: 1px solid var(--line);
		color: var(--muted);
		background: transparent;
		flex-shrink: 0;
	}

	.hidden-toggle:hover {
		color: var(--text);
		border-color: var(--muted);
	}

	.mes_block {
		min-width: 0;
	}

	.meta-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		margin-bottom: 6px;
		min-height: 24px;
	}

	.meta-left {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
		flex-wrap: wrap;
	}

	.avatar {
		width: 22px;
		height: 22px;
		border-radius: 50%;
		background: var(--surface-2);
		border: 1px solid var(--line);
		overflow: hidden;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		font-size: 11px;
		color: var(--muted);
		flex-shrink: 0;
	}

	.avatar.square {
		border-radius: var(--radius);
	}

	.avatar img {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}

	/* The full-size blur would fade a 22px avatar out completely. */
	:global(:root[data-safe-mode]) .avatar img {
		filter: blur(5px) !important;
	}

	.speaker {
		font-size: 13.5px;
		font-weight: 600;
	}

	.meta-dim {
		font-size: 12px;
	}

	.actions {
		display: flex;
		align-items: center;
		gap: 2px;
		flex-shrink: 0;
	}

	@media (hover: hover) {
		.actions {
			opacity: 0;
		}
		.msg:hover .actions,
		.msg:focus-within .actions {
			opacity: 1;
		}
	}

	@media (hover: none) {
		.actions {
			display: none;
		}
		.msg.actions-open .actions {
			display: flex;
		}
	}

	.act-btn {
		padding: 3px 5px;
		border-color: transparent;
		color: var(--muted);
	}

	.act-btn:hover {
		color: var(--text);
		border-color: var(--line);
	}

	.act-btn.danger:hover {
		color: var(--danger);
	}

	.msg-segments {
		min-width: 0;
		word-break: break-word;
	}

	.shadow-host {
		min-width: 0;
	}

	.html-seg {
		display: block;
		color: var(--text, #e6e9f2);
		font-family: var(--font-sans, sans-serif);
		font-size: var(--font-size, 14px);
		line-height: 1.6;
		word-break: break-word;
	}

	/* Low-specificity base typography matching SHADOW_BASE_STYLE so card scripts can style light DOM cleanly. */
	:global(:where(.html-seg) p) {
		margin: 0 0 0.7em;
	}

	:global(:where(.html-seg) p:where(:last-child)) {
		margin-bottom: 0;
	}

	:global(:where(.html-seg) blockquote) {
		margin: 0 0 0.7em;
		padding: 4px 12px;
		border-left: 3px solid var(--accent, #7c6ef6);
		color: var(--text-muted, var(--muted, #939db0));
		background: rgba(124, 110, 246, 0.06);
		border-radius: 0 6px 6px 0;
	}

	:global(:where(.html-seg) blockquote:where(:last-child)) {
		margin-bottom: 0;
	}

	:global(:where(.html-seg) code) {
		font-family: var(--font-mono, monospace);
		font-size: 0.9em;
		padding: 1px 5px;
		border-radius: 4px;
		background: var(--surface-3, var(--surface-2, #262c3d));
	}

	:global(:where(.html-seg) pre) {
		margin: 0 0 0.7em;
		padding: 10px 12px;
		border-radius: 6px;
		background: var(--bg, #0e1017);
		border: 1px solid var(--border, #2c3347);
		overflow-x: auto;
	}

	:global(:where(.html-seg) :where(pre) code) {
		padding: 0;
		background: transparent;
	}

	:global(:where(.html-seg) a) {
		color: var(--accent-hover, #9185fb);
		text-decoration: underline;
	}

	:global(:where(.html-seg) details) {
		border: 1px solid var(--border, #2c3347);
		border-radius: 6px;
		padding: 6px 10px;
		margin: 0 0 0.7em;
	}

	:global(:where(.html-seg) option) {
		white-space: normal;
	}

	:global(:where(.html-seg) summary) {
		cursor: pointer;
		color: var(--text-muted, var(--muted, #939db0));
	}

	/* The list never scrolls sideways; fixed-width card HTML scrolls inside its own message instead.
	   The box reaches the bubble's edges (.msg side padding) so full-bleed cards don't become scrollable. */
	@media (max-width: 767px) {
		.shadow-host {
			margin: 0 -16px;
			padding: 0 16px;
			overflow-x: auto;
			overflow-y: hidden;
		}
	}

	.edit-box {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.edit-btns {
		display: flex;
		justify-content: flex-end;
		gap: 8px;
	}

	.foot-meta {
		display: flex;
		justify-content: flex-end;
		margin-top: 4px;
	}

	.swipe {
		margin-left: auto;
		display: inline-flex;
		align-items: center;
		gap: 4px;
		font-size: 12px;
		color: var(--muted);
	}

	.swipe-btn {
		border: none;
		padding: 1px 6px;
		color: var(--muted);
	}

	.swipe-cur {
		font-style: normal;
		color: var(--accent);
	}

	.bd-modal {
		display: flex;
		flex-direction: column;
		gap: 16px;
		font-size: 13px;
	}

	.bd-summary {
		display: flex;
		flex-wrap: wrap;
		gap: 12px 24px;
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
	}

	.bd-kv {
		display: flex;
		align-items: center;
		gap: 8px;
	}

	.bd-val {
		color: var(--text);
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}

	.bd-est {
		font-size: 11px;
		padding: 0 5px;
		border-radius: var(--radius);
		border: 1px solid var(--line);
		color: var(--muted);
	}

	.bd-legacy {
		margin: 0;
		padding: 10px 12px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
	}

	.bd-billing h4 {
		margin: 0 0 8px;
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}

	.bd-grid {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 8px;
	}

	.bd-cell {
		display: flex;
		justify-content: space-between;
		align-items: center;
		gap: 8px;
		padding: 6px 10px;
		border-radius: var(--radius);
		background: var(--surface);
		border: 1px solid var(--line);
	}

	.mono {
		font-family: var(--font-mono);
		font-variant-numeric: tabular-nums;
	}

	.live-tools {
		margin: 4px 0 6px;
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.live-line {
		font-size: 12.5px;
		white-space: pre-wrap;
		overflow-wrap: anywhere;
		border-left: 2px solid var(--line);
		padding-left: 8px;
	}
</style>
