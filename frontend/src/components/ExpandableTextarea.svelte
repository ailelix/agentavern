<script lang="ts">
	import EditorModal from './EditorModal.svelte';
	import { t } from '../i18n/index.ts';

	interface Props {
		value: string;
		rows?: number;
		label: string;
	}

	let { value = $bindable(), rows = 3, label }: Props = $props();
	let open = $state(false);
	let draft = $state('');
	let dirty = $derived(draft !== value);

	function expand() {
		draft = value;
		open = true;
	}

	function save() {
		value = draft;
		open = false;
	}
</script>

<div class="expandable-textarea">
	<textarea {rows} bind:value aria-label={label}></textarea>
	<button
		type="button"
		class="expand-btn"
		aria-label={t('editor.expand')}
		title={t('editor.expand')}
		onclick={expand}
	>
		<svg
			width="14"
			height="14"
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			stroke-width="1.75"
			stroke-linecap="round"
			stroke-linejoin="round"
			aria-hidden="true"
		>
			<path d="M8 3H3v5M16 3h5v5M8 21H3v-5M16 21h5v-5" />
			<path d="m3 3 6 6M21 3l-6 6M3 21l6-6M21 21l-6-6" />
		</svg>
	</button>
</div>

<EditorModal
	{open}
	title={label}
	{dirty}
	saveLabel={t('common.confirm')}
	onsave={save}
	onclose={() => (open = false)}
>
	<textarea class="editor-fill" bind:value={draft} aria-label={label}></textarea>
</EditorModal>

<style>
	.expandable-textarea {
		position: relative;
		width: 100%;
		min-width: 0;
	}

	.expandable-textarea > textarea {
		display: block;
		padding-right: 36px;
	}

	.expand-btn {
		position: absolute;
		top: 4px;
		right: 4px;
		width: 26px;
		height: 26px;
		padding: 0;
		border-color: transparent;
		background: var(--surface);
		color: var(--muted);
	}

	.expand-btn:hover:not(:disabled) {
		border-color: var(--line);
		color: var(--text);
	}
</style>
