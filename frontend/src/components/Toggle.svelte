<script lang="ts">
	interface Props {
		checked: boolean;
		onchange: (checked: boolean) => void;
		disabled?: boolean;
		label?: string;
	}

	let { checked, onchange, disabled = false, label }: Props = $props();
</script>

<button
	type="button"
	role="switch"
	aria-checked={checked}
	aria-label={label}
	{disabled}
	class="toggle"
	class:on={checked}
	onclick={() => onchange(!checked)}
>
	<span class="thumb"></span>
</button>

<style>
	.toggle {
		width: 34px;
		height: 18px;
		padding: 2px;
		border-radius: 999px;
		border: 1px solid var(--line);
		background: var(--surface-2);
		display: inline-flex;
		align-items: center;
		justify-content: flex-start;
		flex-shrink: 0;
	}

	.toggle:hover:not(:disabled) {
		background: var(--surface-2);
		border-color: var(--muted);
	}

	.toggle.on {
		background: var(--accent);
		border-color: var(--accent);
		justify-content: flex-end;
	}

	.toggle.on:hover:not(:disabled) {
		background: var(--accent-hover);
		border-color: var(--accent-hover);
	}

	.thumb {
		width: 12px;
		height: 12px;
		border-radius: 50%;
		background: var(--text);
		display: block;
	}

	.toggle.on .thumb {
		background: var(--on-accent);
	}
</style>
