<script lang="ts">
	import '../app.css';
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import favicon from '#lib/assets/favicon.svg';
	import { api } from '#lib/api.ts';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	let authEnabled = $state(false);
	let authenticated = $state(true);

	let isLoginPage = $derived(page.url.pathname === '/login');
	let isChatPage = $derived(page.url.pathname.startsWith('/chat/'));

	async function refreshAuth() {
		try {
			const st = await api.authStatus();
			authEnabled = st.enabled;
			authenticated = st.authenticated;
			if (st.enabled && !st.authenticated && page.url.pathname !== '/login') {
				void goto('/login');
			}
		} catch {
			// ignore transient network errors on initial load
		}
	}

	onMount(() => {
		void refreshAuth();
	});

	async function handleLogout() {
		await api.logout();
		authenticated = false;
		void goto('/login');
	}
</script>

<svelte:head>
	<link rel="icon" href={favicon} />
</svelte:head>

{#if isLoginPage}
	<div class="login-shell">
		{@render children()}
	</div>
{:else}
	<div class="app-shell">
		<nav class="sidebar" aria-label="主导航">
			<div class="brand">
				<a href="/">AgenTavern</a>
			</div>
			<div class="nav-links">
				<a
					href="/"
					class="nav-item"
					class:active={page.url.pathname === '/' || page.url.pathname.startsWith('/characters/')}
				>
					角色
				</a>
				<a
					href="/settings"
					class="nav-item"
					class:active={page.url.pathname.startsWith('/settings')}
				>
					设置
				</a>
			</div>
			{#if authEnabled && authenticated}
				<button class="ghost logout-btn" type="button" onclick={handleLogout}>退出登录</button>
			{/if}
		</nav>

		<main class="main-area" class:chat-full={isChatPage}>
			{@render children()}
		</main>
	</div>
{/if}

<style>
	.login-shell {
		min-height: 100vh;
		display: flex;
		align-items: center;
		justify-content: center;
		padding: 16px;
	}

	.app-shell {
		display: flex;
		min-height: 100vh;
		height: 100vh;
	}

	.sidebar {
		width: 200px;
		flex-shrink: 0;
		background: var(--surface);
		border-right: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		padding: 16px 12px;
		gap: 16px;
	}

	.brand a {
		font-size: 17px;
		font-weight: 700;
		color: var(--text);
		letter-spacing: 0.2px;
		padding: 0 8px;
		text-decoration: none;
	}

	.nav-links {
		display: flex;
		flex-direction: column;
		gap: 4px;
		flex: 1;
	}

	.nav-item {
		display: block;
		padding: 8px 12px;
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		font-weight: 500;
		text-decoration: none;
		transition: background 0.15s, color 0.15s;
	}

	.nav-item:hover {
		background: var(--surface-2);
		color: var(--text);
		text-decoration: none;
	}

	.nav-item.active {
		background: var(--accent-soft);
		color: var(--accent-hover);
	}

	.logout-btn {
		text-align: left;
		color: var(--text-muted);
		font-size: 13px;
	}

	.main-area {
		flex: 1;
		min-width: 0;
		overflow-y: auto;
		padding: 24px;
	}

	.main-area.chat-full {
		padding: 0;
		overflow: hidden;
		display: flex;
		flex-direction: column;
	}

	@media (max-width: 767px) {
		.app-shell {
			flex-direction: column;
			height: auto;
			min-height: 100vh;
		}

		.sidebar {
			width: 100%;
			flex-direction: row;
			align-items: center;
			padding: 10px 14px;
			border-right: none;
			border-bottom: 1px solid var(--border);
		}

		.nav-links {
			flex-direction: row;
			gap: 8px;
		}

		.nav-item {
			padding: 6px 10px;
		}

		.main-area {
			padding: 14px;
		}

		.main-area.chat-full {
			padding: 0;
			height: calc(100vh - 53px);
		}
	}
</style>
