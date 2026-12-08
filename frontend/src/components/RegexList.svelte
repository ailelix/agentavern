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
	}

	let { scope, ownerId, scripts, onchange }: Props = $props();

	let creating = $state(false);
	let expandedId = $state<number | null>(null);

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
	let submitting = $state(false);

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
	}

	async function toggleDisabled(sc: RegexScript) {
		try {
			const updated = await api.patchRegex(sc.id, !sc.disabled);
			onchange(scripts.map((x) => (x.id === sc.id ? updated : x)));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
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
			const parsedMin = minDepth.trim() === '' ? null : Number(minDepth);
			const parsedMax = maxDepth.trim() === '' ? null : Number(maxDepth);

			const created = await api.createRegex({
				scope,
				owner_id: scope === 'global' ? 0 : ownerId,
				name: name.trim(),
				find_regex: findRegex,
				replace_string: replaceString,
				trim_strings: trimRaw
					.split('\n')
					.map((s) => s.trim())
					.filter(Boolean),
				placement,
				display_only: displayOnly,
				prompt_only: promptOnly,
				min_depth: parsedMin !== null && Number.isFinite(parsedMin) ? parsedMin : null,
				max_depth: parsedMax !== null && Number.isFinite(parsedMax) ? parsedMax : null,
				disabled: false,
				run_on_edit: false,
				substitute_regex: 0,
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

<div class="rx-wrap">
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
			<div class="grid-two">
				<Field label={t('regex.minDepth')}>
					<input type="number" bind:value={minDepth} />
				</Field>
				<Field label={t('regex.maxDepth')}>
					<input type="number" bind:value={maxDepth} />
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
						<button
							type="button"
							class="rx-title"
							onclick={() => (expandedId = expandedId === sc.id ? null : sc.id)}
						>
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
						<div class="rx-detail">
							<div><span class="muted">{t('regex.find')}：</span><code>{sc.find_regex}</code></div>
							<div>
								<span class="muted">{t('regex.replace')}：</span>
								<code>{sc.replace_string || '""'}</code>
							</div>
							<div class="muted note">{t('regex.editUnsupportedNote')}</div>
						</div>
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

	.rx-list {
		border-top: 1px solid var(--line);
	}

	.rx-item {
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
		background: transparent;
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
		padding: 8px 10px 10px;
		background: var(--surface);
		border-top: 1px solid var(--line);
		font-size: 12.5px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.rx-detail code {
		font-family: var(--font-mono);
		word-break: break-all;
	}

	.note {
		font-size: 12px;
		margin-top: 4px;
	}

	@media (max-width: 767px) {
		.grid-two {
			grid-template-columns: 1fr;
		}
	}
</style>
