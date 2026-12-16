<script lang="ts">
	import Icon from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';
	import { chatTools, type ChatToolPanel } from './ToolRail.svelte';
	import { menuIn, menuOut } from '../../lib/motion.ts';

	interface Props {
		open: boolean;
		anchor: HTMLElement | undefined;
		activePanel: ChatToolPanel | null;
		showScripts: boolean;
		showState: boolean;
		onpick: (panel: ChatToolPanel) => void;
		onclose: () => void;
	}

	let { open, anchor, activePanel, showScripts, showState, onpick, onclose }: Props = $props();
	let menuEl: HTMLDivElement | undefined = $state();
	let left = $state(8);
	let bottom = $state(8);
	let tools = $derived(chatTools(showScripts, showState));

	$effect(() => {
		if (!open || !anchor) return;
		const rect = anchor.getBoundingClientRect();
		left = Math.min(Math.max(8, rect.left), Math.max(8, window.innerWidth - 228));
		bottom = window.innerHeight - rect.top + 8;
	});

	function handlePointerDown(e: PointerEvent) {
		if (!open) return;
		const target = e.target as Node;
		if (menuEl?.contains(target) || anchor?.contains(target)) return;
		onclose();
	}

	function handleKeydown(e: KeyboardEvent) {
		if (!open || e.key !== 'Escape') return;
		e.preventDefault();
		e.stopImmediatePropagation();
		onclose();
	}
</script>

<svelte:window onpointerdown={handlePointerDown} onkeydown={handleKeydown} />

{#if open}
	<div
		bind:this={menuEl}
		in:menuIn
		out:menuOut
		class="tool-menu"
		style={`left:${left}px;bottom:${bottom}px`}
		role="menu"
		aria-label={t('chat.toolMenu')}
	>
		{#each tools as item (item.id)}
			{@const active = activePanel === item.id}
			<button
				type="button"
				role="menuitemradio"
				class:active
				aria-checked={active}
				onclick={() => {
					onpick(item.id);
					onclose();
				}}
			>
				<Icon name={item.icon} size={17} />
				<span>{t(item.labelKey)}</span>
			</button>
		{/each}
	</div>
{/if}

<style>
	.tool-menu {
		position: fixed;
		z-index: 45;
		transform-origin: bottom left;
		display: flex;
		flex-direction: column;
		gap: 2px;
		width: 220px;
		padding: 6px;
		border-radius: var(--radius-float);
		background: var(--surface-float);
		box-shadow: var(--shadow-float);
	}

	.tool-menu button {
		justify-content: flex-start;
		width: 100%;
		padding: 8px 10px;
		border-color: transparent;
		border-radius: calc(var(--radius-float) - 6px);
		color: var(--muted);
	}

	.tool-menu button:hover:not(:disabled):not(.active) {
		border-color: transparent;
		background: var(--surface-float-hover);
		color: var(--text);
	}

	.tool-menu button.active {
		background: var(--accent-soft);
		color: var(--accent);
	}
</style>
