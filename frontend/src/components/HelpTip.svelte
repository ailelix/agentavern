<script lang="ts">
	interface Props {
		text: string;
	}

	let { text }: Props = $props();
	const id = $props.id();

	let btn: HTMLButtonElement | undefined = $state();
	let bubble: HTMLElement | undefined = $state();

	const GAP = 6;
	const EDGE = 8;

	// The bubble lives in the top layer (popover) so scrolling sheets and dialogs can't clip it.
	function show() {
		if (!btn || !bubble) return;
		if (!bubble.matches(':popover-open')) bubble.showPopover();
		const anchor = btn.getBoundingClientRect();
		const box = bubble.getBoundingClientRect();
		const left = Math.max(EDGE, Math.min(anchor.left - EDGE, window.innerWidth - box.width - EDGE));
		let top = anchor.bottom + GAP;
		if (top + box.height > window.innerHeight - EDGE) top = anchor.top - GAP - box.height;
		bubble.style.left = `${left}px`;
		bubble.style.top = `${Math.max(EDGE, top)}px`;
	}

	function hide() {
		if (bubble?.matches(':popover-open')) bubble.hidePopover();
	}
</script>

<button
	bind:this={btn}
	type="button"
	class="help-btn"
	aria-describedby={id}
	onmouseenter={show}
	onmouseleave={hide}
	onfocus={show}
	onblur={hide}
>
	?
</button>
<span bind:this={bubble} class="help-bubble" popover="manual" role="tooltip" {id}>{text}</span>

<style>
	.help-btn {
		width: 16px;
		height: 16px;
		padding: 0;
		border: 1px solid var(--line);
		border-radius: 50%;
		background: transparent;
		color: var(--muted);
		font-size: 11px;
		line-height: 1;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
		cursor: help;
	}

	.help-btn:hover,
	.help-btn:focus-visible {
		background: transparent;
		border-color: var(--muted);
		color: var(--text);
	}

	.help-bubble {
		position: fixed;
		inset: auto;
		margin: 0;
		width: max-content;
		max-width: 260px;
		padding: 6px 10px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface-2);
		color: var(--text);
		box-shadow: var(--shadow-float);
		font-size: 12px;
		line-height: 1.5;
		white-space: normal;
		overflow: visible;
		pointer-events: none;
	}
</style>
