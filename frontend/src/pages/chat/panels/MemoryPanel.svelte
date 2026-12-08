<script lang="ts">
	import { t } from '../../../i18n/index.ts';
	import type { ChatMemoryResponse, JobInfo } from '../../../lib/types.ts';

	interface Props {
		memoryData: ChatMemoryResponse | null;
		activeJobs: JobInfo[];
	}

	let { memoryData, activeJobs }: Props = $props();

	function jobLabel(job: JobInfo): string {
		if (job.name === 'state_extract') return t('panel.jobStateExtract');
		return t('panel.jobCompaction');
	}
</script>

<div class="panel-inner">
	{#if activeJobs.length > 0}
		<section class="sec">
			<h4>{t('panel.jobsActive')}</h4>
			<div class="jobs">
				{#each activeJobs as job, i (i)}
					<div class="job-row">
						<span class="dot"></span>
						<span>{jobLabel(job)}</span>
						<span class="muted state-tag">
							{job.state === 'running' ? t('panel.jobRunning') : t('panel.jobQueued')}
						</span>
					</div>
				{/each}
			</div>
		</section>
	{/if}

	<section class="sec">
		<h4>{t('panel.memoryTitle')}</h4>
		{#if memoryData?.effective}
			{@const doc = memoryData.effective.document}
			{#if doc.abstract}
				<div class="block">
					<div class="sub">{t('panel.memAbstract')}</div>
					<p class="abstract">{doc.abstract}</p>
				</div>
			{/if}

			{#if doc.profiles?.length}
				<div class="block">
					<div class="sub">{t('panel.memProfiles')}</div>
					<ul>
						{#each doc.profiles as p, i (i)}
							<li><strong>{p.name}</strong>：{p.traits}</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if doc.relationships?.length}
				<div class="block">
					<div class="sub">{t('panel.memRelationships')}</div>
					<ul>
						{#each doc.relationships as r, i (i)}
							<li>{r.a} ↔ {r.b}：{r.relation}</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if doc.timeline?.length}
				<div class="block">
					<div class="sub">{t('panel.memTimeline')}</div>
					<ul>
						{#each doc.timeline as ch, ci (ci)}
							{#each ch.entries as e, ei (ei)}
								<li>
									{#if ch.chapter}[{ch.chapter}] {/if}{e.summary}
									<span class="muted">（#{e.from}–#{e.to}）</span>
								</li>
							{/each}
						{/each}
					</ul>
				</div>
			{/if}

			{#if doc.items?.length}
				<div class="block">
					<div class="sub">{t('panel.memItems')}</div>
					<ul>
						{#each doc.items as it, i (i)}
							<li>
								{it.name}{#if it.holder}（{it.holder}）{/if}{#if it.note}：{it.note}{/if}
							</li>
						{/each}
					</ul>
				</div>
			{/if}
		{:else}
			<p class="muted empty">{t('panel.memEmpty')}</p>
		{/if}

		{#if memoryData?.latest?.pending}
			<details class="pending">
				<summary>{t('panel.memPending')}</summary>
				<pre class="pending-pre">{memoryData.latest.formatted || memoryData.latest.document.abstract}</pre>
			</details>
		{/if}
	</section>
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

	.jobs {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.job-row {
		display: flex;
		align-items: center;
		gap: 6px;
		padding: 6px 8px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
	}

	.dot {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: var(--accent);
	}

	.state-tag {
		margin-left: auto;
		font-size: 11.5px;
	}

	.block {
		margin-bottom: 12px;
	}

	.sub {
		color: var(--muted);
		font-size: 11.5px;
		margin-bottom: 3px;
	}

	.abstract {
		margin: 0;
		white-space: pre-wrap;
	}

	ul {
		margin: 0;
		padding-left: 16px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.empty {
		margin: 0;
	}

	.pending {
		margin-top: 8px;
	}

	.pending summary {
		cursor: pointer;
		color: var(--warn);
	}

	.pending-pre {
		margin: 6px 0 0;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: var(--font-mono);
		font-size: 11.5px;
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 8px;
	}
</style>
