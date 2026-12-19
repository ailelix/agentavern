<script lang="ts">
	import { onMount } from 'svelte';
	import EditorModal from '../../components/EditorModal.svelte';
	import EmptyState from '../../components/EmptyState.svelte';
	import Field from '../../components/Field.svelte';
	import Icon from '../../components/Icon.svelte';
	import SkillInstallModal from './SkillInstallModal.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import { formatTokens } from '../../lib/skills.ts';
	import type { Skill } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	let skills = $state<Skill[]>([]);
	let loading = $state(true);
	let installOpen = $state(false);
	let refreshingId = $state<number | null>(null);

	// EditorModal state
	let editingSkill = $state<Skill | null>(null);
	let editName = $state('');
	let editDesc = $state('');
	let editContent = $state('');
	let origName = $state('');
	let origDesc = $state('');
	let origContent = $state('');
	let savingEdit = $state(false);

	const editDirty = $derived(
		editName !== origName || editDesc !== origDesc || editContent !== origContent
	);

	async function loadSkills() {
		loading = true;
		try {
			skills = await api.listSkills();
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadSkills();
	});

	async function openEdit(sk: Skill) {
		try {
			const full = await api.getSkill(sk.id);
			editingSkill = full;
			editName = full.name;
			editDesc = full.description;
			editContent = full.content ?? '';
			origName = editName;
			origDesc = editDesc;
			origContent = editContent;
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		}
	}

	async function saveEdit() {
		if (!editingSkill || savingEdit) return;
		savingEdit = true;
		try {
			const updated = await api.updateSkill(editingSkill.id, {
				name: editName.trim(),
				description: editDesc.trim(),
				content: editContent
			});
			skills = skills.map((s) => (s.id === updated.id ? updated : s));
			editingSkill = null;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			savingEdit = false;
		}
	}

	async function refresh(sk: Skill) {
		if (refreshingId !== null) return;
		refreshingId = sk.id;
		try {
			const updated = await api.refreshSkill(sk.id);
			skills = skills.map((s) => (s.id === updated.id ? updated : s));
			toast('ok', t('settings.skillsRefreshed'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			refreshingId = null;
		}
	}

	async function remove(sk: Skill) {
		if (!window.confirm(t('settings.skillsDeleteConfirm'))) return;
		try {
			await api.deleteSkill(sk.id);
			skills = skills.filter((s) => s.id !== sk.id);
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	function handleInstalled() {
		void loadSkills();
	}
</script>

<section id="sec-skills" class="group">
	<div class="group-head">
		<h2>{t('settings.secSkills')}</h2>
		<button type="button" onclick={() => (installOpen = true)}>
			<Icon name="plus" size={14} />
			<span>{t('settings.skillsInstall')}</span>
		</button>
	</div>

	{#if loading}
		<p class="muted">{t('common.loading')}</p>
	{:else if skills.length === 0}
		<EmptyState title={t('settings.skillsEmpty')} />
	{:else}
		<div class="skill-list">
			{#each skills as sk (sk.id)}
				<div class="skill-row">
					<div class="skill-info">
						<div class="skill-title">
							<strong>{sk.name}</strong>
							<span class="badge">{formatTokens(sk.tokens)}</span>
						</div>
						{#if sk.description}
							<div class="muted skill-desc">{sk.description}</div>
						{/if}
						{#if sk.source_url}
							<div class="muted skill-source" title={sk.source_url}>{sk.source_url}</div>
						{/if}
					</div>
					<div class="skill-actions">
						{#if sk.source_url}
							<button
								type="button"
								disabled={refreshingId === sk.id}
								onclick={() => refresh(sk)}
							>
								{refreshingId === sk.id ? t('settings.skillsRefreshing') : t('settings.skillsRefresh')}
							</button>
						{/if}
						<button type="button" onclick={() => openEdit(sk)}>
							{t('common.edit')}
						</button>
						<button type="button" class="danger" onclick={() => remove(sk)}>
							{t('common.delete')}
						</button>
					</div>
				</div>
			{/each}
		</div>
	{/if}
</section>

<SkillInstallModal
	open={installOpen}
	onclose={() => (installOpen = false)}
	oninstalled={handleInstalled}
/>

<EditorModal
	open={editingSkill !== null}
	title={t('settings.skillsEditTitle')}
	dirty={editDirty}
	saving={savingEdit}
	onsave={saveEdit}
	onclose={() => (editingSkill = null)}
>
	{#snippet fields()}
		<div class="edit-fields">
			<Field label={t('settings.skillsName')}>
				<input type="text" bind:value={editName} />
			</Field>
			<Field label={t('settings.skillsDescription')}>
				<input type="text" bind:value={editDesc} />
			</Field>
		</div>
	{/snippet}
	<textarea class="editor-fill" bind:value={editContent}></textarea>
</EditorModal>

<style>
	.group {
		border-top: 1px solid var(--line);
		padding-top: 18px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.group h2 {
		margin: 0 0 4px;
		font-size: 16px;
	}

	.group-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.skill-list {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.skill-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--bg-soft);
	}

	.skill-info {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
		flex: 1;
	}

	.skill-title {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}

	.badge {
		font-size: 11px;
		color: var(--muted);
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: 999px;
	}

	.skill-desc,
	.skill-source {
		font-size: 12px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.skill-source {
		font-family: var(--font-mono);
	}

	.skill-actions {
		display: flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
		flex-wrap: wrap;
	}

	.edit-fields {
		display: grid;
		grid-template-columns: repeat(2, minmax(0, 1fr));
		gap: 12px;
	}

	@media (max-width: 767px) {
		.skill-row {
			flex-direction: column;
			align-items: stretch;
		}

		.skill-actions {
			justify-content: flex-end;
		}

		.edit-fields {
			grid-template-columns: 1fr;
		}
	}
</style>
