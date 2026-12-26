<script lang="ts">
	import { t } from '../../i18n/index.ts';
	import type { AgentRun } from '../../lib/types.ts';

	interface CallSummary {
		name: string;
		summary?: string;
		input?: string;
		output?: string;
		error?: string | boolean;
		pseudo?: boolean;
	}

	interface StepSummary {
		step: number;
		pseudo?: boolean;
		had_tool_calls?: boolean;
		tools?: string[];
		calls?: CallSummary[];
		text_len?: number;
	}

	interface TurnRunSteps {
		steps: StepSummary[];
		reasoning?: string;
	}

	interface PolishEdit {
		old: string;
		new: string;
	}

	interface PolishRunSteps {
		instruction?: string;
		original: string;
		edits: PolishEdit[];
		steps?: StepSummary[];
		reasoning?: string;
	}

	let { run }: { run: AgentRun } = $props();

	function isRecord(v: unknown): v is Record<string, unknown> {
		return typeof v === 'object' && v !== null && !Array.isArray(v);
	}

	function parseStepSummaries(rawSteps: unknown): StepSummary[] | null {
		if (rawSteps === null || rawSteps === undefined) return [];
		if (!Array.isArray(rawSteps)) return null;
		const list: StepSummary[] = [];
		for (const item of rawSteps) {
			if (!isRecord(item) || typeof item.step !== 'number') return null;
			list.push({
				step: item.step,
				pseudo: typeof item.pseudo === 'boolean' ? item.pseudo : undefined,
				had_tool_calls:
					typeof item.had_tool_calls === 'boolean' ? item.had_tool_calls : undefined,
				tools: Array.isArray(item.tools)
					? item.tools.filter((x): x is string => typeof x === 'string')
					: undefined,
				calls: Array.isArray(item.calls)
					? item.calls
							.filter((c): c is Record<string, unknown> => isRecord(c) && typeof c.name === 'string')
							.map((c) => ({
								name: c.name as string,
								summary: typeof c.summary === 'string' ? c.summary : undefined,
								input: typeof c.input === 'string' ? c.input : undefined,
								output: typeof c.output === 'string' ? c.output : undefined,
								error:
									typeof c.error === 'string' || typeof c.error === 'boolean'
										? c.error
										: undefined,
								pseudo: typeof c.pseudo === 'boolean' ? c.pseudo : undefined
							}))
					: undefined,
				text_len: typeof item.text_len === 'number' ? item.text_len : undefined
			});
		}
		return list;
	}

	function parseTurnSteps(steps: unknown): TurnRunSteps | null {
		if (!isRecord(steps) || !('steps' in steps)) return null;
		const list = parseStepSummaries(steps.steps);
		if (list === null) return null;
		return {
			steps: list,
			reasoning: typeof steps.reasoning === 'string' ? steps.reasoning : undefined
		};
	}

	function parsePolishSteps(steps: unknown): PolishRunSteps | null {
		if (!isRecord(steps) || typeof steps.original !== 'string' || !('edits' in steps)) return null;
		const rawEdits = steps.edits;
		if (rawEdits !== null && !Array.isArray(rawEdits)) return null;
		const edits: PolishEdit[] = [];
		for (const item of rawEdits ?? []) {
			if (!isRecord(item) || typeof item.old !== 'string' || typeof item.new !== 'string') {
				return null;
			}
			edits.push({ old: item.old, new: item.new });
		}
		const toolSteps = parseStepSummaries(steps.steps) ?? undefined;
		return {
			instruction: typeof steps.instruction === 'string' ? steps.instruction : undefined,
			original: steps.original,
			edits,
			steps: toolSteps,
			reasoning: typeof steps.reasoning === 'string' ? steps.reasoning : undefined
		};
	}

	let turnData = $derived(
		run.kind === 'turn' || run.kind === 'state_extract' ? parseTurnSteps(run.steps) : null
	);
	let polishData = $derived(
		run.kind === 'polish' || run.kind === 'fix' ? parsePolishSteps(run.steps) : null
	);

	let totalToolCalls = $derived(
		turnData
			? turnData.steps.reduce((acc, s) => {
					if (s.calls && s.calls.length > 0) return acc + s.calls.length;
					if (s.tools && s.tools.length > 0) return acc + s.tools.length;
					return acc;
				}, 0)
			: 0
	);

	let cacheHitPct = $derived.by(() => {
		const u = run.usage;
		if (!u) return 0;
		const total = u.input + u.cache_read + (u.cache_write || 0);
		if (total <= 0) return 0;
		return Math.round((u.cache_read / total) * 100);
	});

	function summarizeInput(input?: string): string {
		if (!input) return '';
		const single = input.replace(/\s+/g, ' ').trim();
		return single.length > 100 ? single.slice(0, 100) + '…' : single;
	}
