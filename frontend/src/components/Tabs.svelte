<script lang="ts">
	export interface TabItem {
		id: string;
		label: string;
		count?: number;
	}

	interface Props {
		items: TabItem[];
		active: string;
		onchange: (id: string) => void;
	}

	let { items, active, onchange }: Props = $props();
</script>

<div class="tabs" role="tablist">
	{#each items as item (item.id)}
		{@const selected = item.id === active}
		<button
			type="button"
			role="tab"
			aria-selected={selected}
			class="tab"
			class:active={selected}
			onclick={() => onchange(item.id)}
		>
			<span>{item.label}</span>
			{#if item.count !== undefined}
				<span class="count">{item.count}</span>
			{/if}
		</button>
	{/each}
</div>

<style>
	.tabs {
		display: flex;
		align-items: center;
		gap: 16px;
		border-bottom: 1px solid var(--line);
		overflow-x: auto;
	}

	.tab {
		border: none;
		border-bottom: 2px solid transparent;
		border-radius: 0;
		padding: 8px 2px;
		color: var(--muted);
		background: transparent;
		white-space: nowrap;
	}

	.tab:hover {
		background: transparent;
		color: var(--text);
	}

	.tab.active {
		color: var(--text);
		border-bottom-color: var(--accent);
		font-weight: 500;
	}

	.count {
		font-size: 12px;
		color: var(--muted);
	}
</style>
