<script lang="ts">
	import { t } from '../../../i18n/index.ts';
	import { compatReport, type CompatReportSnapshot } from '../../../lib/compatReport.ts';
	import { getLoadedCompat } from '../../../lib/display/compatLoader.ts';
	import { toast } from '../../../stores/toast.svelte.ts';

	interface Props {
		scriptButtons: Array<{ ownerId: string; name: string }>;
		compatSnap: CompatReportSnapshot;
	}

	let { scriptButtons, compatSnap }: Props = $props();

	let issueCount = $derived(
		compatSnap.unimplemented.length + compatSnap.errors.length + compatSnap.writeFailures.length
	);

	async function copyReport() {
		try {
			await navigator.clipboard.writeText(compatReport.formatAsText());
			toast('ok', t('common.copied'));
		} catch {
			toast('error', t('common.saveFailed'));
		}
	}
</script>

<div class="panel-inner">
	<section class="sec">
		<h4>{t('panel.scriptButtons')}</h4>
		{#if scriptButtons.length === 0}
			<p class="muted empty">{t('panel.noScriptButtons')}</p>
		{:else}
			<div class="btn-grid">
				{#each scriptButtons as btn (`${btn.ownerId}:${btn.name}`)}
					<button
						type="button"
						onclick={() => void getLoadedCompat()?.triggerScriptButton?.(btn.ownerId, btn.name)}
					>
						{btn.name}
					</button>
				{/each}
			</div>
		{/if}
	</section>

	<section class="sec">
		<div class="sec-head">
			<h4>{t('panel.compatLog')}</h4>
			<div class="head-btns">
				<button type="button" class="mini" onclick={copyReport}>{t('panel.copyReport')}</button>
				{#if issueCount > 0}
					<button type="button" class="mini" onclick={() => compatReport.reset()}>
						{t('common.clear')}
					</button>
				{/if}
			</div>
		</div>

		{#if issueCount === 0}
			<p class="muted empty">{t('panel.compatClean')}</p>
		{:else}
			{#if compatSnap.unimplemented.length > 0}
				<div class="log-block">
					<div class="sub muted">
						{t('panel.compatUnimplemented', { count: compatSnap.unimplemented.length })}
					</div>
					<ul>
						{#each compatSnap.unimplemented as item (`${item.card}:${item.api}`)}
							<li>
								<code>{item.api}</code>
								<span class="muted">({item.card}) ×{item.count}</span>
							</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if compatSnap.errors.length > 0}
				<div class="log-block">
					<div class="sub muted">
						{t('panel.compatErrors', { count: compatSnap.errors.length })}
					</div>
					<ul>
						{#each compatSnap.errors as err, idx (idx)}
							<li>
								<div>
									<strong>[{err.time}] {err.source}</strong>
									{#if err.floor !== undefined}<span class="muted"> #{err.floor}</span>{/if}
								</div>
								<div class="err-msg">{err.message}</div>
							</li>
						{/each}
					</ul>
				</div>
			{/if}

			{#if compatSnap.writeFailures.length > 0}
				<div class="log-block">
					<div class="sub muted">
						{t('panel.compatWriteFailures', { count: compatSnap.writeFailures.length })}
					</div>
					<ul>
						{#each compatSnap.writeFailures as wf, idx (idx)}
							<li>
								<strong>[{wf.time}] {wf.op}</strong>: {wf.message}
							</li>
						{/each}
					</ul>
				</div>
			{/if}
		{/if}
	</section>
</div>

<style>
	.panel-inner {
		display: flex;
		flex-direction: column;
		gap: 16px;
		font-size: 12.5px;
	}

	.sec h4 {
		margin: 0 0 8px;
		font-size: 12px;
		color: var(--muted);
		font-weight: 600;
	}

	.sec-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		margin-bottom: 8px;
	}

	.sec-head h4 {
		margin: 0;
	}

	.head-btns {
		display: flex;
		gap: 6px;
	}

	.mini {
		padding: 2px 8px;
		font-size: 11.5px;
	}

	.btn-grid {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
	}

	.empty {
		margin: 0;
	}

	.log-block {
		margin-bottom: 10px;
	}

	.sub {
		font-size: 11.5px;
		margin-bottom: 4px;
	}

	ul {
		margin: 0;
		padding-left: 16px;
		display: flex;
		flex-direction: column;
		gap: 4px;
	}

	code {
		font-family: var(--font-mono);
		font-size: 11.5px;
		word-break: break-all;
	}

	.err-msg {
		color: var(--danger);
		word-break: break-word;
	}
</style>
