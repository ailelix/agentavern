<script lang="ts">
	import Icon from '../../components/Icon.svelte';
	import { formatDateTime, t } from '../../i18n/index.ts';
	import FrameBlock from '../../lib/display/FrameBlock.svelte';
	import { runDisplayPipeline } from '../../lib/display/pipeline.ts';
	import { shadowHtml } from '../../lib/display/shadow.ts';
	import type { AgentRun, ChatDetail, ChatMessage } from '../../lib/types.ts';
	import { appearance, settingsStore } from '../../stores/settings.svelte.ts';
	import InlinePrompt from './InlinePrompt.svelte';
	import ProcessFold from './ProcessFold.svelte';
	import RunDetails from './RunDetails.svelte';
	import StatsLine from './StatsLine.svelte';

	interface Props {
		msg: ChatMessage;
		chat: ChatDetail;
		depth: number;
		isLastMessage: boolean;
		generating: boolean;
		isPolishing: boolean;
		polishDraftText: string;
		flashing: boolean;
		editing: boolean;
		savingEdit: boolean;
		runsState: AgentRun[] | 'loading' | undefined;
		promptMode: 'polish' | 'fix' | null;
		oncopy: () => void;
		onstartEdit: () => void;
		onsaveEdit: (content: string) => void;
		oncancelEdit: () => void;
		ondelete: () => void;
		onbranch: () => void;
		onregenerate: () => void;
		onopenPrompt: (mode: 'polish' | 'fix') => void;
		onsubmitPrompt: (mode: 'polish' | 'fix', instruction: string) => void;
		oncancelPrompt: () => void;
		ontoggleRuns: () => void;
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
		flashing,
		editing,
		savingEdit,
		runsState,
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
		ontoggleRuns,
		onswitchSwipe
	}: Props = $props();

	let editDraft = $state('');
	let touchActionsOpen = $state(false);

	$effect(() => {
		if (editing) {
			editDraft = msg.content;
		}
	});

	let speaker = $derived(
		msg.role === 'user'
			? chat.persona_name || 'User'
			: msg.role === 'assistant'
				? chat.character_name
				: t('chat.systemName')
	);

	let renderDepth = $derived(settingsStore.data.render_depth || chat.display?.render_depth || 5);

	let showSwipe = $derived(
		isLastMessage && msg.role === 'assistant' && msg.swipe.total > 1
	);

	let showRegenerate = $derived(
		isLastMessage &&
			!generating &&
			msg.id > 0 &&
			(msg.role === 'user' || (msg.role === 'assistant' && msg.floor > 0))
	);

	let segments = $derived(
		editing || isPolishing
			? []
			: runDisplayPipeline(msg.content, {
					role: msg.role,
					isStreaming: false,
					depth,
					macros: {
						charName: chat.display?.char_name ?? chat.character_name,
						userName: chat.display?.user_name ?? chat.persona_name
					},
					footerWidget: chat.display?.footer_widget ?? '',
					regexes: chat.display?.regex ?? []
				})
	);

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
	class="msg"
	class:user={msg.role === 'user'}
	class:flash-updated={flashing}
	class:actions-open={touchActionsOpen}
	onclick={handleMessageClick}
>
	<div class="meta-row">
		<div class="meta-left">
			{#if appearance.avatarShape !== 'hidden'}
				<div
					class="avatar"
					class:square={appearance.avatarShape === 'square'}
				>
					{#if msg.role === 'assistant' && chat.character_avatar}
						<img src={chat.character_avatar} alt={speaker} />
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
		</div>

		{#if msg.id > 0 && !generating}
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
						class:active={Boolean(runsState)}
						title={t('chat.actionDetails')}
						onclick={ontoggleRuns}
					>
						<Icon name="details" size={14} />
					</button>
				{/if}
				{#if showRegenerate}
					<button
						type="button"
						class="act-btn"
						title={t('chat.actionRegenerate')}
						onclick={onregenerate}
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

	{#if msg.role === 'assistant'}
		<ProcessFold
			scratch={msg.scratch}
			toolSteps={msg.tool_steps}
			onopenDetails={msg.id > 0 ? ontoggleRuns : undefined}
		/>
	{/if}

	{#if editing}
		<div class="edit-box">
			<textarea
				rows="5"
				bind:value={editDraft}
				onkeydown={(e) => {
					if (e.key === 'Escape') {
						e.preventDefault();
						oncancelEdit();
					}
				}}
			></textarea>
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
		<pre class="streaming-pre">{polishDraftText}</pre>
	{:else}
		<div class="msg-segments">
			{#each segments as seg, idx (idx)}
				{#if seg.kind === 'html'}
					<div class="shadow-host" use:shadowHtml={seg.html}></div>
				{:else}
					<FrameBlock
						frame={seg.frame}
						chatId={chat.id}
						floor={msg.floor}
						{depth}
						{renderDepth}
						charAvatar={chat.character_avatar}
					/>
				{/if}
			{/each}
		</div>
	{/if}

	{#if msg.role === 'assistant' && !editing && !isPolishing}
		<div class="foot-meta">
			<StatsLine metrics={msg.metrics} charCount={msg.content.length} />
			{#if showSwipe}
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
					<span><em class="swipe-cur">{msg.swipe.index}</em>/{msg.swipe.total}</span>
					<button
						type="button"
						class="swipe-btn"
						disabled={generating || msg.swipe.index >= msg.swipe.total}
						aria-label={t('chat.nextSwipe')}
						onclick={() => onswitchSwipe(msg.swipe.siblings[msg.swipe.index])}
					>
						›
					</button>
				</div>
			{/if}
		</div>
	{/if}

	{#if promptMode !== null}
		<InlinePrompt
			mode={promptMode}
			onsubmit={(instruction) => onsubmitPrompt(promptMode, instruction)}
			oncancel={oncancelPrompt}
		/>
	{/if}

	{#if runsState}
		<div class="runs-panel">
			<div class="runs-head">
				<span class="muted">{t('chat.actionDetails')}</span>
				<button type="button" class="mini" onclick={ontoggleRuns}>
					{t('chat.hideRunDetails')}
				</button>
			</div>
			{#if runsState === 'loading'}
				<p class="muted">{t('common.loading')}</p>
			{:else if runsState.length === 0}
				<p class="muted">{t('chat.noRuns')}</p>
			{:else}
				<div class="runs-list">
					{#each runsState as run (run.id)}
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
		</div>
	{/if}
</article>

<style>
	.msg {
		padding: 12px 16px;
		border-bottom: 1px solid var(--line);
	}

	.msg.user {
		background: var(--surface);
	}

	.msg.flash-updated {
		animation: flashAccent 1.5s ease-out;
	}

	@keyframes flashAccent {
		0% {
			background: var(--accent-soft);
		}
		100% {
			background: transparent;
		}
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

	.act-btn.active {
		color: var(--accent);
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

	.streaming-pre {
		margin: 0;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: inherit;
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
		align-items: center;
		justify-content: space-between;
		gap: 12px;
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

	.runs-panel {
		margin-top: 10px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 10px 12px;
		font-size: 12.5px;
	}

	.runs-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: 8px;
	}

	.mini {
		padding: 2px 8px;
		font-size: 11.5px;
	}

	.runs-list {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.run-card {
		border-top: 1px solid var(--line);
		padding-top: 8px;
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
</style>
