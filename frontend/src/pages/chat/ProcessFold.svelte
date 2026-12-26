<script lang="ts">
	import { t } from '../../i18n/index.ts';
	import type { MessageRevision, ToolStep } from '../../lib/types.ts';
	import { formatToolEventLine, processSummary, revisionLines } from './stream.ts';

	interface Props {
		scratch: string;
		toolSteps: ToolStep[];
		revisions?: MessageRevision[];
		onopenDetails?: () => void;
	}

	let { scratch, toolSteps, revisions = [], onopenDetails }: Props = $props();

	let summaryText = $derived(processSummary(toolSteps.length, revisions));
	let revRows = $derived(revisions.map((r) => revisionLines(r)));
</script>

{#if scratch.trim() || toolSteps.length > 0 || revisions.length > 0}
	<details class="fold">
		<summary class="fold-summary">
			<span class="fold-text">{summaryText}</span>
		</summary>
		<div class="fold-body">
			{#if scratch.trim()}
				<div class="scratch-block">
					<span class="label muted">{t('chat.scratchLabel')}</span>
					<p>{scratch}</p>
				</div>
			{/if}
			{#if toolSteps.length > 0}
				<ul class="step-list">
					{#each toolSteps as step, i (i)}
						<li>{formatToolEventLine(step.name, step.summary)}</li>
					{/each}
				</ul>
			{/if}
			{#if revRows.length > 0}
				<div class="rev-list">
					{#each revRows as row, i (i)}
						<div class="rev-item">
							<div class="rev-title" title={row.fullInstruction || row.title}>{row.title}</div>
							{#if row.items.length > 0}
								<ul class="rev-steps">
									{#each row.items as line, j (j)}
										<li>{line}</li>
									{/each}
								</ul>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
			{#if onopenDetails}
				<button type="button" class="details-btn" onclick={onopenDetails}>
					{t('chat.openRunDetails')}
				</button>
			{/if}
		</div>
	</details>
{/if}

<style>
	.fold {
		margin: 4px 0 6px;
		border-left: 2px solid var(--accent);
		padding-left: 10px;
		font-size: 12.5px;
		min-width: 0;
	}

	.fold-summary {
		cursor: pointer;
		color: var(--muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		list-style: none;
	}

	.fold-summary:hover {
		color: var(--text);
	}

	.fold-summary::before {
		content: '▸ ';
	}

	.fold[open] .fold-summary::before {
		content: '▾ ';
	}

	.fold-body {
		margin-top: 6px;
		display: flex;
		flex-direction: column;
		gap: 6px;
		min-width: 0;
	}

	.scratch-block p {
		margin: 2px 0 0;
		white-space: pre-wrap;
		color: var(--muted);
	}

	.label {
		font-size: 11.5px;
	}

	.step-list {
		margin: 0;
		padding-left: 16px;
		color: var(--muted);
		overflow-wrap: anywhere;
	}

	.rev-list {
		display: flex;
		flex-direction: column;
		gap: 4px;
		min-width: 0;
	}

	.rev-item {
		min-width: 0;
		color: var(--muted);
	}

	.rev-title {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		color: var(--text);
	}

	.rev-steps {
		margin: 2px 0 0;
		padding-left: 16px;
		list-style: none;
		color: var(--muted);
		overflow-wrap: anywhere;
	}

	.details-btn {
		align-self: flex-start;
		padding: 2px 8px;
		font-size: 12px;
	}
</style>
