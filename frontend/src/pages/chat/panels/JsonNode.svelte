<script lang="ts">
	import JsonNode from './JsonNode.svelte';

	interface Props {
		keyName?: string;
		value: unknown;
		depth?: number;
	}

	let { keyName, value, depth = 0 }: Props = $props();

	function isObject(v: unknown): v is Record<string, unknown> {
		return typeof v === 'object' && v !== null && !Array.isArray(v);
	}
</script>

{#if Array.isArray(value)}
	<details open={depth < 2} class="node">
		<summary>
			{#if keyName !== undefined}<span class="key">{keyName}: </span>{/if}
			<span class="muted">[{value.length}]</span>
		</summary>
		<div class="children">
			{#each value as item, idx (idx)}
				<JsonNode keyName={String(idx)} value={item} depth={depth + 1} />
			{/each}
		</div>
	</details>
{:else if isObject(value)}
	{@const keys = Object.keys(value)}
	<details open={depth < 2} class="node">
		<summary>
			{#if keyName !== undefined}<span class="key">{keyName}: </span>{/if}
			<span class="muted">{`{${keys.length}}`}</span>
		</summary>
		<div class="children">
			{#each keys as k (k)}
				<JsonNode keyName={k} value={value[k]} depth={depth + 1} />
			{/each}
		</div>
	</details>
{:else}
	<div class="leaf">
		{#if keyName !== undefined}<span class="key">{keyName}: </span>{/if}
		<span
			class="val"
			class:str={typeof value === 'string'}
			class:num={typeof value === 'number'}
			class:bool={typeof value === 'boolean'}
		>
			{JSON.stringify(value)}
		</span>
	</div>
{/if}

<style>
	.node {
		font-family: var(--font-mono);
		font-size: 12px;
		line-height: 1.5;
	}

	.node summary {
		cursor: pointer;
		word-break: break-word;
	}

	.children {
		padding-left: 12px;
		border-left: 1px solid var(--line);
		margin-left: 4px;
	}

	.leaf {
		font-family: var(--font-mono);
		font-size: 12px;
		line-height: 1.5;
		word-break: break-word;
	}

	.key {
		color: var(--muted);
	}

	.val.str {
		color: var(--accent);
	}

	.val.num {
		color: var(--ok);
	}

	.val.bool {
		color: var(--warn);
	}
</style>
