<script lang="ts">
	import { t } from '../i18n/index.ts';
	import type { ImportReport } from '../lib/types.ts';

	export interface ZodStatus {
		state: 'parsing' | 'ok' | 'error';
		fieldCount?: number;
		error?: string;
	}

	interface Props {
		report: ImportReport;
		hasScripts?: boolean;
		zodStatus?: ZodStatus | null;
	}

	let { report, hasScripts = false, zodStatus = null }: Props = $props();

	let hasSkipped = $derived(
		Boolean(
			report.skipped_markers?.length ||
				report.dropped_regex?.length ||
				report.assistant_entries?.length
		)
	);

	let hasAnything = $derived(
		Boolean(
			hasScripts ||
				zodStatus ||
				report.warnings?.length ||
				report.mvu ||
				report.era ||
				report.prompt_template?.features?.length ||
				report.prompt_template?.hidden_render_count ||
				report.unsupported_macros?.length ||
				hasSkipped
		)
	);
</script>

<div class="report">
	{#if hasScripts}
		<div class="banner warn">{t('report.securityRisk')}</div>
	{/if}

	{#if zodStatus}
		<div
			class="banner"
			class:ok={zodStatus.state === 'ok'}
			class:err={zodStatus.state === 'error'}
		>
			{#if zodStatus.state === 'parsing'}
				{t('report.zodParsing')}
			{:else if zodStatus.state === 'ok'}
				{t('report.zodOk', { count: zodStatus.fieldCount ?? 0 })}
			{:else}
				{t('report.zodError', { error: zodStatus.error ?? '' })}
			{/if}
		</div>
	{/if}

	{#if report.warnings?.length}
		<section class="sec">
			<h4>{t('report.warnings')}</h4>
			<ul>
				{#each report.warnings as w, i (i)}
					<li>{w}</li>
				{/each}
			</ul>
		</section>
	{/if}

	{#if report.mvu}
		<section class="sec">
			<h4>{t('report.mvu')}</h4>
			<ul class="kv-list">
				{#if report.mvu.signals?.length}
					<li><span>{t('report.mvuSignals')}：</span>{report.mvu.signals.join('、')}</li>
				{/if}
				{#if report.mvu.init_var_entries?.length}
					<li><span>{t('report.mvuInitVar')}：</span>{report.mvu.init_var_entries.join('、')}</li>
				{/if}
				{#if report.mvu.rule_entries?.length}
					<li><span>{t('report.mvuRule')}：</span>{report.mvu.rule_entries.join('、')}</li>
				{/if}
				{#if report.mvu.output_format_entries?.length}
					<li>
						<span>{t('report.mvuOutputFormat')}：</span>{report.mvu.output_format_entries.join('、')}
					</li>
				{/if}
				{#if report.mvu.zod_scripts?.length}
					<li><span>{t('report.mvuZod')}：</span>{report.mvu.zod_scripts.join('、')}</li>
				{/if}
				{#if report.mvu.bundle_scripts?.length}
					<li><span>{t('report.mvuBundle')}：</span>{report.mvu.bundle_scripts.join('、')}</li>
				{/if}
			</ul>
		</section>
	{/if}

	{#if report.era}
		<section class="sec">
			<h4>{t('report.era')}</h4>
			<ul class="kv-list">
				{#if report.era.signals?.length}
					<li><span>{t('report.eraSignals')}：</span>{report.era.signals.join('、')}</li>
				{/if}
				{#if report.era.rule_entries?.length}
					<li><span>{t('report.eraRules')}：</span>{report.era.rule_entries.join('、')}</li>
				{/if}
				{#if report.era.output_format_entries?.length}
					<li>
						<span>{t('report.eraOutputFormat')}：</span>{report.era.output_format_entries.join('、')}
					</li>
				{/if}
				{#if report.era.disabled_entries?.length}
					<li><span>{t('report.eraDisabled')}：</span>{report.era.disabled_entries.join('、')}</li>
				{/if}
				{#if report.era.bundle_scripts?.length}
					<li><span>{t('report.eraBundle')}：</span>{report.era.bundle_scripts.join('、')}</li>
				{/if}
				{#if report.era.unsupported?.length}
					<li><span>{t('report.eraUnsupported')}：</span>{report.era.unsupported.join('、')}</li>
				{/if}
			</ul>
		</section>
	{/if}

	{#if report.prompt_template?.features?.length || report.prompt_template?.hidden_render_count}
		<section class="sec">
			<h4>{t('report.pt')}</h4>
			<ul>
				{#each report.prompt_template?.features ?? [] as f, i (i)}
					<li>
						<code>{f.feature}</code>：{f.handling}
						{#if f.entries?.length}
							<span class="muted">（{f.entries.join('、')}）</span>
						{/if}
					</li>
				{/each}
				{#if report.prompt_template?.hidden_render_count}
					<li>
						{t('report.ptHiddenRender', { count: report.prompt_template.hidden_render_count })}
					</li>
				{/if}
			</ul>
		</section>
	{/if}

	{#if report.unsupported_macros?.length}
		<section class="sec">
			<h4>{t('report.macros')}</h4>
			<ul>
				{#each report.unsupported_macros as m, i (i)}
					<li>{m.location}：<code>{m.macro}</code></li>
				{/each}
			</ul>
		</section>
	{/if}

	{#if hasSkipped}
		<section class="sec">
			<h4>{t('report.skipped')}</h4>
			<ul>
				{#if report.skipped_markers?.length}
					<li>{t('report.skippedMarkers')}：{report.skipped_markers.join('、')}</li>
				{/if}
				{#if report.dropped_regex?.length}
					<li>{t('report.droppedRegex')}：{report.dropped_regex.join('、')}</li>
				{/if}
				{#if report.assistant_entries?.length}
					<li>{t('report.assistantEntries')}：{report.assistant_entries.join('、')}</li>
				{/if}
			</ul>
		</section>
	{/if}

	{#if !hasAnything}
		<p class="muted empty-note">{t('report.clean')}</p>
	{/if}
</div>

<style>
	.report {
		display: flex;
		flex-direction: column;
		gap: 12px;
		font-size: 13px;
	}

	.banner {
		padding: 8px 10px;
		border-radius: var(--radius);
		border: 1px solid var(--line);
		background: var(--surface);
	}

	.banner.warn {
		border-color: var(--warn);
		color: var(--warn);
	}

	.banner.ok {
		border-color: var(--ok);
		color: var(--ok);
	}

	.banner.err {
		border-color: var(--danger);
		color: var(--danger);
	}

	.sec h4 {
		margin: 0 0 4px;
		font-size: 12.5px;
		color: var(--muted);
		font-weight: 600;
	}

	.sec ul {
		margin: 0;
		padding-left: 18px;
		display: flex;
		flex-direction: column;
		gap: 3px;
	}

	.kv-list span {
		color: var(--muted);
	}

	code {
		font-family: var(--font-mono);
		font-size: 12px;
		background: var(--surface-2);
		padding: 1px 4px;
		border-radius: var(--radius);
	}

	.empty-note {
		margin: 0;
	}
</style>
