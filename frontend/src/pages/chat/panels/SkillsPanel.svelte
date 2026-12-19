<script lang="ts">
	import { untrack } from 'svelte';
	import Toggle from '../../../components/Toggle.svelte';
	import { t } from '../../../i18n/index.ts';
	import { api, ApiError } from '../../../lib/api.ts';
	import { formatTokens } from '../../../lib/skills.ts';
	import type { Skill } from '../../../lib/types.ts';
	import { navigate } from '../../../router.svelte.ts';
	import { toast } from '../../../stores/toast.svelte.ts';

	interface Props {
		chatId: number;
	}

	let { chatId }: Props = $props();

	let allSkills = $state<Skill[]>([]);
	let enabledIds = $state<number[]>([]);
	let loading = $state(true);
	let saving = $state(false);

	async function load(id: number) {
		loading = true;
		try {
			const [skills, bound] = await Promise.all([api.listSkills(), api.getChatSkills(id)]);
			allSkills = skills;
			enabledIds = bound.map((s) => s.id).sort((a, b) => a - b);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		const id = chatId;
		untrack(() => void load(id));
	});

	const enabledSet = $derived(new Set(enabledIds));
	const enabledTokens = $derived(
		allSkills.filter((s) => enabledSet.has(s.id)).reduce((sum, s) => sum + s.tokens, 0)
	);

	async function toggleSkill(skillId: number, checked: boolean) {
		if (saving) return;
		const prev = enabledIds;
		const nextSet = new Set(prev);
		if (checked) {
			nextSet.add(skillId);
		} else {
			nextSet.delete(skillId);
		}
		const next = Array.from(nextSet).sort((a, b) => a - b);
		enabledIds = next;
		saving = true;
		try {
			const saved = await api.setChatSkills(chatId, next);
			enabledIds = saved.map((s) => s.id).sort((a, b) => a - b);
		} catch (err) {
			enabledIds = prev;
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}
</script>

<div class="panel-inner">
	{#if loading}
		<p class="muted empty">{t('common.loading')}</p>
	{:else if allSkills.length === 0}
		<div class="empty-box">
			<p class="muted empty">{t('panel.skillsEmpty')}</p>
			<button type="button" onclick={() => navigate('/settings')}>
				{t('panel.skillsGoSettings')}
			</button>
		</div>
	{:else}
		<p class="muted hint">
			{t('panel.skillsTokenHint', { total: formatTokens(enabledTokens) })}
		</p>
		<ul class="skills-list">
			{#each allSkills as sk (sk.id)}
				{@const on = enabledSet.has(sk.id)}
				<li class="skill-item">
					<div class="skill-meta">
						<div class="skill-name">{sk.name}</div>
						{#if sk.description}
							<div class="skill-desc muted">{sk.description}</div>
						{/if}
					</div>
					<Toggle
						checked={on}
						label={sk.name}
						disabled={saving}
						onchange={(v) => void toggleSkill(sk.id, v)}
					/>
				</li>
			{/each}
		</ul>
	{/if}
</div>

<style>
	.panel-inner {
		display: flex;
		flex-direction: column;
		gap: 12px;
		font-size: 12.5px;
	}

	.hint,
	.empty {
		margin: 0;
		font-size: 12px;
		line-height: 1.5;
	}

	.empty-box {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: 10px;
	}

	.skills-list {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.skill-item {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		padding: 10px 12px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--bg-soft);
	}

	.skill-meta {
		min-width: 0;
		flex: 1;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}

	.skill-name {
		font-weight: 500;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.skill-desc {
		font-size: 12px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
</style>