</script>

{#if turnData}
	<div class="rd-summary muted">
		{t('chat.runsSummary', {
			steps: turnData.steps.length,
			tools: totalToolCalls,
			input: run.usage.input,
			cacheRead: run.usage.cache_read,
			cachePct: cacheHitPct,
			output: run.usage.output,
			reasoning: run.usage.reasoning
		})}
	</div>

	{#if turnData.steps.length > 0}
		<div class="rd-steps">
			{#each turnData.steps as step, idx (`${step.step}-${idx}`)}
				{@const hasCalls = (step.calls?.length ?? 0) > 0 || (step.tools?.length ?? 0) > 0}
				<div class="rd-step">
					<div class="rd-step-head">
						<span class="rd-step-num">#{step.step}</span>
						{#if step.pseudo}
							<span class="badge">{t('chat.keywordPreload')}</span>
						{/if}
						{#if !hasCalls && !step.had_tool_calls}
							<span class="badge ok">{t('chat.bodyStep')}</span>
							{#if step.text_len}
								<span class="muted">{t('chat.charsCount', { count: step.text_len })}</span>
							{/if}
						{/if}
					</div>

					{#if step.calls && step.calls.length > 0}
						<div class="rd-calls">
							{#each step.calls as call, cidx (`${call.name}-${cidx}`)}
								<div class="rd-call">
									<div class="rd-call-head">
										<span class="rd-tool-name">{call.name}</span>
										{#if call.pseudo}
											<span class="badge">{t('chat.keywordPreload')}</span>
										{/if}
										{#if call.error}
											<span class="badge warn">{t('chat.callError')}</span>
										{/if}
										{#if call.summary?.trim()}
											<span class="rd-call-summary">{call.summary}</span>
										{:else if call.input}
											<code class="rd-call-input">{summarizeInput(call.input)}</code>
										{/if}
									</div>
									{#if call.error || call.output}
										<details class="rd-fold">
											<summary>
												{call.error ? t('chat.viewError') : t('chat.viewResult')}
											</summary>
											<pre class="rd-pre">{typeof call.error === 'string' && call.error
													? call.error
													: (call.output ?? '')}</pre>
										</details>
									{/if}
								</div>
							{/each}
						</div>
					{:else if step.tools && step.tools.length > 0}
						<div class="rd-legacy-tools">
							{#each step.tools as toolName, tidx (tidx)}
								<span class="badge">{toolName}</span>
							{/each}
						</div>
					{/if}
				</div>
			{/each}
		</div>
	{/if}

	{#if turnData.reasoning?.trim()}
		<details class="rd-fold rd-reasoning">
			<summary>{t('chat.reasoningProcess')}</summary>
			<pre class="rd-pre">{turnData.reasoning}</pre>
		</details>
	{/if}
{:else if polishData}
	{#if polishData.instruction?.trim()}
		<div class="rd-summary muted">{polishData.instruction}</div>
	{/if}
	{#if polishData.steps && polishData.steps.length > 0}
		<div class="rd-steps">
			{#each polishData.steps as step, idx (`${step.step}-${idx}`)}
				{@const hasCalls = (step.calls?.length ?? 0) > 0 || (step.tools?.length ?? 0) > 0}
				{#if hasCalls}
					<div class="rd-step">
						<div class="rd-step-head">
							<span class="rd-step-num">#{step.step}</span>
						</div>
						{#if step.calls && step.calls.length > 0}
							<div class="rd-calls">
								{#each step.calls as call, cidx (`${call.name}-${cidx}`)}
									<div class="rd-call">
										<div class="rd-call-head">
											<span class="rd-tool-name">{call.name}</span>
											{#if call.error}
												<span class="badge warn">{t('chat.callError')}</span>
											{/if}
											{#if call.summary?.trim()}
												<span class="rd-call-summary">{call.summary}</span>
											{:else if call.input}
												<code class="rd-call-input">{summarizeInput(call.input)}</code>
											{/if}
										</div>
										{#if call.error || call.output}
											<details class="rd-fold">
												<summary>
													{call.error ? t('chat.viewError') : t('chat.viewResult')}
												</summary>
												<pre class="rd-pre">{typeof call.error === 'string' && call.error
														? call.error
														: (call.output ?? '')}</pre>
											</details>
										{/if}
									</div>
								{/each}
							</div>
						{/if}
					</div>
				{/if}
			{/each}
		</div>
	{/if}
	<div class="rd-polish">
		<div class="rd-polish-col">
			<div class="rd-col-title muted">{t('chat.polishOriginal')}</div>
			<pre class="rd-pre rd-polish-pre">{polishData.original}</pre>
		</div>
		<div class="rd-polish-col">
			<div class="rd-col-title muted">
				{t('chat.polishEdits', { count: polishData.edits.length })}
			</div>
			{#if polishData.edits.length === 0}
				<div class="muted">{t('chat.polishNoEdits')}</div>
			{:else}
				<div class="rd-edits">
					{#each polishData.edits as edit, idx (idx)}
						<div class="rd-edit-item">
							<div class="rd-edit-old">{edit.old}</div>
							<div class="rd-edit-arrow muted">→</div>
							<div class="rd-edit-new">{edit.new}</div>
						</div>
					{/each}
				</div>
			{/if}
		</div>
	</div>
	{#if polishData.reasoning?.trim()}
		<details class="rd-fold rd-reasoning">
			<summary>{t('chat.reasoningProcess')}</summary>
			<pre class="rd-pre">{polishData.reasoning}</pre>
		</details>
	{/if}
{:else}
	{#if run.kind === 'turn' || run.kind === 'state_extract'}
		<div class="rd-summary muted">
			{t('chat.runsUsageOnly', {
				input: run.usage.input,
				cacheRead: run.usage.cache_read,
				cachePct: cacheHitPct,
				output: run.usage.output,
				reasoning: run.usage.reasoning
			})}
		</div>
	{/if}
	<pre class="steps-pre">{JSON.stringify(run.steps, null, 2)}</pre>
{/if}

<style>
	.rd-summary {
		margin-top: 6px;
		font-size: 12px;
	}

	.rd-steps {
		margin-top: 6px;
		display: flex;
		flex-direction: column;
		gap: 6px;
	}

	.rd-step {
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 6px 8px;
	}

	.rd-step-head {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
	}

	.rd-step-num {
		font-family: var(--font-mono);
		font-size: 11px;
		color: var(--muted);
	}

	.badge {
		font-size: 11px;
		padding: 0 5px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		color: var(--muted);
	}

	.badge.ok {
		border-color: var(--ok);
		color: var(--ok);
	}

	.badge.warn {
		border-color: var(--warn);
		color: var(--warn);
	}

	.rd-calls {
		margin-top: 6px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	.rd-call {
		background: var(--bg);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 4px 6px;
	}

	.rd-call-head {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
	}

	.rd-tool-name {
		font-family: var(--font-mono);
		font-size: 11px;
		color: var(--accent);
	}

	.rd-call-summary {
		font-size: 11.5px;
		color: var(--text);
		overflow-wrap: anywhere;
	}

	.rd-call-input {
		font-family: var(--font-mono);
		font-size: 11px;
		color: var(--muted);
		word-break: break-all;
	}

	.rd-legacy-tools {
		margin-top: 4px;
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
	}

	.rd-fold {
		margin-top: 4px;
	}

	.rd-fold summary {
		cursor: pointer;
		font-size: 11.5px;
		color: var(--muted);
	}

	.rd-reasoning {
		margin-top: 6px;
	}

	.rd-pre {
		margin: 4px 0 0;
		max-height: 220px;
		overflow: auto;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--muted);
	}

	.rd-polish {
		margin-top: 6px;
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 8px;
	}

	@media (max-width: 720px) {
		.rd-polish {
			grid-template-columns: 1fr;
		}
	}

	.rd-polish-col {
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 6px 8px;
		min-width: 0;
	}

	.rd-col-title {
		font-size: 11.5px;
		margin-bottom: 4px;
	}

	.rd-polish-pre {
		margin-top: 0;
		color: var(--text);
	}

	.rd-edits {
		display: flex;
		flex-direction: column;
		gap: 6px;
		max-height: 220px;
		overflow: auto;
	}

	.rd-edit-item {
		background: var(--bg);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 4px 6px;
		font-size: 11.5px;
		display: flex;
		flex-direction: column;
		gap: 2px;
		word-break: break-word;
	}

	.rd-edit-old {
		color: var(--muted);
		white-space: pre-wrap;
	}

	.rd-edit-new {
		color: var(--text);
		white-space: pre-wrap;
	}

	.steps-pre {
		margin: 6px 0 0;
		max-height: 180px;
		overflow: auto;
		font-family: var(--font-mono);
		font-size: 11.5px;
		color: var(--muted);
	}
</style>
