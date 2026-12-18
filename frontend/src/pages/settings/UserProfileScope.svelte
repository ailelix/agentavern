<script lang="ts">
	import Icon from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { ScopePatch, UserProfileScopeCard, UserProfileScopeChat } from '../../lib/types.ts';
	import {
		cardState,
		chatConfiguredEnabled,
		setAllScope,
		toggleCard,
		toggleChat
	} from '../../lib/userProfileScope.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		enabled: boolean;
		label: string;
	}

	let { enabled, label }: Props = $props();

	let cards = $state<UserProfileScopeCard[]>([]);
	let loading = $state(true);
	let saving = $state(false);
	let expanded = $state<Record<number, boolean>>({});

	async function loadScope() {
		try {
			cards = await api.getUserProfileScope();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		void enabled;
		void loadScope();
	});

	async function applyPatch(patch: ScopePatch) {
		if (!enabled || saving) return;
		saving = true;
		try {
			await api.putUserProfileScope(patch);
			cards = await api.getUserProfileScope();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	function toggleExpand(cardId: number) {
		if (!enabled) return;
		expanded = { ...expanded, [cardId]: !expanded[cardId] };
	}

	function onCardCheck(card: UserProfileScopeCard) {
		void applyPatch(toggleCard(card));
	}

	function onChatCheck(card: UserProfileScopeCard, chat: UserProfileScopeChat) {
		void applyPatch(toggleChat(card, chat));
	}

	function onSetAll(value: boolean) {
		if (!enabled || saving || cards.length === 0) return;
		void applyPatch(setAllScope(cards, value));
	}
</script>

<div class="scope-toolbar">
	<span class="scope-label muted">{label}</span>
	<button
		type="button"
		class="scope-bulk-btn"
		disabled={!enabled || saving || cards.length === 0}
		onclick={() => onSetAll(true)}
	>
		{t('settings.userProfileSelectAll')}
	</button>
	<button
		type="button"
		class="scope-bulk-btn"
		disabled={!enabled || saving || cards.length === 0}
		onclick={() => onSetAll(false)}
	>
		{t('settings.userProfileSelectNone')}
	</button>
</div>

<div class="scope-box" class:disabled={!enabled} aria-disabled={!enabled}>
	{#if loading}
		<p class="scope-empty muted">{t('common.loading')}</p>
	{:else if cards.length === 0}
		<p class="scope-empty muted">{t('settings.userProfileScopeEmpty')}</p>
	{:else}
		<ul class="card-list">
			{#each cards as card (card.id)}
				{@const st = cardState(card)}
				{@const isOpen = !!expanded[card.id]}
				<li class="card-item">
					<div class="card-row">
						<button
							type="button"
							class="expand-btn"
							disabled={!enabled}
							aria-expanded={isOpen}
							aria-label={isOpen
								? t('settings.userProfileCollapse')
								: t('settings.userProfileExpand')}
							onclick={() => toggleExpand(card.id)}
						>
							<Icon name={isOpen ? 'chevron-down' : 'chevron-right'} size={14} />
						</button>
						<label class="check-label">
							<input
								type="checkbox"
								checked={st === 'all'}
								indeterminate={st === 'some'}
								disabled={!enabled || saving}
								onchange={() => onCardCheck(card)}
							/>
							<span class="card-name">{card.name}</span>
							<span class="chat-count muted">({card.chats.length})</span>
						</label>
					</div>

					{#if isOpen}
						<ul class="chat-list">
							{#if card.chats.length === 0}
								<li class="chat-empty muted">{t('settings.userProfileNoChats')}</li>
							{:else}
								{#each card.chats as chat (chat.id)}
									<li class="chat-row">
										<label class="check-label">
											<input
												type="checkbox"
												checked={chatConfiguredEnabled(card, chat)}
												disabled={!enabled || saving}
												onchange={() => onChatCheck(card, chat)}
											/>
											<span class="chat-title">{chat.title}</span>
										</label>
									</li>
								{/each}
							{/if}
						</ul>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</div>

<style>
	.scope-toolbar {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.scope-label {
		flex: 1;
		font-size: 12.5px;
	}

	.scope-bulk-btn {
		padding: 2px 8px;
		font-size: 12px;
	}

	.scope-box {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 6px 10px;
		max-height: 260px;
		overflow-y: auto;
	}

	.scope-box.disabled {
		opacity: 0.5;
		pointer-events: none;
	}

	.scope-empty {
		margin: 6px 2px;
		font-size: 12.5px;
	}

	.card-list,
	.chat-list {
		list-style: none;
		margin: 0;
		padding: 0;
	}

	.card-item + .card-item {
		border-top: 1px solid var(--line);
	}

	.card-row {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 6px 0;
	}

	.expand-btn {
		width: 22px;
		height: 22px;
		padding: 0;
		border-color: transparent;
		background: transparent;
		color: var(--muted);
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
	}

	.expand-btn:hover:not(:disabled) {
		color: var(--text);
		background: var(--surface-2);
	}

	.check-label {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		font-size: 13px;
		cursor: pointer;
		min-width: 0;
		flex: 1;
	}

	.check-label input[type='checkbox'] {
		width: 15px;
		height: 15px;
		margin: 0;
		accent-color: var(--accent);
		flex-shrink: 0;
	}

	.card-name,
	.chat-title {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.chat-count {
		font-size: 12px;
		flex-shrink: 0;
	}

	.chat-list {
		padding: 0 0 6px 28px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.chat-row {
		padding: 2px 0;
	}

	.chat-empty {
		font-size: 12px;
		padding: 2px 0;
	}
</style>
