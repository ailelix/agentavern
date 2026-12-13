<script lang="ts">
	import { untrack } from 'svelte';
	import Icon from '../components/Icon.svelte';
	import Tabs from '../components/Tabs.svelte';
	import NotFound from './NotFound.svelte';
	import ChatsTab from './character/ChatsTab.svelte';
	import LorebookTab from './character/LorebookTab.svelte';
	import ProfileTab from './character/ProfileTab.svelte';
	import RegexStateTab from './character/RegexStateTab.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { CharacterDetail, ChatListItem, LorebookItem, RegexScript } from '../lib/types.ts';
	import { navigate } from '../router.svelte.ts';
	import { toast } from '../stores/toast.svelte.ts';

	interface Props {
		id: number;
	}

	let { id }: Props = $props();

	let character = $state<CharacterDetail | null>(null);
	let chats = $state<ChatListItem[]>([]);
	let lorebooks = $state<LorebookItem[]>([]);
	let regexScripts = $state<RegexScript[]>([]);
	let loading = $state(true);
	let notFound = $state(false);
	let activeTab = $state<'chats' | 'profile' | 'lorebook' | 'regex'>('chats');
	let selectedGreeting = $state(0);
	let creatingChat = $state(false);

	const summaryParts = $derived.by(() => {
		if (!character) return '';
		const parts: string[] = [];
		if (character.report.mvu) parts.push(t('char.summaryMvu'));
		const lb = character.lorebook_id
			? lorebooks.find((b) => b.id === character?.lorebook_id)
			: null;
		if (lb) parts.push(t('char.summaryLore', { count: lb.entry_count }));
		if (character.card_scripts.length > 0) {
			parts.push(t('char.summaryScripts', { count: character.card_scripts.length }));
		}
		return parts.join(' · ');
	});

	const tabItems = $derived([
		{ id: 'chats', label: t('char.tabChats'), count: chats.length },
		{ id: 'profile', label: t('char.tabProfile') },
		{ id: 'lorebook', label: t('char.tabLorebook') },
		{ id: 'regex', label: t('char.tabRegexState') }
	]);

	async function loadAll(charId: number) {
		loading = true;
		notFound = false;
		try {
			const [ch, chatList, books, rxList] = await Promise.all([
				api.getCharacter(charId),
				api.listCharacterChats(charId),
				api.listLorebooks(),
				api.listRegex('character', charId)
			]);
			character = ch;
			chats = chatList;
			lorebooks = books;
			regexScripts = rxList;
			selectedGreeting = 0;
		} catch (err) {
			if (err instanceof ApiError && err.status === 404) {
				notFound = true;
			} else {
				toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
			}
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		const charId = id;
		activeTab = 'chats';
		untrack(() => void loadAll(charId));
	});

	async function startNewChat() {
		if (!character || creatingChat) return;
		creatingChat = true;
		try {
			const created = await api.createCharacterChat(character.id, {
				greeting: selectedGreeting
			});
			navigate(`/chats/${created.id}`);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			creatingChat = false;
		}
	}
</script>

{#if notFound}
	<NotFound />
{:else if loading}
	<p class="muted">{t('common.loading')}</p>
{:else if character}
	<div class="page">
		<header class="hero">
			<a href="/" class="back-btn" aria-label={t('common.back')}>
				<Icon name="back" size={18} />
			</a>
			<div class="avatar">
				{#if character.avatar}
					<img src={character.avatar} alt={character.name} />
				{:else}
					<span>{character.name.slice(0, 1).toUpperCase()}</span>
				{/if}
			</div>
			<div class="hero-info">
				<h1>{character.name}</h1>
				{#if summaryParts}
					<div class="summary muted">{summaryParts}</div>
				{/if}
			</div>
			<div class="hero-actions">
				{#if character.alt_greetings.length > 0}
					<select
						class="greeting-select"
						aria-label={t('char.greetingSelect')}
						bind:value={selectedGreeting}
					>
						<option value={0}>{t('char.mainGreeting')}</option>
						{#each character.alt_greetings as _, idx (idx)}
							<option value={idx + 1}>{t('char.altGreetingN', { n: idx + 1 })}</option>
						{/each}
					</select>
				{/if}
				<button type="button" class="primary" disabled={creatingChat} onclick={startNewChat}>
					{creatingChat ? t('char.startingChat') : t('char.startChat')}
				</button>
			</div>
		</header>

		<Tabs
			items={tabItems}
			active={activeTab}
			onchange={(tabId) => (activeTab = tabId as 'chats' | 'profile' | 'lorebook' | 'regex')}
		/>

		<div class="tab-body">
			{#if activeTab === 'chats'}
				<ChatsTab {chats} onchange={(next) => (chats = next)} onstart={startNewChat} />
			{:else if activeTab === 'profile'}
				<ProfileTab {character} onupdate={(next) => (character = next)} />
			{:else if activeTab === 'lorebook'}
				<LorebookTab
					{character}
					{lorebooks}
					onupdate={(next) => (character = next)}
					onlorebookCreated={(lb) => (lorebooks = [lb, ...lorebooks])}
				/>
			{:else}
				<RegexStateTab
					{character}
					{regexScripts}
					onregexChange={(next) => (regexScripts = next)}
					onreload={() => loadAll(character!.id)}
				/>
			{/if}
		</div>
	</div>
{/if}

<style>
	.page {
		max-width: 960px;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}

	.hero {
		display: flex;
		align-items: center;
		gap: 12px;
		flex-wrap: wrap;
	}

	.back-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 30px;
		height: 30px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.avatar {
		width: 52px;
		height: 76px;
		border-radius: var(--radius);
		border: 1px solid var(--line);
		background: var(--surface-2);
		overflow: hidden;
		display: flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
	}

	.avatar img {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}

	.hero-info {
		flex: 1;
		min-width: 160px;
	}

	.hero-info h1 {
		margin: 0;
		font-size: 18px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.summary {
		font-size: 12.5px;
		margin-top: 2px;
	}

	.hero-actions {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.greeting-select {
		width: auto;
	}

	.tab-body {
		padding-top: 4px;
	}
</style>
