<script lang="ts">
	import Modal from '../../components/Modal.svelte';
	import { formatCostUSD } from '../../format.ts';
	import { formatDateTime, t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import type { UserProfileResponse } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		onclose: () => void;
	}

	let { open, onclose }: Props = $props();

	let profile = $state<UserProfileResponse | null>(null);
	let content = $state('');
	let dirty = $state(false);
	let loading = $state(false);
	let saving = $state(false);
	let clearing = $state(false);
	let runningReq = $state(false);
	let confirmingClear = $state(false);

	async function loadProfile(preserveEdits = false) {
		if (!preserveEdits) loading = true;
		try {
			const res = await api.getUserProfile();
			profile = res;
			if (!preserveEdits || !dirty) {
				content = res.content;
				dirty = false;
			}
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.loadFailed'));
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		if (!open) {
			confirmingClear = false;
			return;
		}
		dirty = false;
		void loadProfile(false);
	});

	$effect(() => {
		if (!open || !profile?.running) return;
		const timer = setInterval(() => {
			void loadProfile(true);
		}, 2000);
		return () => clearInterval(timer);
	});

	async function save() {
		saving = true;
		try {
			await api.putUserProfile(content);
			dirty = false;
			toast('info', t('settings.userProfileSaved'));
			await loadProfile(false);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			saving = false;
		}
	}

	async function clearProfile() {
		clearing = true;
		try {
			await api.deleteUserProfile();
			confirmingClear = false;
			dirty = false;
			toast('info', t('settings.userProfileCleared'));
			await loadProfile(false);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			clearing = false;
		}
	}

	async function runNow() {
		runningReq = true;
		try {
			await api.runUserProfile();
			toast('info', t('settings.userProfileRunQueued'));
			await loadProfile(true);
		} catch (err) {
			toast('error', err instanceof ApiError ? err.message : t('common.saveFailed'));
		} finally {
			runningReq = false;
		}
	}
</script>

<Modal {open} title={t('settings.userProfileModalTitle')} size="editor" {onclose}>
	<div class="editor-wrap">
		{#if profile}
			<div class="meta-bar">
				<span class="meta-item">
					<span class="muted">{t('settings.userProfileUnprocessed')}：</span>
					<strong class="mono">{profile.unprocessed}</strong>
				</span>
				<span class="meta-item">
					<span class="muted">{t('settings.userProfileLastRunAt')}：</span>
					<span>
						{#if profile.running}
							{t('settings.userProfileRunning')}
						{:else if profile.last_run_at}
							{formatDateTime(profile.last_run_at)}
						{:else}
							{t('settings.userProfileNeverRun')}
						{/if}
					</span>
				</span>
				{#if profile.last_run}
					<span class="meta-item">
						<span class="muted">{t('settings.userProfileLastResult')}：</span>
						{#if profile.last_run.status === 'done'}
							<span>
								{t('settings.userProfileRunOk', {
									model: profile.last_run.model || '—',
									cost:
										profile.last_run.cost_usd !== null
											? formatCostUSD(profile.last_run.cost_usd)
											: '—'
								})}
							</span>
						{:else if profile.last_run.status === 'error' || profile.last_run.status === 'cancelled'}
							<span class="err-text">
								{t('settings.userProfileRunError', {
									error: profile.last_run.error || profile.last_run.status
								})}
							</span>
						{:else}
							<span>{profile.last_run.status}</span>
						{/if}
					</span>
				{/if}
			</div>
		{/if}

		<textarea
			class="doc-textarea"
			bind:value={content}
			disabled={loading}
			oninput={() => (dirty = true)}
			spellcheck="false"
		></textarea>
	</div>

	{#snippet footer()}
		<div class="foot-row">
			<div class="foot-left">
				{#if confirmingClear}
					<button
						type="button"
						class="danger"
						disabled={clearing}
						onclick={clearProfile}
					>
						{t('settings.userProfileClearConfirm')}
					</button>
					<button
						type="button"
						disabled={clearing}
						onclick={() => (confirmingClear = false)}
					>
						{t('common.cancel')}
					</button>
				{:else}
					<button
						type="button"
						class="danger"
						disabled={loading || clearing}
						onclick={() => (confirmingClear = true)}
					>
						{t('settings.userProfileClear')}
					</button>
				{/if}
				<button
					type="button"
					disabled={loading || runningReq || Boolean(profile?.running)}
					onclick={runNow}
				>
					{profile?.running ? t('settings.userProfileRunning') : t('settings.userProfileRunNow')}
				</button>
			</div>
			<div class="foot-right">
				<button type="button" onclick={onclose}>{t('common.close')}</button>
				<button type="button" class="primary" disabled={loading || saving} onclick={save}>
					{t('settings.userProfileSave')}
				</button>
			</div>
		</div>
	{/snippet}
</Modal>

<style>
	.editor-wrap {
		display: flex;
		flex-direction: column;
		gap: 10px;
		height: 100%;
		min-height: 0;
	}

	.meta-bar {
		display: flex;
		flex-wrap: wrap;
		gap: 8px 18px;
		padding: 8px 10px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		background: var(--surface);
		font-size: 12.5px;
		flex-shrink: 0;
	}

	.meta-item {
		display: inline-flex;
		align-items: center;
		gap: 2px;
	}

	.err-text {
		color: var(--danger);
	}

	.doc-textarea {
		flex: 1;
		min-height: 320px;
		width: 100%;
		resize: none;
		font-family: var(--font-mono);
		font-size: 13px;
		line-height: 1.6;
	}

	.foot-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		width: 100%;
		flex-wrap: wrap;
	}

	.foot-left,
	.foot-right {
		display: flex;
		align-items: center;
		gap: 8px;
	}
</style>
