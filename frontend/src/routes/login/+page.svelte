<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, ApiError } from '#lib/api.ts';

	let password = $state('');
	let error = $state('');
	let submitting = $state(false);

	onMount(async () => {
		try {
			const st = await api.authStatus();
			if (!st.enabled || st.authenticated) {
				void goto('/');
			}
		} catch {
			// ignore
		}
	});

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		submitting = true;
		try {
			await api.login(password);
			window.location.href = '/';
		} catch (err) {
			error = err instanceof ApiError ? err.message : '登录失败';
		} finally {
			submitting = false;
		}
	}
</script>

<div class="card login-box">
	<h1>AgenTavern</h1>
	<p class="muted">请输入访问密码以继续</p>

	{#if error}
		<div class="error-banner">{error}</div>
	{/if}

	<form onsubmit={submit}>
		<label class="field">
			<span>访问密码</span>
			<input type="password" bind:value={password} placeholder="输入密码" required />
		</label>
		<button class="primary submit-btn" type="submit" disabled={submitting}>
			{submitting ? '登录中…' : '登录'}
		</button>
	</form>
</div>

<style>
	.login-box {
		width: 100%;
		max-width: 360px;
	}
	h1 {
		margin: 0 0 4px;
		font-size: 20px;
	}
	.field {
		display: flex;
		flex-direction: column;
		gap: 6px;
		margin: 14px 0;
	}
	.submit-btn {
		width: 100%;
		padding: 9px;
	}
</style>
