<script lang="ts">
	import type { Snippet } from 'svelte';
	import { tick } from 'svelte';
	import Icon from './Icon.svelte';
	import { t } from '../i18n/index.ts';
	import { modalIn, modalOut, overlayIn, overlayOut } from '../lib/motion.ts';

	interface Props {
		open: boolean;
		title: string;
		onclose: () => void;
		children: Snippet;
		footer?: Snippet;
		/** Wider dialog for dense content such as run details. */
		wide?: boolean;
		size?: 'normal' | 'wide' | 'editor';
	}

	let { open, title, onclose, children, footer, wide = false, size = 'normal' }: Props = $props();
	let dialogEl: HTMLElement | undefined = $state();

	$effect(() => {
		if (!open) return;
		void tick().then(() => {
			dialogEl?.focus();
		});
		const onKeyDown = (e: KeyboardEvent) => {
			if (e.key === 'Escape') {
				e.stopPropagation();
				onclose();
			}
		};
		window.addEventListener('keydown', onKeyDown);
		return () => {
			window.removeEventListener('keydown', onKeyDown);
		};
	});
</script>

{#if open}
	<div
		in:overlayIn
		out:overlayOut
		class="backdrop"
		role="presentation"
		onpointerdown={(e) => {
			if (e.target === e.currentTarget) onclose();
		}}
	>
		<div
			bind:this={dialogEl}
			in:modalIn
			out:modalOut
			class="modal"
			class:wide={wide || size === 'wide'}
			class:editor={size === 'editor'}
			role="dialog"
			aria-modal="true"
			aria-label={title}
			tabindex="-1"
		>
			<header class="modal-head">
				<h2>{title}</h2>
				<button type="button" class="icon-btn" aria-label={t('common.close')} onclick={onclose}>
					<Icon name="close" size={16} />
				</button>
			</header>
			<div class="modal-body">
				{@render children()}
			</div>
			{#if footer}
				<footer class="modal-foot">
					{@render footer()}
				</footer>
			{/if}
		</div>
	</div>
{/if}

<style>
	.backdrop {
		position: fixed;
		inset: 0;
		background: rgba(10, 12, 18, 0.72);
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 16px;
		z-index: 60;
	}

	.modal {
		width: 100%;
		max-width: 560px;
		max-height: 85vh;
		background: var(--bg);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		display: flex;
		flex-direction: column;
		outline: none;
	}

	.modal.wide {
		max-width: 860px;
	}

	.modal.editor {
		width: min(960px, 92vw);
		max-width: none;
		height: 88vh;
		max-height: 88vh;
	}

	.modal-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 16px;
		border-bottom: 1px solid var(--line);
		flex-shrink: 0;
	}

	.modal-head h2 {
		margin: 0;
		font-size: 15px;
		font-weight: 600;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.icon-btn {
		padding: 4px;
		border-color: transparent;
		color: var(--muted);
	}

	.modal-body {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 16px;
	}

	.modal-foot {
		padding: 12px 16px;
		border-top: 1px solid var(--line);
		display: flex;
		justify-content: flex-end;
		gap: 8px;
		flex-shrink: 0;
	}

	@media (max-width: 767px) {
		.backdrop {
			padding: 0;
		}

		.modal {
			max-width: 100%;
			max-height: 100%;
			height: 100%;
			border: none;
			border-radius: 0;
		}

		.modal.editor {
			width: 100%;
			height: 100%;
			max-height: 100%;
		}
	}
</style>
