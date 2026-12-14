<script lang="ts">
	import type { Snippet } from 'svelte';
	import Modal from './Modal.svelte';
	import { t } from '../i18n/index.ts';

	interface Props {
		open: boolean;
		title: string;
		dirty: boolean;
		saving?: boolean;
		saveLabel?: string;
		onsave: () => void | Promise<void>;
		onclose: () => void;
		fields?: Snippet;
		children: Snippet;
		extraFooter?: Snippet;
	}

	let {
		open,
		title,
		dirty,
		saving = false,
		saveLabel = t('common.save'),
		onsave,
		onclose,
		fields,
		children,
		extraFooter
	}: Props = $props();

	function requestClose() {
		if (dirty && !window.confirm(t('editor.discardConfirm'))) return;
		onclose();
	}

	function save() {
		if (saving) return;
		void onsave();
	}
</script>

<Modal {open} {title} onclose={requestClose} size="editor">
	{#if fields}
		<div class="editor-fields">
			{@render fields()}
		</div>
	{/if}
	{@render children()}
	{#snippet footer()}
		<div class="editor-footer">
			<div class="extra-footer">
				{#if extraFooter}
					{@render extraFooter()}
				{/if}
			</div>
			<div class="editor-actions">
				<button type="button" onclick={requestClose}>{t('common.cancel')}</button>
				<button type="button" class="primary" disabled={saving} onclick={save}>
					{saving ? t('common.saving') : saveLabel}
				</button>
			</div>
		</div>
	{/snippet}
</Modal>

<style>
	:global(.modal.editor .modal-body) {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	:global(textarea.editor-fill) {
		flex: 1;
		min-height: 200px;
		resize: none;
		font-family: var(--font-mono);
	}

	.editor-fields {
		flex-shrink: 0;
	}

	.editor-footer {
		width: 100%;
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
	}

	.extra-footer,
	.editor-actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}

	@media (max-width: 767px) {
		.editor-footer {
			align-items: stretch;
			flex-wrap: wrap;
		}

		.editor-actions {
			margin-left: auto;
		}
	}
</style>
