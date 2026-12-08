<script lang="ts">
	import { t } from '../../../i18n/index.ts';
	import type { MessageStatePayload } from '../../../lib/types.ts';
	import JsonNode from './JsonNode.svelte';

	interface Props {
		stateData: MessageStatePayload | null;
		chatVars: Record<string, unknown>;
		charVars: Record<string, unknown>;
		globalVars: Record<string, unknown>;
	}

	let { stateData, chatVars, charVars, globalVars }: Props = $props();
</script>

<div class="panel-inner">
	<section class="sec">
		<h4>{t('panel.stateTitle')}</h4>
		{#if stateData?.view}
			<pre class="state-pre">{stateData.view}</pre>
		{:else if stateData?.data}
			<JsonNode value={stateData.data} depth={0} />
		{:else}
			<p class="muted empty">{t('panel.stateEmpty')}</p>
		{/if}
	</section>

	<section class="sec">
		<h4>{t('panel.variablesTitle')}</h4>

		<div class="var-group">
			<div class="var-label muted">{t('panel.varsChat')}</div>
			{#if Object.keys(chatVars).length > 0}
				<JsonNode value={chatVars} depth={0} />
			{:else}
				<div class="muted empty">{t('panel.varsEmpty')}</div>
			{/if}
		</div>

		<div class="var-group">
			<div class="var-label muted">{t('panel.varsChar')}</div>
			{#if Object.keys(charVars).length > 0}
				<JsonNode value={charVars} depth={0} />
			{:else}
				<div class="muted empty">{t('panel.varsEmpty')}</div>
			{/if}
		</div>

		<div class="var-group">
			<div class="var-label muted">{t('panel.varsGlobal')}</div>
			{#if Object.keys(globalVars).length > 0}
				<JsonNode value={globalVars} depth={0} />
			{:else}
				<div class="muted empty">{t('panel.varsEmpty')}</div>
			{/if}
		</div>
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

	.state-pre {
		margin: 0;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: var(--font-mono);
		font-size: 12px;
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 8px;
	}

	.var-group {
		margin-bottom: 10px;
	}

	.var-label {
		font-size: 11.5px;
		margin-bottom: 3px;
	}

	.empty {
		margin: 0;
		font-size: 12px;
	}
</style>
