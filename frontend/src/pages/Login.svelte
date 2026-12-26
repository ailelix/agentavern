<script lang="ts">
	import { onMount } from 'svelte';
	import Field from '../components/Field.svelte';
	import { t } from '../i18n/index.ts';
	import { api, ApiError } from '../lib/api.ts';
	import { navigate } from '../router.svelte.ts';

	interface Props {
		onauthenticated?: () => void;
	}

	let { onauthenticated }: Props = $props();

	let password = $state('');
	let error = $state('');
	let submitting = $state(false);

	onMount(async () => {
		try {
			const st = await api.authStatus();
			if (!st.enabled || st.authenticated) {
				onauthenticated?.();
				navigate('/', { replace: true });
			}
		} catch {
			// ignore transient error
		}
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		submitting = true;
		try {
			await api.login(password);
			onauthenticated?.();
			navigate('/', { replace: true });
		} catch (err) {
			error = err instanceof ApiError ? err.message : t('login.failed');
		} finally {
			submitting = false;
		}
	}
</script>

<div class="login-wrap">
	<div class="login-box">
		<h1>{t('app.name')}</h1>
		<p class="muted desc">{t('login.desc')}</p>

		{#if error}
			<div class="err-banner">{error}</div>
		{/if}

		<form onsubmit={submit}>
			<Field label={t('login.label')} forId="login-password">
				<input
					id="login-password"
					type="password"
					bind:value={password}
					placeholder={t('login.placeholder')}
					required
				/>
			</Field>
			<button class="primary submit-btn" type="submit" disabled={submitting}>
				{submitting ? t('login.submitting') : t('login.submit')}
			</button>
		</form>
	</div>
</div>

<style>
	.login-wrap {
		min-height: 100dvh;
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 16px;
	}

	.login-box {
		width: 100%;
		max-width: 360px;
		background: var(--surface);
		border: 1px solid var(--line);
		border-radius: var(--radius);
		padding: 22px;
	}

	h1 {
		margin: 0 0 4px;
		font-size: 18px;
	}

	.desc {
		margin: 0 0 16px;
		font-size: 13px;
	}

	.err-banner {
		border: 1px solid var(--danger);
		color: var(--danger);
		background: rgba(226, 93, 112, 0.1);
		border-radius: var(--radius);
		padding: 8px 10px;
		font-size: 13px;
		margin-bottom: 12px;
	}

	.submit-btn {
		width: 100%;
		padding: 8px 12px;
	}
</style>
