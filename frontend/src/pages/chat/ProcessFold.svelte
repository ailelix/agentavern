<script lang="ts">
	import { t } from '../../i18n/index.ts';
	import type { ToolStep } from '../../lib/types.ts';

	interface Props {
		scratch: string;
		toolSteps: ToolStep[];
		onopenDetails?: () => void;
	}

	let { scratch, toolSteps, onopenDetails }: Props = $props();

	let summaryText = $derived.by(() => {
		if (toolSteps.length > 0) {
			const head = t('chat.toolCallsCount', { count: toolSteps.length });
			return [head, ...toolSteps.map((s) => s.summary || s.name)].join(' · ');
		}
		return t('chat.processLabel');
	});
</script>

{#if scratch.trim() || toolSteps.length > 0}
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
						<li>{step.summary || step.name}</li>
					{/each}
				</ul>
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
	}

	.details-btn {
		align-self: flex-start;
		padding: 2px 8px;
		font-size: 12px;
	}
</style>
