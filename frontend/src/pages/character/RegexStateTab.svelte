<script lang="ts">
	import { untrack } from 'svelte';
	import RegexList from '../../components/RegexList.svelte';
	import Toggle from '../../components/Toggle.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type {
		CardScriptSummary,
		CharacterDetail,
		CharacterStateTemplate,
		RegexScript
	} from '../../lib/types.ts';
	import { extractAndSaveZodSchema } from '../../lib/zodExtract.ts';
	import { toast } from '../../stores/toast.svelte.ts';
	import { flattenStateTemplate } from './stateTemplate.ts';

	interface Props {
		character: CharacterDetail;
		regexScripts: RegexScript[];
		onregexChange: (scripts: RegexScript[]) => void;
		onreload: () => Promise<void>;
	}

	let { character, regexScripts, onregexChange, onreload }: Props = $props();

	let zodParsing = $state(false);
	let zodMessage = $state('');
	let templateDetail = $state<CharacterStateTemplate | null>(null);
	let loadingTemplate = $state(false);

	let templateRows = $derived(
		templateDetail ? flattenStateTemplate(templateDetail.schema, templateDetail.initial) : []
	);

	async function loadTemplate(charId: number, hasTpl: boolean) {
		if (!hasTpl) {
			templateDetail = null;
			return;
		}
		loadingTemplate = true;
		try {
			templateDetail = await api.getCharacterStateTemplate(charId);
		} catch {
			templateDetail = null;
		} finally {
			loadingTemplate = false;
		}
	}

	$effect(() => {
		const charId = character.id;
		const hasTpl = character.state_template !== null;
		untrack(() => void loadTemplate(charId, hasTpl));
	});

	async function toggleScript(sc: CardScriptSummary) {
		try {
			const updated = await api.patchCardScript(sc.id, !sc.enabled);
			character.card_scripts = character.card_scripts.map((x) => (x.id === sc.id ? updated : x));
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		}
	}

	async function reparseZod() {
		if (zodParsing) return;
		zodParsing = true;
		zodMessage = '';
		try {
			const res = await extractAndSaveZodSchema(character.id);
			if (res.ok) {
				zodMessage = t('char.zodUpdated', {
					fields: res.fieldCount ?? 0,
					tuples: res.tupleCount ?? 0
				});
				await onreload();
				await loadTemplate(character.id, true);
				toast('ok', zodMessage);
			} else {
				zodMessage = res.error || t('common.saveFailed');
				toast('error', zodMessage);
			}
		} catch (err) {
			zodMessage = err instanceof Error ? err.message : String(err);
			toast('error', zodMessage);
		} finally {
			zodParsing = false;
		}
	}
</script>

