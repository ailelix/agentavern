<script lang="ts">
	import { flip } from 'svelte/animate';
	import Icon from './Icon.svelte';
	import { t } from '../i18n/index.ts';
	import { dismissToast, toasts } from '../stores/toast.svelte.ts';
	import { toastIn, toastOut, toastStackDuration } from '../lib/motion.ts';
</script>

{#if toasts.length > 0}
	<div class="toasts" aria-live="polite">
		{#each toasts as item (item.id)}
			<div
				class="toast {item.level}"
				role="status"
				in:toastIn
				out:toastOut
				animate:flip={{ duration: toastStackDuration }}
			>
				<span class="text">{item.text}</span>
				<button
					type="button"
					class="close"
					aria-label={t('common.close')}
					onclick={() => dismissToast(item.id)}
				>
					<Icon name="close" size={14} />
				</button>
			</div>
		{/each}
	</div>
{/if}

<style>
	.toasts {
		position: fixed;
		right: 16px;
		bottom: 16px;
		display: flex;
		flex-direction: column;
		gap: 8px;
		z-index: 80;
		max-width: min(360px, calc(100vw - 32px));
	}

	.toast {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		padding: 8px 12px;
		background: var(--surface-2);
		border: 1px solid var(--line);
		border-left-width: 3px;
		border-radius: var(--radius);
		font-size: 13px;
	}

	.toast.info {
		border-left-color: var(--accent);
	}

	.toast.ok {
		border-left-color: var(--ok);
	}

	.toast.warn {
		border-left-color: var(--warn);
	}

	.toast.error {
		border-left-color: var(--danger);
	}

	.text {
		flex: 1;
		min-width: 0;
		word-break: break-word;
	}

	.close {
		padding: 2px;
		border-color: transparent;
		color: var(--muted);
	}

	@media (max-width: 767px) {
		.toasts {
			bottom: 64px;
			right: 12px;
		}
	}
</style>
