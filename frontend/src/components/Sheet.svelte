<script lang="ts">
	import type { Snippet } from 'svelte';
	import { tick } from 'svelte';
	import Icon from './Icon.svelte';
	import { t } from '../i18n/index.ts';
	import { overlayIn, overlayOut, sheetIn, sheetOut } from '../lib/motion.ts';

	interface Props {
		open: boolean;
		title: string;
		onclose: () => void;
		children: Snippet;
		footer?: Snippet;
	}

	let { open, title, onclose, children, footer }: Props = $props();
	let panelEl: HTMLElement | undefined = $state();

	$effect(() => {
		if (!open) return;
		void tick().then(() => {
			panelEl?.focus();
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
			bind:this={panelEl}
			in:sheetIn
			out:sheetOut
			class="sheet"
			role="dialog"
			aria-modal="true"
			aria-label={title}
			tabindex="-1"
		>
			<header class="sheet-head">
				<h2>{title}</h2>
				<button type="button" class="icon-btn" aria-label={t('common.close')} onclick={onclose}>
					<Icon name="close" size={16} />
				</button>
			</header>
			<div class="sheet-body">
				{@render children()}
			</div>
			{#if footer}
				<footer class="sheet-foot">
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
		justify-content: flex-end;
		z-index: 60;
	}

	.sheet {
		width: 420px;
		max-width: 100%;
		height: 100%;
		background: var(--bg);
		border-left: 1px solid var(--line);
		display: flex;
		flex-direction: column;
		outline: none;
	}

	.sheet-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 16px;
		border-bottom: 1px solid var(--line);
		flex-shrink: 0;
	}

	.sheet-head h2 {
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

	.sheet-body {
		flex: 1;
		min-height: 0;
		overflow-y: auto;
		padding: 16px;
	}

	.sheet-foot {
		padding: 12px 16px;
		border-top: 1px solid var(--line);
		display: flex;
		justify-content: flex-end;
		gap: 8px;
		flex-shrink: 0;
	}

	@media (max-width: 767px) {
		.sheet {
			width: 100%;
			border-left: none;
		}
	}
</style>
