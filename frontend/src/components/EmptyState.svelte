<script lang="ts">
	interface Props {
		title: string;
		description?: string;
		actionLabel?: string;
		actionHref?: string;
		onaction?: () => void;
	}

	let { title, description, actionLabel, actionHref, onaction }: Props = $props();
</script>

<div class="empty">
	<div class="title">{title}</div>
	{#if description}
		<p class="desc muted">{description}</p>
	{/if}
	{#if actionLabel && actionHref}
		<a href={actionHref} class="action-link">{actionLabel}</a>
	{:else if actionLabel && onaction}
		<button type="button" class="primary" onclick={onaction}>{actionLabel}</button>
	{/if}
</div>

<style>
	.empty {
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		padding: 28px 20px;
		text-align: center;
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 8px;
	}

	.title {
		font-weight: 600;
		font-size: 15px;
	}

	.desc {
		margin: 0;
		font-size: 13px;
		max-width: 380px;
	}

	.action-link {
		margin-top: 6px;
		display: inline-flex;
		align-items: center;
		padding: 6px 14px;
		border-radius: var(--radius);
		background: var(--accent);
		color: var(--on-accent);
		font-weight: 600;
	}

	.action-link:hover {
		background: var(--accent-hover);
	}
</style>
