<script lang="ts">
	import { untrack } from 'svelte';
	import Icon from '../../../components/Icon.svelte';
	import { t } from '../../../i18n/index.ts';
	import { api, ApiError } from '../../../lib/api.ts';
	import type { ChatLorebook, LoreEntry } from '../../../lib/types.ts';

	interface Props {
		chatLorebooks: ChatLorebook[];
	}

	let { chatLorebooks }: Props = $props();

	let entriesByBook = $state<Record<number, LoreEntry[]>>({});
	let errorsByBook = $state<Record<number, string>>({});
	let loading = $state(false);
	let query = $state('');
	let collapsedBooks = $state<Record<number, boolean>>({});
	let openEntries = $state<Record<number, boolean>>({});

	async function load(bookIds: number[]) {
		loading = true;
		const results = await Promise.allSettled(bookIds.map((id) => api.listLoreEntries(id)));
		const entries: Record<number, LoreEntry[]> = {};
		const errors: Record<number, string> = {};
		results.forEach((res, i) => {
			const id = bookIds[i];
			if (res.status === 'fulfilled') {
				entries[id] = res.value;
			} else {
				errors[id] = res.reason instanceof ApiError ? res.reason.message : t('common.loadFailed');
			}
		});
		entriesByBook = entries;
		errorsByBook = errors;
		loading = false;
	}

	let bookKey = $derived(chatLorebooks.map((b) => b.id).join(','));

	$effect(() => {
		const ids = bookKey ? bookKey.split(',').map(Number) : [];
		untrack(() => void load(ids));
	});

	let needle = $derived(query.trim().toLowerCase());

	function matches(entry: LoreEntry): boolean {
		if (!needle) return true;
		return [entry.title, entry.content, ...(entry.keys ?? []), ...(entry.secondary_keys ?? [])]
			.join('\n')
			.toLowerCase()
			.includes(needle);
	}

	function visibleEntries(bookId: number): LoreEntry[] {
		return (entriesByBook[bookId] ?? []).filter(matches);
	}
</script>

<div class="panel-inner">
	{#if chatLorebooks.length === 0}
		<p class="muted empty">{t('panel.loreNoBooks')}</p>
	{:else}
		<input
			type="search"
			class="search"
			placeholder={t('panel.loreSearch')}
			aria-label={t('panel.loreSearch')}
			bind:value={query}
		/>

		{#each chatLorebooks as book (book.id)}
			{@const all = entriesByBook[book.id] ?? []}
			{@const shown = visibleEntries(book.id)}
			{@const collapsed = !needle && collapsedBooks[book.id]}
			<section class="book">
				<div class="book-head">
					<button
						type="button"
						class="book-toggle"
						aria-expanded={!collapsed}
						onclick={() => (collapsedBooks[book.id] = !collapsedBooks[book.id])}
					>
						<Icon name={collapsed ? 'chevron-right' : 'chevron-down'} size={14} />
						<span class="book-name">{book.name}</span>
						<span class="muted count">
							{needle ? `${shown.length}/${all.length}` : all.length}
						</span>
					</button>
					<a
						href={`/lorebooks/${book.id}`}
						class="book-link"
						title={t('panel.loreOpenBook')}
						aria-label={t('panel.loreOpenBook')}
					>
						<Icon name="edit" size={13} />
					</a>
				</div>

				{#if !collapsed}
					{#if errorsByBook[book.id]}
						<p class="muted empty">{errorsByBook[book.id]}</p>
					{:else if loading && !entriesByBook[book.id]}
						<p class="muted empty">{t('common.loading')}</p>
					{:else if shown.length === 0}
						<p class="muted empty">
							{needle ? t('panel.loreNoMatch') : t('lorebook.emptyEntries')}
						</p>
					{:else}
						<ul class="entries">
							{#each shown as entry (entry.id)}
								{@const open = openEntries[entry.id]}
								<li class="entry" class:disabled={!entry.enabled}>
									<button
										type="button"
										class="entry-head"
										aria-expanded={Boolean(open)}
										onclick={() => (openEntries[entry.id] = !open)}
									>
										<span class="entry-title">
											{entry.title || t('lorebook.unnamedEntry')}
										</span>
										{#if entry.constant}
											<span class="badge accent">{t('lorebook.fieldConstant')}</span>
										{/if}
										{#if !entry.enabled}
											<span class="badge">{t('panel.loreDisabled')}</span>
										{/if}
										<span class="badge">{entry.zone}</span>
									</button>
									{#if (entry.keys ?? []).length > 0}
										<div class="keys muted">{entry.keys.join(', ')}</div>
									{/if}
									{#if open}
										<pre class="content">{entry.content}</pre>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				{/if}
			</section>
		{/each}
	{/if}
</div>

<style>
	.panel-inner {
		display: flex;
		flex-direction: column;
		gap: 12px;
		font-size: 12.5px;
	}

	.search {
		width: 100%;
	}

	.empty {
		margin: 0;
		font-size: 12px;
	}

	.book-head {
		display: flex;
		align-items: center;
		gap: 6px;
		margin-bottom: 6px;
	}

	.book-toggle {
		flex: 1;
		min-width: 0;
		justify-content: flex-start;
		gap: 6px;
		padding: 4px 2px;
		border: none;
		background: transparent;
		color: var(--text);
		font-weight: 600;
	}

	.book-toggle:hover:not(:disabled) {
		background: var(--surface-float-hover);
	}

	.book-name {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.count {
		font-weight: 400;
		font-size: 11.5px;
		flex-shrink: 0;
	}

	.book-link {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 26px;
		height: 26px;
		border-radius: var(--radius);
		color: var(--muted);
		flex-shrink: 0;
	}

	.book-link:hover {
		color: var(--text);
		background: var(--surface);
	}

	.entries {
		list-style: none;
		margin: 0;
		padding: 0;
		border-top: 1px solid var(--line);
	}

	.entry {
		border-bottom: 1px solid var(--line);
		padding: 6px 2px;
	}

	.entry.disabled .entry-title {
		color: var(--muted);
		text-decoration: line-through;
	}

	.entry-head {
		width: 100%;
		justify-content: flex-start;
		gap: 6px;
		padding: 2px 4px;
		border: none;
		background: transparent;
		text-align: left;
	}

	.entry-head:hover:not(:disabled) {
		background: var(--surface-float-hover);
	}

	.entry-title {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		font-weight: 500;
	}

	.badge {
		flex-shrink: 0;
		font-size: 10.5px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.badge.accent {
		border-color: var(--accent);
		color: var(--accent);
	}

	.keys {
		font-size: 11.5px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.content {
		margin: 6px 0 2px;
		max-height: 50vh;
		overflow: auto;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: inherit;
		font-size: 12.5px;
		line-height: 1.55;
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 8px;
	}
</style>
