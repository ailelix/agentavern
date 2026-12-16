<script lang="ts">
	import EmptyState from './EmptyState.svelte';
	import Field from './Field.svelte';
	import Icon from './Icon.svelte';
	import Toggle from './Toggle.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import type { RegexScript } from '../lib/types.ts';
	import { toast } from '../stores/toast.svelte.ts';

	interface Props {
		scope: 'global' | 'preset' | 'character';
		ownerId: number;
		scripts: RegexScript[];
		onchange: (scripts: RegexScript[]) => void;
		dividers?: boolean;
	}

	let { scope, ownerId, scripts, onchange, dividers = true }: Props = $props();

	let creating = $state(false);
	let expandedId = $state<number | null>(null);

	// New form state
	let name = $state('');
	let findRegex = $state('');
	let replaceString = $state('');
	let trimRaw = $state('');
	let displayOnly = $state(true);
	let promptOnly = $state(false);
	let minDepth = $state('');
	let maxDepth = $state('');
	let placeUser = $state(true);
	let placeAI = $state(true);
	let runOnEdit = $state(false);
	let substituteRegex = $state(0);
	let submitting = $state(false);

	// Edit form state
	let editName = $state('');
	let editFindRegex = $state('');
	let editReplaceString = $state('');
	let editTrimRaw = $state('');
	let editDisplayOnly = $state(true);
	let editPromptOnly = $state(false);
	let editMinDepth = $state('');
	let editMaxDepth = $state('');
	let editPlaceUser = $state(true);
	let editPlaceAI = $state(true);
	let editRunOnEdit = $state(false);
	let editSubstituteRegex = $state(0);
	let savingEdit = $state(false);

	function resetForm() {
		name = '';
		findRegex = '';
		replaceString = '';
		trimRaw = '';
		displayOnly = true;
		promptOnly = false;
		minDepth = '';
		maxDepth = '';
		placeUser = true;
		placeAI = true;
		runOnEdit = false;
		substituteRegex = 0;
	}

	function toggleExpand(sc: RegexScript) {
		if (expandedId === sc.id) {
			expandedId = null;
			return;
		}
		expandedId = sc.id;
		editName = sc.name;
		editFindRegex = sc.find_regex;
		editReplaceString = sc.replace_string;
		editTrimRaw = (sc.trim_strings ?? []).join('\n');
		editDisplayOnly = sc.display_only;
		editPromptOnly = sc.prompt_only;
		editMinDepth = sc.min_depth !== null ? String(sc.min_depth) : '';
		editMaxDepth = sc.max_depth !== null ? String(sc.max_depth) : '';
		editPlaceUser = (sc.placement ?? []).includes(1);
		editPlaceAI = (sc.placement ?? []).includes(2);
		editRunOnEdit = sc.run_on_edit;
		editSubstituteRegex = sc.substitute_regex ?? 0;
	}

	function parseOptDepth(raw: string): number | null {
		const trimmed = raw.trim();
		if (trimmed === '') return null;
		const n = Number(trimmed);
		return Number.isFinite(n) ? Math.round(n) : null;
	}

	function parseTrims(raw: string): string[] {
		return raw
			.split('\n')
			.map((s) => s.trim())
			.filter(Boolean);
	}

	async function toggleDisabled(sc: RegexScript) {
		try {
			const updated = await api.patchRegex(sc.id, { disabled: !sc.disabled });
			onchange(scripts.map((x) => (x.id === sc.id ? updated : x)));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function saveEdit(sc: RegexScript) {
		if (!editName.trim() || !editFindRegex) return;
		savingEdit = true;
		try {
			const placement: number[] = [];
			if (editPlaceUser) placement.push(1);
			if (editPlaceAI) placement.push(2);

			const updated = await api.patchRegex(sc.id, {
				name: editName.trim(),
				find_regex: editFindRegex,
				replace_string: editReplaceString,
				trim_strings: parseTrims(editTrimRaw),
				placement,
				display_only: editDisplayOnly,
				prompt_only: editPromptOnly,
				min_depth: parseOptDepth(editMinDepth),
				max_depth: parseOptDepth(editMaxDepth),
				run_on_edit: editRunOnEdit,
				substitute_regex: editSubstituteRegex
			});
			onchange(scripts.map((x) => (x.id === sc.id ? updated : x)));
			expandedId = null;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			savingEdit = false;
		}
	}

	async function remove(sc: RegexScript) {
		try {
			await api.deleteRegex(sc.id);
			onchange(scripts.filter((x) => x.id !== sc.id));
			if (expandedId === sc.id) expandedId = null;
			toast('ok', t('common.deleted'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function submitNew(e: SubmitEvent) {
		e.preventDefault();
		if (!name.trim() || !findRegex) return;
		submitting = true;
		try {
			const placement: number[] = [];
			if (placeUser) placement.push(1);
			if (placeAI) placement.push(2);

			const created = await api.createRegex({
				scope,
				owner_id: scope === 'global' ? 0 : ownerId,
				name: name.trim(),
				find_regex: findRegex,
				replace_string: replaceString,
				trim_strings: parseTrims(trimRaw),
				placement,
				display_only: displayOnly,
				prompt_only: promptOnly,
				min_depth: parseOptDepth(minDepth),
				max_depth: parseOptDepth(maxDepth),
				disabled: false,
				run_on_edit: runOnEdit,
				substitute_regex: substituteRegex,
				order: scripts.length
			});
			onchange([...scripts, created]);
			resetForm();
			creating = false;
			toast('ok', t('common.saved'));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			submitting = false;
		}
	}
</script>

<div class="rx-wrap" class:dividers>
	<div class="rx-head">
		<h3>{t('regex.title')}</h3>
		<button type="button" onclick={() => (creating = !creating)}>
			<Icon name="plus" size={14} />
			<span>{t('regex.new')}</span>
		</button>
	</div>

	{#if creating}
		<form class="rx-form" onsubmit={submitNew}>
			<div class="grid-two">
				<Field label={t('regex.name')}>
					<input type="text" bind:value={name} required />
				</Field>
				<Field label={t('regex.find')}>
					<input type="text" bind:value={findRegex} required />
				</Field>
			</div>
			<Field label={t('regex.replace')}>
				<textarea rows="2" bind:value={replaceString}></textarea>
			</Field>
			<div class="grid-three">
				<Field label={t('regex.minDepth')}>
					<input type="number" bind:value={minDepth} />
				</Field>
				<Field label={t('regex.maxDepth')}>
					<input type="number" bind:value={maxDepth} />
				</Field>
				<Field label={t('regex.substituteRegex')}>
					<select bind:value={substituteRegex}>
						<option value={0}>{t('regex.subNone')}</option>
						<option value={1}>{t('regex.subRaw')}</option>
						<option value={2}>{t('regex.subEscaped')}</option>
					</select>
				</Field>
			</div>
			<Field label={t('regex.trim')}>
				<textarea rows="2" bind:value={trimRaw}></textarea>
			</Field>
			<div class="flags">
				<label class="flag">
					<Toggle checked={displayOnly} onchange={(v) => (displayOnly = v)} />
					<span>{t('regex.displayOnly')}</span>
				</label>
				<label class="flag">
					<Toggle checked={promptOnly} onchange={(v) => (promptOnly = v)} />
					<span>{t('regex.promptOnly')}</span>
				</label>
				<label class="flag">
					<Toggle checked={runOnEdit} onchange={(v) => (runOnEdit = v)} />
					<span>{t('regex.runOnEdit')}</span>
				</label>
				<label class="flag">
					<input type="checkbox" bind:checked={placeUser} />
					<span>{t('regex.placeUser')}</span>
				</label>
				<label class="flag">
					<input type="checkbox" bind:checked={placeAI} />
					<span>{t('regex.placeAI')}</span>
				</label>
			</div>
			<div class="form-actions">
				<button type="button" onclick={() => (creating = false)}>{t('common.cancel')}</button>
				<button type="submit" class="primary" disabled={submitting}>
					{submitting ? t('common.saving') : t('common.create')}
				</button>
			</div>
		</form>
	{/if}

	{#if scripts.length === 0}
		<EmptyState title={t('regex.empty')} />
	{:else}
		<div class="rx-list">
			{#each scripts as sc (sc.id)}
				<div class="rx-item">
					<div class="rx-row">
						<button type="button" class="rx-title" onclick={() => toggleExpand(sc)}>
							<span class:disabled-text={sc.disabled}>{sc.name}</span>
							<code class="pattern">{sc.find_regex}</code>
						</button>
						<Toggle checked={!sc.disabled} onchange={() => toggleDisabled(sc)} />
						<button
							type="button"
							class="icon-del"
							aria-label={t('common.delete')}
							onclick={() => remove(sc)}
						>
							<Icon name="delete" size={14} />
						</button>
					</div>
					{#if expandedId === sc.id}
						<form
							class="rx-detail"
							onsubmit={(e) => {
								e.preventDefault();
								void saveEdit(sc);
							}}
						>
							<div class="grid-two">
								<Field label={t('regex.name')}>
									<input type="text" bind:value={editName} required />
								</Field>
								<Field label={t('regex.find')}>
									<input type="text" bind:value={editFindRegex} required />
								</Field>
							</div>
							<Field label={t('regex.replace')}>
								<textarea rows="2" bind:value={editReplaceString}></textarea>
							</Field>
							<div class="grid-three">
								<Field label={t('regex.minDepth')}>
									<input type="number" bind:value={editMinDepth} />
								</Field>
								<Field label={t('regex.maxDepth')}>
									<input type="number" bind:value={editMaxDepth} />
								</Field>
								<Field label={t('regex.substituteRegex')}>
									<select bind:value={editSubstituteRegex}>
										<option value={0}>{t('regex.subNone')}</option>
										<option value={1}>{t('regex.subRaw')}</option>
										<option value={2}>{t('regex.subEscaped')}</option>
									</select>
								</Field>
							</div>
							<Field label={t('regex.trim')}>
								<textarea rows="2" bind:value={editTrimRaw}></textarea>
							</Field>
							<div class="flags">
								<label class="flag">
									<Toggle checked={editDisplayOnly} onchange={(v) => (editDisplayOnly = v)} />
									<span>{t('regex.displayOnly')}</span>
								</label>
								<label class="flag">
									<Toggle checked={editPromptOnly} onchange={(v) => (editPromptOnly = v)} />
									<span>{t('regex.promptOnly')}</span>
								</label>
								<label class="flag">
									<Toggle checked={editRunOnEdit} onchange={(v) => (editRunOnEdit = v)} />
									<span>{t('regex.runOnEdit')}</span>
								</label>
								<label class="flag">
									<input type="checkbox" bind:checked={editPlaceUser} />
									<span>{t('regex.placeUser')}</span>
								</label>
								<label class="flag">
									<input type="checkbox" bind:checked={editPlaceAI} />
									<span>{t('regex.placeAI')}</span>
								</label>
							</div>
							<div class="form-actions">
								<button type="button" onclick={() => (expandedId = null)}>
									{t('common.cancel')}
								</button>
								<button type="submit" class="primary" disabled={savingEdit}>
									{savingEdit ? t('common.saving') : t('common.save')}
								</button>
							</div>
						</form>
					{/if}
				</div>
			{/each}
		</div>
	{/if}
</div>

<style>
	.rx-wrap {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}

	.rx-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.rx-head h3 {
		margin: 0;
		font-size: 14px;
		font-weight: 600;
	}

	.rx-form {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 12px;
	}

	.grid-two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 10px;
	}

	.grid-three {
		display: grid;
		grid-template-columns: 1fr 1fr 1fr;
		gap: 10px;
	}

	.flags {
		display: flex;
		flex-wrap: wrap;
		gap: 14px;
		margin-bottom: 12px;
		font-size: 13px;
	}

	.flag {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		cursor: pointer;
	}

	.flag input[type='checkbox'] {
		width: auto;
	}

	.form-actions {
		display: flex;
		justify-content: flex-end;
		gap: 8px;
	}

	.dividers .rx-list {
		border-top: 1px solid var(--line);
	}

	.dividers .rx-item {
		border-bottom: 1px solid var(--line);
	}

	.rx-row {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 8px 2px;
	}

	.rx-title {
		flex: 1;
		min-width: 0;
		border: none;
		background: transparent;
		padding: 2px 4px;
		justify-content: flex-start;
		text-align: left;
		gap: 8px;
	}

	.rx-title:hover {
		background: var(--surface);
	}

	.disabled-text {
		color: var(--muted);
		text-decoration: line-through;
	}

	.pattern {
		font-family: var(--font-mono);
		font-size: 12px;
		color: var(--muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.icon-del {
		padding: 4px;
		border-color: transparent;
		color: var(--muted);
	}

	.icon-del:hover {
		color: var(--danger);
	}

	.rx-detail {
		padding: 12px;
		background: var(--surface);
		font-size: 12.5px;
	}

	.dividers .rx-detail {
		border-top: 1px solid var(--line);
	}

	@media (max-width: 767px) {
		.grid-two,
		.grid-three {
			grid-template-columns: 1fr;
		}
	}
</style>
