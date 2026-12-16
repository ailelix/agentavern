<script lang="ts">
	import EmptyState from '../../components/EmptyState.svelte';
	import Icon from '../../components/Icon.svelte';
	import Modal from '../../components/Modal.svelte';
	import { formatDateTime, t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { ChatListItem } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		chats: ChatListItem[];
		onchange: (chats: ChatListItem[]) => void;
		onstart: () => void;
	}

	let { chats, onchange, onstart }: Props = $props();

	let menuOpenId = $state<number | null>(null);
	let renamingId = $state<number | null>(null);
	let renameDraft = $state('');
	let deleteTarget = $state<ChatListItem | null>(null);

	function startRename(chat: ChatListItem) {
		menuOpenId = null;
		renamingId = chat.id;
		renameDraft = chat.title;
	}

	async function saveRename(chat: ChatListItem) {
		const trimmed = renameDraft.trim();
		if (!trimmed) return;
		try {
			const res = await api.patchChat(chat.id, { title: trimmed });
			onchange(
				chats.map((c) =>
					c.id === chat.id ? { ...c, title: res.title, updated_at: res.updated_at } : c
				)
			);
			renamingId = null;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function confirmDelete() {
		if (!deleteTarget) return;
		const id = deleteTarget.id;
		try {
			await api.deleteChat(id);
			onchange(chats.filter((c) => c.id !== id));
			deleteTarget = null;
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

{#if chats.length === 0}
	<EmptyState
		title={t('char.emptyChats')}
		description={t('char.emptyChatsDesc')}
		actionLabel={t('char.startChat')}
		onaction={onstart}
	/>
{:else}
	<div class="chat-list">
		{#each chats as chat (chat.id)}
			<div class="chat-row">
				{#if renamingId === chat.id}
					<form
						class="rename-form"
						onsubmit={(e) => {
							e.preventDefault();
							void saveRename(chat);
						}}
					>
						<input type="text" bind:value={renameDraft} required />
						<button type="submit" class="primary">{t('common.save')}</button>
						<button type="button" onclick={() => (renamingId = null)}>
							{t('common.cancel')}
						</button>
					</form>
				{:else}
					<a href={`/chats/${chat.id}`} class="chat-link">
						<span class="chat-title">{chat.title}</span>
						<span class="chat-meta muted">{t('char.floors', { count: chat.floor_count })}</span>
						<span class="chat-meta muted">{formatDateTime(chat.updated_at)}</span>
					</a>
					<div class="menu-wrap">
						<button
							type="button"
							class="more-btn"
							aria-label={t('common.more')}
							onclick={() => (menuOpenId = menuOpenId === chat.id ? null : chat.id)}
						>
							<Icon name="more" size={16} />
						</button>
						{#if menuOpenId === chat.id}
							<div class="menu">
								<button type="button" onclick={() => startRename(chat)}>
									{t('char.renameChat')}
								</button>
								<button
									type="button"
									class="danger-item"
									onclick={() => {
										menuOpenId = null;
										deleteTarget = chat;
									}}
								>
									{t('common.delete')}
								</button>
							</div>
						{/if}
					</div>
				{/if}
			</div>
		{/each}
	</div>
{/if}

<Modal
	open={deleteTarget !== null}
	title={t('char.deleteChatTitle')}
	onclose={() => (deleteTarget = null)}
>
	{#if deleteTarget}
		<p>{t('char.deleteChatConfirm', { title: deleteTarget.title })}</p>
	{/if}
	{#snippet footer()}
		<button type="button" onclick={() => (deleteTarget = null)}>{t('common.cancel')}</button>
		<button type="button" class="danger" onclick={confirmDelete}>
			{t('common.confirmDelete')}
		</button>
	{/snippet}
</Modal>

<style>
	.chat-list {
		border-top: 1px solid var(--line);
	}

	.chat-row {
		display: flex;
		align-items: center;
		gap: 8px;
		border-bottom: 1px solid var(--line);
		padding: 2px 0;
		position: relative;
	}

	.chat-link {
		flex: 1;
		min-width: 0;
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 9px 4px;
	}

	.chat-link:hover {
		background: var(--surface);
	}

	.chat-title {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.chat-meta {
		font-size: 12px;
		flex-shrink: 0;
	}

	.rename-form {
		flex: 1;
		display: flex;
		gap: 6px;
		padding: 6px 0;
	}

	.menu-wrap {
		position: relative;
		flex-shrink: 0;
	}

	.more-btn {
		padding: 5px;
		border-color: transparent;
		color: var(--muted);
	}

	.menu {
		position: absolute;
		right: 0;
		top: 100%;
		background: var(--surface-2);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		display: flex;
		flex-direction: column;
		min-width: 110px;
		z-index: 20;
	}

	.menu button {
		border: none;
		border-radius: 0;
		justify-content: flex-start;
		padding: 7px 12px;
		font-size: 13px;
	}

	.menu button:hover:not(:disabled) {
		background: var(--surface-float-hover);
	}

	.menu button.danger-item {
		color: var(--danger);
	}

	.menu button.danger-item:hover:not(:disabled) {
		background: rgba(226, 93, 112, 0.14);
	}
</style>
