<script lang="ts">
	import { tick } from 'svelte';
	import { t } from '../../i18n/index.ts';

	interface Props {
		mode: 'polish' | 'fix';
		onsubmit: (instruction: string) => void;
		oncancel: () => void;
	}

	let { mode, onsubmit, oncancel }: Props = $props();

	let instruction = $state('');
	let inputEl: HTMLInputElement | undefined = $state();

	$effect(() => {
		instruction = '';
		void tick().then(() => inputEl?.focus());
	});

	function handleKeydown(e: KeyboardEvent) {
		if (e.key === 'Escape') {
			e.preventDefault();
			oncancel();
		}
	}

	function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		if (mode === 'fix' && !instruction.trim()) return;
		onsubmit(instruction.trim());
	}
</script>

<form class="inline-prompt" onsubmit={handleSubmit}>
	<input
		bind:this={inputEl}
		type="text"
		bind:value={instruction}
		placeholder={mode === 'polish' ? t('chat.polishPlaceholder') : t('chat.fixPlaceholder')}
		required={mode === 'fix'}
		onkeydown={handleKeydown}
	/>
	<button type="submit" class="primary" disabled={mode === 'fix' && !instruction.trim()}>
		{mode === 'polish' ? t('chat.polishSubmit') : t('chat.fixSubmit')}
	</button>
	<button type="button" onclick={oncancel}>{t('common.cancel')}</button>
</form>

<style>
	.inline-prompt {
		display: flex;
		gap: 6px;
		align-items: center;
		margin-top: 8px;
		flex-wrap: wrap;
	}

	.inline-prompt input {
		flex: 1;
		min-width: 180px;
	}
</style>
