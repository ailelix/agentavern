<script lang="ts">
	import Field from '../../../components/Field.svelte';
	import Icon from '../../../components/Icon.svelte';
	import { formatDateTime, t } from '../../../i18n/index.ts';
	import { api, ApiError } from '../../../lib/api.ts';
	import type {
		ChatDetail,
		ChatListItem,
		ChatLorebook,
		ContextPreview,
		LorebookItem,
		ModelProfile,
		Persona
	} from '../../../lib/types.ts';
	import { navigate } from '../../../router.svelte.ts';
	import { toast } from '../../../stores/toast.svelte.ts';

	interface Props {
		chat: ChatDetail;
		profiles: ModelProfile[];
		personas: Persona[];
		allLorebooks: LorebookItem[];
		chatLorebooks: ChatLorebook[];
		otherChats: ChatListItem[];
		onchatUpdated: (next: ChatDetail) => void;
		onlorebooksChange: (next: ChatLorebook[]) => void;
		onreloadBooks: () => Promise<void>;
	}

	let {
		chat,
		profiles,
		personas,
		allLorebooks,
		chatLorebooks,
		otherChats,
		onchatUpdated,
		onlorebooksChange,
		onreloadBooks
	}: Props = $props();

	let titleDraft = $state('');
	let addBookId = $state('');
	let busy = $state(false);
	let contextPreview = $state<ContextPreview | null>(null);
	let previewReqSeq = 0;

	$effect(() => {
		titleDraft = chat.title;
	});

	function formatWan(n: number): string {
		const wan = n / 10000;
		return wan >= 10 ? `${Math.round(wan)} 万` : `${wan.toFixed(1)} 万`;
	}

	async function loadContextPreview(chatId: number, profileId: number | null) {
		const seq = ++previewReqSeq;
		try {
			const res = await api.getChatContextPreview(chatId, profileId);
			if (seq === previewReqSeq) {
				contextPreview = res;
			}
		} catch {
			if (seq === previewReqSeq) {
				contextPreview = null;
			}
		}
	}

	$effect(() => {
		void loadContextPreview(chat.id, chat.profile_id);
	});

	let availableLorebooks = $derived(
		allLorebooks.filter((lb) => !chatLorebooks.some((bound) => bound.id === lb.id))
	);

	async function saveTitle() {
		const trimmed = titleDraft.trim();
		if (!trimmed || trimmed === chat.title) {
			titleDraft = chat.title;
			return;
		}
		busy = true;
		try {
			await api.patchChat(chat.id, { title: trimmed });
			onchatUpdated(await api.getChat(chat.id));
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			busy = false;
		}
	}

	async function changeProfile(raw: string) {
		busy = true;
		try {
			const nextProfileId = raw ? Number(raw) : null;
			await api.patchChat(chat.id, { profile_id: nextProfileId });
			onchatUpdated(await api.getChat(chat.id));
			void loadContextPreview(chat.id, nextProfileId);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			busy = false;
		}
	}

	async function changePersona(raw: string) {
		const personaId = raw ? Number(raw) : null;
		busy = true;
		try {
			await api.patchChat(chat.id, { persona_id: personaId });
			onchatUpdated(await api.getChat(chat.id));
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			busy = false;
		}
	}

	async function saveLorebookOrder(ids: number[]) {
		busy = true;
		try {
			const next = await api.setChatLorebooks(chat.id, ids);
			onlorebooksChange(next);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			busy = false;
		}
	}

	function moveBook(idx: number, delta: -1 | 1) {
		const nextIdx = idx + delta;
		if (nextIdx < 0 || nextIdx >= chatLorebooks.length) return;
		const ids = chatLorebooks.map((b) => b.id);
		const [item] = ids.splice(idx, 1);
		ids.splice(nextIdx, 0, item);
		void saveLorebookOrder(ids);
	}

	function removeBook(id: number) {
		void saveLorebookOrder(chatLorebooks.filter((b) => b.id !== id).map((b) => b.id));
	}

	function addBook() {
		const id = Number(addBookId);
		if (!id) return;
		addBookId = '';
		void saveLorebookOrder([...chatLorebooks.map((b) => b.id), id]);
	}

	async function copyAndReplace(lb: ChatLorebook) {
		busy = true;
		try {
			await api.copyChatLorebook(chat.id, lb.id);
			await onreloadBooks();
			toast('ok', t('common.copied'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			busy = false;
		}
	}
</script>

<div class="panel-inner">
	<section class="sec">
		<Field label={t('panel.chatTitleLabel')}>
			<input
				type="text"
				bind:value={titleDraft}
				onchange={saveTitle}
				onkeydown={(e) => {
					if (e.key === 'Enter') (e.currentTarget as HTMLInputElement).blur();
				}}
			/>
		</Field>
	</section>

	<section class="sec">
		<Field label={t('panel.profileLabel')}>
			<select
				value={chat.profile_id ? String(chat.profile_id) : ''}
				disabled={busy}
				onchange={(e) => changeProfile((e.currentTarget as HTMLSelectElement).value)}
			>
				<option value="">{t('panel.followDefaultProfile')}</option>
				{#each profiles as p (p.id)}
					<option value={String(p.id)}>{p.name}</option>
				{/each}
			</select>
		</Field>
		{#if contextPreview?.status === 'needs_compaction'}
			<p class="preview-hint warn">
				{t('panel.previewNeedsCompaction', {
					current: formatWan(contextPreview.current_tokens),
					available: formatWan(contextPreview.available_tokens),
					chunks: contextPreview.estimated_chunks
				})}
			</p>
		{:else if contextPreview?.status === 'too_small'}
			<p class="preview-hint err">
				{t('panel.previewTooSmall', {
					fixed: formatWan(contextPreview.fixed_min_tokens),
					available: formatWan(contextPreview.available_tokens)
				})}
			</p>
		{/if}
	</section>

	<section class="sec">
		<Field label={t('panel.personaLabel')}>
			<select
				value={chat.persona_id ? String(chat.persona_id) : ''}
				disabled={busy}
				onchange={(e) => changePersona((e.currentTarget as HTMLSelectElement).value)}
			>
				<option value="">{t('common.none')}</option>
				{#each personas as p (p.id)}
					<option value={String(p.id)}>{p.name}</option>
				{/each}
			</select>
		</Field>
	</section>

	<section class="sec">
		<h4>{t('panel.boundLorebooks')}</h4>
		{#if chatLorebooks.length === 0}
			<p class="muted empty">{t('panel.noBoundLorebooks')}</p>
		{:else}
			<div class="book-list">
				{#each chatLorebooks as lb, idx (lb.id)}
					<div class="book-row">
						<div class="book-top">
							<a href={`/lorebooks/${lb.id}`} class="book-name" title={lb.name}>{lb.name}</a>
							<div class="book-btns">
								<button
									type="button"
									class="mini"
									disabled={busy || idx === 0}
									title={t('panel.moveUp')}
									onclick={() => moveBook(idx, -1)}
								>
									<Icon name="chevron-up" size={12} />
								</button>
								<button
									type="button"
									class="mini"
									disabled={busy || idx === chatLorebooks.length - 1}
									title={t('panel.moveDown')}
									onclick={() => moveBook(idx, 1)}
								>
									<Icon name="chevron-down" size={12} />
								</button>
								<button
									type="button"
									class="mini danger"
									disabled={busy}
									title={t('panel.remove')}
									onclick={() => removeBook(lb.id)}
								>
									<Icon name="close" size={12} />
								</button>
							</div>
						</div>
						<button
							type="button"
							class="copy-btn"
							disabled={busy}
							onclick={() => copyAndReplace(lb)}
						>
							{t('panel.copyReplace')}
						</button>
					</div>
				{/each}
			</div>
		{/if}

		{#if availableLorebooks.length > 0}
			<div class="inline-row add-book">
				<select bind:value={addBookId}>
					<option value="">{t('panel.addLorebookPlaceholder')}</option>
					{#each availableLorebooks as lb (lb.id)}
						<option value={String(lb.id)}>{lb.name}</option>
					{/each}
				</select>
				<button type="button" disabled={busy || !addBookId} onclick={addBook}>
					{t('common.add')}
				</button>
			</div>
		{/if}
	</section>

	{#if otherChats.length > 0}
		<section class="sec">
			<h4>{t('panel.otherChats')}</h4>
			<div class="other-list">
				{#each otherChats as item (item.id)}
					<button
						type="button"
						class="other-row"
						class:current={item.id === chat.id}
						onclick={() => {
							if (item.id !== chat.id) navigate(`/chats/${item.id}`);
						}}
					>
						<span class="other-title">{item.title}</span>
						<span class="muted other-meta">
							{t('char.floors', { count: item.floor_count })} · {formatDateTime(item.updated_at)}
						</span>
					</button>
				{/each}
			</div>
		</section>
	{/if}
</div>

<style>
	.panel-inner {
		display: flex;
		flex-direction: column;
		gap: 14px;
		font-size: 12.5px;
	}

	.sec h4 {
		margin: 0 0 8px;
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}

	.inline-row {
		display: flex;
		gap: 6px;
		align-items: center;
	}

	.inline-row select {
		flex: 1;
		min-width: 0;
	}

	.book-list {
		border-top: 1px solid var(--line);
	}

	.book-row {
		border-bottom: 1px solid var(--line);
		padding: 7px 0;
		display: flex;
		flex-direction: column;
		gap: 5px;
	}

	.book-top {
		display: flex;
		align-items: center;
		gap: 6px;
	}

	.book-name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.book-name:hover {
		color: var(--accent);
	}

	.book-btns {
		display: flex;
		gap: 3px;
		flex-shrink: 0;
	}

	.mini {
		padding: 2px 4px;
	}

	.copy-btn {
		align-self: flex-start;
		padding: 2px 8px;
		font-size: 11.5px;
		color: var(--muted);
	}

	.add-book {
		margin-top: 8px;
	}

	.empty {
		margin: 0;
	}

	.preview-hint {
		margin: 6px 0 0;
		padding: 6px 8px;
		border-radius: var(--radius);
		font-size: 11.5px;
		line-height: 1.45;
		border: 1px solid var(--line);
		background: var(--surface);
	}

	.preview-hint.warn {
		color: var(--warn);
		border-color: color-mix(in srgb, var(--warn) 45%, var(--line));
	}

	.preview-hint.err {
		color: var(--danger, #e5484d);
		border-color: color-mix(in srgb, var(--danger, #e5484d) 45%, var(--line));
	}

	.other-list {
		border-top: 1px solid var(--line);
	}

	.other-row {
		width: 100%;
		border: none;
		border-bottom: 1px solid var(--line);
		border-left: 2px solid transparent;
		border-radius: 0;
		padding: 7px 6px;
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 2px;
		text-align: left;
		background: transparent;
	}

	.other-row.current {
		border-left-color: var(--accent);
		background: var(--surface);
	}

	.other-title {
		width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.other-meta {
		font-size: 11.5px;
	}
</style>
