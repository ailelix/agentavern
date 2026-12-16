<script lang="ts">
	import type { EditFrame } from './draftEditPlayer.ts';

	interface Props {
		text: string;
		frame: EditFrame | null;
	}

	let { text, frame }: Props = $props();
</script>

<pre class="streaming-pre">{#if frame}{frame.before}<span class="edit-cover" class:reveal={frame.phase === 'reveal'} style="--fade-ms: {frame.fadeMs}ms">{frame.text}</span>{frame.after}{:else}{text}{/if}</pre>

<style>
	.streaming-pre {
		margin: 0;
		white-space: pre-wrap;
		word-break: break-word;
		font-family: inherit;
	}

	.edit-cover {
		background: var(--accent);
		color: transparent;
		border-radius: 3px;
		box-decoration-break: clone;
		-webkit-box-decoration-break: clone;
	}

	.edit-cover.reveal {
		animation: cover-fade var(--fade-ms) ease-out forwards;
	}

	@keyframes cover-fade {
		from {
			background-color: var(--accent);
			color: transparent;
		}
		to {
			background-color: transparent;
			color: var(--text);
		}
	}
</style>
