<script lang="ts">
	import EditorModal from './EditorModal.svelte';
	import Icon from './Icon.svelte';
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
	<textarea
		{rows}
		bind:value
		aria-label={label}
		style:min-height={`calc(${Math.max(2, rows)}lh + 14px)`}></textarea>
	<button
		type="button"
		class="expand-btn"
		aria-label={t('editor.expand')}
		title={t('editor.expand')}
		onclick={expand}
	>
		<Icon name="expand" size={14} />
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
