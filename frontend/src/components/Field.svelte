<script lang="ts">
	import type { Snippet } from 'svelte';

	interface Props {
		label: string;
		hint?: string;
		error?: string;
		forId?: string;
		children: Snippet;
	}

	let { label, hint, error, forId, children }: Props = $props();
</script>

<div class="field">
	{#if forId}
		<label class="label" for={forId}>{label}</label>
	{:else}
		<div class="label">{label}</div>
	{/if}
	<div class="control">
		{@render children()}
	</div>
	{#if error}
		<div class="error">{error}</div>
	{:else if hint}
		<div class="hint">{hint}</div>
	{/if}
</div>

<style>
	.field {
		display: flex;
		flex-direction: column;
		gap: 5px;
		margin-bottom: 12px;
	}

	.label {
		font-size: 12.5px;
		color: var(--muted);
	}

	.hint {
		font-size: 12px;
		color: var(--muted);
	}

	.error {
		font-size: 12px;
		color: var(--danger);
	}
</style>
