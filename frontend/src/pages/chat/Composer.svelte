<script lang="ts">
	import { tick } from 'svelte';
	import { t } from '../../i18n/index.ts';

	interface Props {
		value: string;
		generating: boolean;
		noProfile: boolean;
		onsend: () => void;
		onstop: () => void;
		onswipePrev?: () => void;
		onswipeNext?: () => void;
	}

	let {
		value = $bindable(),
		generating,
		noProfile,
		onsend,
		onstop,
		onswipePrev,
		onswipeNext
	}: Props = $props();

	let textareaEl: HTMLTextAreaElement | undefined = $state();

	function autoResize() {
		if (!textareaEl) return;
		textareaEl.style.height = 'auto';
		const cs = getComputedStyle(textareaEl);
		const lineHeight = parseFloat(cs.lineHeight) || 22;
		const padTop = parseFloat(cs.paddingTop) || 0;
		const padBottom = parseFloat(cs.paddingBottom) || 0;
		const maxHeight = lineHeight * 8 + padTop + padBottom + 2;
		textareaEl.style.height = `${Math.min(textareaEl.scrollHeight, maxHeight)}px`;
	}

	$effect(() => {
		const _ = value;
		void tick().then(autoResize);
	});

	// Card scripts fill the box and click send in one go (often via `.value = ` with no input
	// event), so read the textarea itself instead of trusting the bound value or disabled state.
	function send() {
		if (textareaEl && textareaEl.value !== value) value = textareaEl.value;
		if (!noProfile && !generating && value.trim()) onsend();
	}

	function handleKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			send();
			return;
		}
		if (!value && !generating) {
			if (e.key === 'ArrowLeft' && onswipePrev) {
				e.preventDefault();
				onswipePrev();
			} else if (e.key === 'ArrowRight' && onswipeNext) {
				e.preventDefault();
				onswipeNext();
			}
		}
	}
</script>

<footer class="composer-wrap">
	{#if noProfile}
		<div class="no-profile-banner">
			<span>{t('chat.noProfileBanner')}</span>
			<a href="/models" class="models-link">{t('chat.goToModels')}</a>
		</div>
	{/if}
	<div class="composer">
		<textarea
			bind:this={textareaEl}
			id="send_textarea"
			rows="1"
			bind:value
			disabled={generating || noProfile}
			placeholder={t('chat.inputPlaceholder')}
			oninput={autoResize}
			onkeydown={handleKeydown}></textarea>
		{#if generating}
			<button id="send_but" type="button" class="stop-btn" onclick={onstop}>
				{t('chat.stop')}
			</button>
		{:else}
			<button id="send_but" type="button" class="primary" disabled={noProfile} onclick={send}>
				{t('chat.send')}
			</button>
		{/if}
	</div>
</footer>

<style>
	.composer-wrap {
		border-top: 1px solid var(--line);
		background: var(--bg);
		padding: 8px 14px;
		display: flex;
		flex-direction: column;
		gap: 8px;
		flex-shrink: 0;
	}

	.no-profile-banner {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		padding: 6px 10px;
		border: 1px solid var(--warn);
		border-radius: var(--radius);
		background: var(--surface);
		color: var(--warn);
		font-size: 13px;
	}

	.models-link {
		color: var(--accent);
		font-weight: 500;
		text-decoration: underline;
		flex-shrink: 0;
	}

	.composer {
		display: flex;
		gap: 8px;
		align-items: flex-end;
	}

	#send_textarea {
		flex: 1;
		min-width: 0;
		resize: none;
		overflow-y: auto;
		line-height: 1.5;
		padding: 7px 10px;
	}

	#send_but {
		flex-shrink: 0;
		height: 36px;
		padding: 0 16px;
	}

	.stop-btn {
		border-color: var(--accent);
		color: var(--accent);
	}
</style>