<div class="rs-wrap">
	<section class="sec">
		<RegexList
			scope="character"
			ownerId={character.id}
			scripts={regexScripts}
			onchange={onregexChange}
		/>
	</section>

	{#if character.card_scripts.length > 0}
		<section class="sec">
			<div class="sec-head">
				<h3>{t('char.cardScripts')}</h3>
				{#if character.card_scripts.some((s) => s.is_mvu_zod)}
					<button type="button" disabled={zodParsing} onclick={reparseZod}>
						{zodParsing ? t('char.parsingZod') : t('char.reparseZod')}
					</button>
				{/if}
			</div>
			{#if zodMessage}
				<div class="note-box">{zodMessage}</div>
			{/if}
			<div class="script-list">
				{#each character.card_scripts as sc (sc.id)}
					<div class="script-row">
						<span class="script-name">{sc.name || `#${sc.id}`}</span>
						{#if sc.is_mvu_bundle}
							<span class="badge">MVU</span>
						{/if}
						{#if sc.is_mvu_zod}
							<span class="badge">Zod</span>
						{/if}
						{#if sc.is_era_bundle}
							<span class="badge">ERA</span>
						{/if}
						<Toggle checked={sc.enabled} onchange={() => toggleScript(sc)} />
					</div>
				{/each}
			</div>
		</section>
	{/if}

	<section class="sec">
		<h3>{t('char.stateTemplate')}</h3>
		{#if character.state_template}
			<div class="stats-grid">
				<div class="stat-item">
					<span class="muted">{t('char.stateFields')}</span>
					<strong>{character.state_template.field_count}</strong>
				</div>
				<div class="stat-item">
					<span class="muted">{t('char.stateTuples')}</span>
					<strong>{character.state_template.tuple_count}</strong>
				</div>
			</div>
			{#if character.state_template.zod_warnings?.length}
				<ul class="warn-list">
					{#each character.state_template.zod_warnings as w, i (i)}
						<li>{w}</li>
					{/each}
				</ul>
			{/if}

			{#if loadingTemplate}
				<p class="muted note">{t('common.loading')}</p>
			{:else if templateRows.length > 0}
				<div class="tpl-table-wrap">
					<table class="tpl-table">
						<thead>
							<tr>
								<th>{t('char.colPath')}</th>
								<th>{t('char.colType')}</th>
								<th>{t('char.colInitial')}</th>
								<th>{t('char.colRange')}</th>
								<th>{t('char.colRule')}</th>
							</tr>
						</thead>
						<tbody>
							{#each templateRows as row (row.path)}
								<tr>
									<td><code>{row.path}</code></td>
									<td class="muted">{row.type}</td>
									<td>{row.initial}</td>
									<td class="muted">{row.range}</td>
									<td class="rule-cell">{row.rule}</td>
								</tr>
							{/each}
						</tbody>
					</table>
				</div>
			{/if}
		{:else}
			<p class="muted note">{t('char.noStateTemplate')}</p>
		{/if}
	</section>

	{#if character.report.mvu}
		<section class="sec">
			<h3>{t('char.mvuReport')}</h3>
			<ul class="mvu-list">
				{#if character.report.mvu.signals?.length}
					<li>
						<span class="muted">{t('report.mvuSignals')}：</span>
						{character.report.mvu.signals.join('、')}
					</li>
				{/if}
				{#if character.report.mvu.init_var_entries?.length}
					<li>
						<span class="muted">{t('report.mvuInitVar')}：</span>
						{character.report.mvu.init_var_entries.join('、')}
					</li>
				{/if}
				{#if character.report.mvu.rule_entries?.length}
					<li>
						<span class="muted">{t('report.mvuRule')}：</span>
						{character.report.mvu.rule_entries.join('、')}
					</li>
				{/if}
				{#if character.report.mvu.output_format_entries?.length}
					<li>
						<span class="muted">{t('report.mvuOutputFormat')}：</span>
						{character.report.mvu.output_format_entries.join('、')}
					</li>
				{/if}
				{#if character.report.mvu.zod_scripts?.length}
					<li>
						<span class="muted">{t('report.mvuZod')}：</span>
						{character.report.mvu.zod_scripts.join('、')}
					</li>
				{/if}
				{#if character.report.mvu.bundle_scripts?.length}
					<li>
						<span class="muted">{t('report.mvuBundle')}：</span>
						{character.report.mvu.bundle_scripts.join('、')}
					</li>
				{/if}
			</ul>
		</section>
	{/if}

	{#if character.report.era}
		<section class="sec">
			<h3>{t('char.eraReport')}</h3>
			<ul class="mvu-list">
				{#if character.report.era.signals?.length}
					<li>
						<span class="muted">{t('report.eraSignals')}：</span>
						{character.report.era.signals.join('、')}
					</li>
				{/if}
				{#if character.report.era.output_format_entries?.length}
					<li>
						<span class="muted">{t('report.eraOutputFormat')}：</span>
						{character.report.era.output_format_entries.join('、')}
					</li>
				{/if}
				{#if character.report.era.disabled_entries?.length}
					<li>
						<span class="muted">{t('report.eraDisabled')}：</span>
						{character.report.era.disabled_entries.join('、')}
					</li>
				{/if}
				{#if character.report.era.bundle_scripts?.length}
					<li>
						<span class="muted">{t('report.eraBundle')}：</span>
						{character.report.era.bundle_scripts.join('、')}
					</li>
				{/if}
				{#if character.report.era.unsupported?.length}
					<li>
						<span class="muted">{t('report.eraUnsupported')}：</span>
						{character.report.era.unsupported.join('、')}
					</li>
				{/if}
			</ul>
		</section>
	{/if}
</div>

<style>
	.rs-wrap {
		display: flex;
		flex-direction: column;
		gap: 20px;
	}

	.sec {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.sec h3 {
		margin: 0;
		font-size: 14px;
		font-weight: 600;
	}

	.sec-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}

	.script-list {
		border-top: 1px solid var(--line);
	}

	.script-row {
		display: flex;
		align-items: center;
		gap: 8px;
		padding: 8px 2px;
		border-bottom: 1px solid var(--line);
	}

	.script-name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.badge {
		font-size: 11px;
		padding: 1px 6px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.stats-grid {
		display: flex;
		gap: 16px;
	}

	.stat-item {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 8px 14px;
		display: flex;
		align-items: center;
		gap: 10px;
	}

	.warn-list {
		margin: 0;
		padding-left: 18px;
		color: var(--warn);
		font-size: 13px;
	}

	.tpl-table-wrap {
		overflow-x: auto;
		border: 1px solid var(--line);
		border-radius: var(--radius);
	}

	.tpl-table {
		width: 100%;
		border-collapse: collapse;
		font-size: 12.5px;
		text-align: left;
	}

	.tpl-table th,
	.tpl-table td {
		padding: 7px 10px;
		border-bottom: 1px solid var(--line);
		vertical-align: top;
	}

	.tpl-table tr:last-child td {
		border-bottom: none;
	}

	.tpl-table th {
		background: var(--surface);
		color: var(--muted);
		font-weight: 500;
		white-space: nowrap;
	}

	.tpl-table code {
		font-family: var(--font-mono);
		font-size: 12px;
	}

	.rule-cell {
		min-width: 140px;
		white-space: pre-wrap;
	}

	.mvu-list {
		margin: 0;
		padding-left: 18px;
		font-size: 13px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.note {
		margin: 0;
		font-size: 12.5px;
	}

	.note-box {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 6px 10px;
		font-size: 13px;
	}
</style>
