<script lang="ts">
	import { tick, untrack } from 'svelte';
	import Icon from '../../components/Icon.svelte';
	import { t } from '../../i18n/index.ts';

	interface Props {
		value: string;
		generating: boolean;
		activity: string;
		noProfile: boolean;
		onsend: () => void;
		onstop: () => void;
		onmenu: () => void;
		oninput?: (value: string) => void;
		menuButton: HTMLElement | undefined;
		onswipePrev?: () => void;
		onswipeNext?: () => void;
		/** Called when send is pressed with an empty box and the chat ends on an unanswered user message. */
		oncontinue?: () => void;
	}

	let {
		value = $bindable(),
		generating,
		activity,
		noProfile,
		onsend,
		onstop,
		onmenu,
		oninput,
		menuButton = $bindable(),
		onswipePrev,
		onswipeNext,
		oncontinue
	}: Props = $props();

	let textareaEl: HTMLTextAreaElement | undefined = $state();

	function autoResize() {
		if (!textareaEl || generating) return;
		textareaEl.style.height = 'auto';
		const cs = getComputedStyle(textareaEl);
		const lineHeight = parseFloat(cs.lineHeight) || 22;
		const padTop = parseFloat(cs.paddingTop) || 0;
		const padBottom = parseFloat(cs.paddingBottom) || 0;
		const maxHeight = lineHeight * 8 + padTop + padBottom + 2;
		textareaEl.style.height = `${Math.min(textareaEl.scrollHeight, maxHeight)}px`;
	}

	function handleInput() {
		autoResize();
		oninput?.(textareaEl?.value ?? value);
	}

	$effect(() => {
		const _ = value;
		if (!generating) void tick().then(autoResize);
	});

	// Card scripts assign `.value` directly, or through jQuery's `.val()`, and rarely fire a native
	// input event, so follow the assignment itself.
	$effect(() => {
		const el = textareaEl;
		const native = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value');
		if (!el || !native?.get || !native.set) return;
		const { get, set } = native;
		Object.defineProperty(el, 'value', {
			configurable: true,
			get: () => get.call(el),
			set: (next: string) => {
				set.call(el, next);
				const text = get.call(el) as string;
				if (text === untrack(() => value)) return;
				value = text;
				oninput?.(text);
			}
		});
	});

	// Card scripts fill the box and click send in one go (often via `.value = ` with no input
	// event), so read the textarea itself instead of trusting the bound value or disabled state.
	function send() {
		if (textareaEl && textareaEl.value !== value) value = textareaEl.value;
		if (noProfile || generating) return;
		if (value.trim()) onsend();
		else oncontinue?.();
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
		<button
			bind:this={menuButton}
			type="button"
			class="composer-icon menu-btn"
			aria-label={t('chat.toolMenu')}
			title={t('chat.toolMenu')}
			onclick={onmenu}
		>
			<Icon name="menu" size={19} />
		</button>
		<textarea
			bind:this={textareaEl}
			id="send_textarea"
			rows="1"
			bind:value
			hidden={generating}
			disabled={generating || noProfile}
			placeholder={t('chat.inputPlaceholder')}
			oninput={handleInput}
			onkeydown={handleKeydown}></textarea>
		{#if generating}
			<div class="gen-status" role="status" aria-live="polite">
				<span class="gen-dots" aria-hidden="true">
					<span class="gen-dot"></span>
					<span class="gen-dot"></span>
					<span class="gen-dot"></span>
				</span>
				<span class="gen-text">{activity}</span>
			</div>
		{/if}
		{#if generating}
			<button
				id="send_but"
				type="button"
				class="composer-icon stop-btn"
				aria-label={t('chat.stop')}
				title={t('chat.stop')}
				onclick={onstop}
			>
				<Icon name="stop" size={16} />
			</button>
		{:else}
			<button
				id="send_but"
				type="button"
				class="composer-icon primary"
				aria-label={t('chat.send')}
				title={t('chat.send')}
				disabled={noProfile}
				onclick={send}
			>
				<Icon name="send" size={18} />
			</button>
		{/if}
	</div>
</footer>

<style>
	.composer-wrap {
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
		background: var(--surface-float);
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
		gap: 6px;
		align-items: flex-end;
		padding: 6px;
		border-radius: 24px;
		background: var(--surface-float);
		box-shadow: var(--shadow-float);
	}

	.composer-icon {
		flex-shrink: 0;
		width: 36px;
		height: 36px;
		padding: 0;
		border: none;
		border-radius: var(--radius-pill);
	}

	.menu-btn {
		color: var(--muted);
	}

	.menu-btn:hover:not(:disabled) {
		background: var(--surface-float-hover);
		color: var(--text);
	}

	#send_textarea {
		flex: 1;
		min-width: 0;
		resize: none;
		min-height: 0;
		overflow-y: auto;
		border: none;
		background: transparent;
		line-height: 1.5;
		padding: 7px 10px;
	}

	#send_textarea[hidden] {
		display: none;
	}

	.gen-status {
		flex: 1;
		min-width: 0;
		height: 36px;
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 0 10px;
		color: var(--muted);
	}

	.gen-dots {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		flex-shrink: 0;
	}

	.gen-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: var(--accent);
		animation: gen-dot-bounce 0.667s cubic-bezier(0.333, 0, 0.667, 1) infinite alternate;
	}

	.gen-dot:nth-child(1) {
		animation-delay: -0.267s;
	}

	.gen-dot:nth-child(2) {
		animation-delay: -0.133s;
	}

	.gen-dot:nth-child(3) {
		animation-delay: 0s;
	}

	.gen-text {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		line-height: 36px;
	}

	@keyframes gen-dot-bounce {
		from {
			transform: translateY(3px) scale(0.7);
		}
		to {
			transform: translateY(-3px) scale(1);
		}
	}

	@media (prefers-reduced-motion: reduce) {
		.gen-dot {
			animation-name: gen-dot-pulse;
		}
	}

	@keyframes gen-dot-pulse {
		from {
			opacity: 0.35;
		}
		to {
			opacity: 1;
		}
	}

	.stop-btn {
		color: var(--accent);
	}
</style>
