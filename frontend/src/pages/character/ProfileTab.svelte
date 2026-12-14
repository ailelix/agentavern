<script lang="ts">
	import ExpandableTextarea from '../../components/ExpandableTextarea.svelte';
	import Field from '../../components/Field.svelte';
	import Icon from '../../components/Icon.svelte';
	import ImportReportView from '../../components/ImportReport.svelte';
	import Modal from '../../components/Modal.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { CharacterDetail } from '../../lib/types.ts';
	import { navigate } from '../../router.svelte.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		character: CharacterDetail;
		onupdate: (next: CharacterDetail) => void;
	}

	let { character, onupdate }: Props = $props();

	let name = $state('');
	let description = $state('');
	let personality = $state('');
	let scenario = $state('');
	let firstMes = $state('');
	let altGreetings = $state<string[]>([]);
	let mesExample = $state('');
	let systemPrompt = $state('');
	let postHistory = $state('');
	let creatorNotes = $state('');
	let tagsRaw = $state('');
	let saving = $state(false);
	let uploading = $state(false);
	let deleteOpen = $state(false);
	let avatarInput: HTMLInputElement | undefined = $state();

	$effect(() => {
		const c = character;
		name = c.name;
		description = c.description;
		personality = c.personality;
		scenario = c.scenario;
		firstMes = c.first_mes;
		altGreetings = [...(c.alt_greetings ?? [])];
		mesExample = c.mes_example;
		systemPrompt = c.system_prompt;
		postHistory = c.post_history_instructions;
		creatorNotes = c.creator_notes;
		tagsRaw = (c.tags ?? []).join(', ');
	});

	async function save(e: SubmitEvent) {
		e.preventDefault();
		if (!name.trim()) return;
		saving = true;
		try {
			const tags = tagsRaw
				.split(/[,，]/)
				.map((s) => s.trim())
				.filter(Boolean);
			const updated = await api.patchCharacter(character.id, {
				name: name.trim(),
				description,
				personality,
				scenario,
				first_mes: firstMes,
				alt_greetings: altGreetings,
				mes_example: mesExample,
				system_prompt: systemPrompt,
				post_history_instructions: postHistory,
				creator_notes: creatorNotes,
				tags
			});
			onupdate(updated);
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function onAvatarSelected(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		uploading = true;
		try {
			const res = await api.uploadAvatar(character.id, file);
			onupdate({ ...character, avatar: res.avatar });
			toast('ok', t('char.avatarUpdated'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			uploading = false;
		}
	}

	async function confirmDelete() {
		try {
			await api.deleteCharacter(character.id);
			deleteOpen = false;
			toast('ok', t('common.deleted'));
			navigate('/');
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}
</script>

<form class="profile-form" onsubmit={save}>
	<div class="avatar-row">
		<button
			type="button"
			class="avatar-btn"
			disabled={uploading}
			onclick={() => avatarInput?.click()}
		>
			{#if character.avatar}
				<img src={character.avatar} alt={character.name} />
			{:else}
				<span>{character.name.slice(0, 1).toUpperCase()}</span>
			{/if}
		</button>
		<input
			bind:this={avatarInput}
			type="file"
			accept="image/png,image/jpeg,image/webp,image/gif"
			hidden
			onchange={onAvatarSelected}
		/>
		<div class="avatar-info">
			<div class="muted">{t('char.clickAvatarUpload')}</div>
		</div>
	</div>

	<div class="grid-two">
		<Field label={t('char.fieldName')}>
			<input type="text" bind:value={name} required />
		</Field>
		<Field label={t('char.fieldTags')}>
			<input type="text" bind:value={tagsRaw} />
		</Field>
	</div>

	<Field label={t('char.fieldDescription')}>
		<ExpandableTextarea rows={5} label={t('char.fieldDescription')} bind:value={description} />
	</Field>
	<Field label={t('char.fieldPersonality')}>
		<ExpandableTextarea rows={3} label={t('char.fieldPersonality')} bind:value={personality} />
	</Field>
	<Field label={t('char.fieldScenario')}>
		<ExpandableTextarea rows={3} label={t('char.fieldScenario')} bind:value={scenario} />
	</Field>
	<Field label={t('char.fieldFirstMes')}>
		<ExpandableTextarea rows={5} label={t('char.fieldFirstMes')} bind:value={firstMes} />
	</Field>

	<div class="alt-section">
		<div class="alt-head">
			<span class="muted">{t('char.fieldAltGreetings')}</span>
			<button type="button" onclick={() => (altGreetings = [...altGreetings, ''])}>
				<Icon name="plus" size={14} />
				<span>{t('char.addGreeting')}</span>
			</button>
		</div>
		{#each altGreetings as _, idx (idx)}
			<div class="alt-item">
				<ExpandableTextarea
					rows={3}
					label={t('char.fieldAltGreetings')}
					bind:value={altGreetings[idx]}
				/>
				<button
					type="button"
					class="danger"
					aria-label={t('common.delete')}
					onclick={() => (altGreetings = altGreetings.filter((__, i) => i !== idx))}
				>
					<Icon name="delete" size={14} />
				</button>
			</div>
		{/each}
	</div>

	<Field label={t('char.fieldMesExample')}>
		<ExpandableTextarea rows={4} label={t('char.fieldMesExample')} bind:value={mesExample} />
	</Field>
	<Field label={t('char.fieldSystemPrompt')}>
		<ExpandableTextarea rows={3} label={t('char.fieldSystemPrompt')} bind:value={systemPrompt} />
	</Field>
	<Field label={t('char.fieldPostHistory')}>
		<ExpandableTextarea rows={3} label={t('char.fieldPostHistory')} bind:value={postHistory} />
	</Field>
	<Field label={t('char.fieldCreatorNotes')}>
		<ExpandableTextarea rows={3} label={t('char.fieldCreatorNotes')} bind:value={creatorNotes} />
	</Field>

	<div class="form-foot">
		<button type="button" class="danger" onclick={() => (deleteOpen = true)}>
			{t('char.deleteCard')}
		</button>
		<button type="submit" class="primary" disabled={saving}>
			{saving ? t('common.saving') : t('common.save')}
		</button>
	</div>
</form>

<details class="report-fold">
	<summary>{t('char.importReportFold')}</summary>
	<div class="report-inner">
		<ImportReportView report={character.report} hasScripts={character.card_scripts.length > 0} />
	</div>
</details>

<Modal
	open={deleteOpen}
	title={t('char.deleteCard')}
	onclose={() => (deleteOpen = false)}
>
	<p>{t('char.deleteCardConfirm', { name: character.name })}</p>
	{#snippet footer()}
		<button type="button" onclick={() => (deleteOpen = false)}>{t('common.cancel')}</button>
		<button type="button" class="danger" onclick={confirmDelete}>
			{t('common.confirmDelete')}
		</button>
	{/snippet}
</Modal>

<style>
	.profile-form {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.avatar-row {
		display: flex;
		align-items: center;
		gap: 12px;
		margin-bottom: 12px;
	}

	.avatar-btn {
		width: 60px;
		height: 84px;
		padding: 0;
		overflow: hidden;
		background: var(--surface-2);
		border: 1px solid var(--line);
		flex-shrink: 0;
	}

	.avatar-btn img {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}

	.avatar-info {
		font-size: 13px;
	}

	.grid-two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 12px;
	}

	.alt-section {
		display: flex;
		flex-direction: column;
		gap: 8px;
		margin-bottom: 12px;
	}

	.alt-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		font-size: 12.5px;
	}

	.alt-item {
		display: flex;
		gap: 8px;
		align-items: flex-start;
	}

	.alt-item > :global(.expandable-textarea) {
		flex: 1;
		min-width: 0;
	}

	.form-foot {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding-top: 8px;
	}

	.report-fold {
		margin-top: 20px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 10px 12px;
	}

	.report-fold summary {
		cursor: pointer;
		color: var(--muted);
		font-size: 13px;
	}

	.report-inner {
		margin-top: 12px;
		padding-top: 10px;
		border-top: 1px solid var(--line);
	}

	@media (max-width: 767px) {
		.grid-two {
			grid-template-columns: 1fr;
		}
	}
</style>
