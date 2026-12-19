<script lang="ts">
	import Field from '../../components/Field.svelte';
	import Modal from '../../components/Modal.svelte';
	import Tabs from '../../components/Tabs.svelte';
	import { t } from '../../i18n/index.ts';
	import { api, ApiError } from '../../lib/api.ts';
	import { isCandidates } from '../../lib/skills.ts';
	import type { Skill, SkillCandidate, SkillInstallResult } from '../../lib/types.ts';
	import { toast } from '../../stores/toast.svelte.ts';

	interface Props {
		open: boolean;
		onclose: () => void;
		oninstalled: (skills: Skill[]) => void;
	}

	type InstallTab = 'file' | 'url' | 'paste';

	let { open, onclose, oninstalled }: Props = $props();

	let activeTab = $state<InstallTab>('file');
	let selectedFile = $state<File | null>(null);
	let urlInput = $state('');
	let pasteName = $state('');
	let pasteDesc = $state('');
	let pasteContent = $state('');

	let candidates = $state<SkillCandidate[] | null>(null);
	let selectedPaths = $state<string[]>([]);
	let candidateSource = $state<{ kind: 'file'; file: File } | { kind: 'url'; url: string } | null>(
		null
	);

	let submitting = $state(false);
	let errorMsg = $state('');

	const tabItems = $derived([
		{ id: 'file', label: t('settings.skillsTabFile') },
		{ id: 'url', label: t('settings.skillsTabUrl') },
		{ id: 'paste', label: t('settings.skillsTabPaste') }
	]);

	function reset() {
		activeTab = 'file';
		selectedFile = null;
		urlInput = '';
		pasteName = '';
		pasteDesc = '';
		pasteContent = '';
		candidates = null;
		selectedPaths = [];
		candidateSource = null;
		errorMsg = '';
		submitting = false;
	}

	$effect(() => {
		if (!open) {
			reset();
		}
	});

	function handleFileChange(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		selectedFile = input.files?.[0] ?? null;
		errorMsg = '';
	}

	function togglePath(path: string, checked: boolean) {
		if (checked) {
			if (!selectedPaths.includes(path)) selectedPaths = [...selectedPaths, path];
		} else {
			selectedPaths = selectedPaths.filter((p) => p !== path);
		}
	}

	async function performInstall(
		send: (replace: boolean) => Promise<SkillInstallResult>,
		source: { kind: 'file'; file: File } | { kind: 'url'; url: string } | null
	) {
		submitting = true;
		errorMsg = '';
		try {
			const res = await send(false);
			if (isCandidates(res)) {
				candidates = res.candidates;
				selectedPaths = [];
				candidateSource = source;
				return;
			}
			toast('ok', t('settings.skillsInstalled', { count: res.skills.length }));
			oninstalled(res.skills);
			onclose();
		} catch (err) {
			if (err instanceof ApiError && err.status === 409 && err.code === 'skill_exists') {
				if (window.confirm(t('settings.skillsOverwriteConfirm', { message: err.message }))) {
					try {
						const res2 = await send(true);
						if (!isCandidates(res2)) {
							toast('ok', t('settings.skillsInstalled', { count: res2.skills.length }));
							oninstalled(res2.skills);
							onclose();
						}
					} catch (err2) {
						errorMsg = err2 instanceof ApiError ? err2.message : t('common.saveFailed');
					}
				}
				return;
			}
			errorMsg = err instanceof ApiError ? err.message : t('common.saveFailed');
		} finally {
			submitting = false;
		}
	}

	async function submit() {
		if (submitting) return;

		if (candidates !== null && candidateSource) {
			if (selectedPaths.length === 0) return;
			const paths = [...selectedPaths];
			const src = candidateSource;
			if (src.kind === 'file') {
				await performInstall(
					(replace) => api.installSkillFile(src.file, { paths, replace }),
					src
				);
			} else {
				await performInstall(
					(replace) => api.installSkillUrl(src.url, { paths, replace }),
					src
				);
			}
			return;
		}

		if (activeTab === 'file') {
			if (!selectedFile) {
				errorMsg = t('settings.skillsFileRequired');
				return;
			}
			const file = selectedFile;
			await performInstall((replace) => api.installSkillFile(file, { replace }), {
				kind: 'file',
				file
			});
			return;
		}

		if (activeTab === 'url') {
			const url = urlInput.trim();
			if (!url) {
				errorMsg = t('settings.skillsUrlRequired');
				return;
			}
			await performInstall((replace) => api.installSkillUrl(url, { replace }), {
				kind: 'url',
				url
			});
			return;
		}

		const name = pasteName.trim();
		const content = pasteContent.trim();
		if (!name) {
			errorMsg = t('settings.skillsNameRequired');
			return;
		}
		if (!content) {
			errorMsg = t('settings.skillsContentRequired');
			return;
		}
		await performInstall(
			(replace) =>
				api.installSkillText({ name, description: pasteDesc.trim(), content }, { replace }),
			null
		);
	}

	const canSubmit = $derived(
		candidates !== null
			? selectedPaths.length > 0 && !submitting
			: !submitting
	);
</script>

<Modal {open} title={t('settings.skillsInstallTitle')} {onclose}>
	<div class="skill-install">
		{#if candidates !== null}
			<p class="muted hint">{t('settings.skillsCandidatesHint')}</p>
			<div class="candidate-list">
				{#each candidates as cand (cand.path)}
					{@const checked = selectedPaths.includes(cand.path)}
					<label class="candidate-row" class:broken={!!cand.error}>
						<input
							type="checkbox"
							checked={checked && !cand.error}
							disabled={!!cand.error}
							onchange={(e) => togglePath(cand.path, (e.currentTarget as HTMLInputElement).checked)}
						/>
						<div class="candidate-info">
							<div class="candidate-name">{cand.name}</div>
							{#if cand.description}
								<div class="candidate-desc muted">{cand.description}</div>
							{/if}
							<div class="candidate-path muted">{cand.path}</div>
							{#if cand.error}
								<div class="candidate-error">{cand.error}</div>
							{/if}
						</div>
					</label>
				{/each}
			</div>
		{:else}
			<Tabs
				items={tabItems}
				active={activeTab}
				onchange={(id) => {
					activeTab = id as InstallTab;
					errorMsg = '';
				}}
			/>

			<div class="tab-panel">
				{#if activeTab === 'file'}
					<Field label={t('settings.skillsFileChoose')} hint={t('settings.skillsFileHint')}>
						<input
							type="file"
							accept=".md,.zip"
							onchange={handleFileChange}
						/>
					</Field>
					{#if selectedFile}
						<div class="muted file-name">{selectedFile.name}</div>
					{/if}
				{:else if activeTab === 'url'}
					<Field label={t('settings.skillsUrlLabel')} hint={t('settings.skillsUrlHint')}>
						<input
							type="url"
							placeholder={t('settings.skillsUrlPlaceholder')}
							bind:value={urlInput}
						/>
					</Field>
				{:else}
					<Field label={t('settings.skillsName')}>
						<input type="text" bind:value={pasteName} required />
					</Field>
					<Field label={t('settings.skillsDescription')}>
						<input type="text" bind:value={pasteDesc} />
					</Field>
					<Field label={t('settings.skillsContent')}>
						<textarea class="paste-area" rows="8" bind:value={pasteContent}></textarea>
					</Field>
				{/if}
			</div>
		{/if}

		{#if errorMsg}
			<p class="error-text" role="alert">{errorMsg}</p>
		{/if}
	</div>

	{#snippet footer()}
		<div class="modal-actions">
			{#if candidates !== null}
				<button
					type="button"
					disabled={submitting}
					onclick={() => {
						candidates = null;
						selectedPaths = [];
						candidateSource = null;
						errorMsg = '';
					}}
				>
					{t('settings.skillsBack')}
				</button>
			{/if}
			<button type="button" onclick={onclose}>{t('common.cancel')}</button>
			<button type="button" class="primary" disabled={!canSubmit} onclick={submit}>
				{submitting ? t('settings.skillsInstalling') : t('settings.skillsConfirmInstall')}
			</button>
		</div>
	{/snippet}
</Modal>

<style>
	.skill-install {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}

	.tab-panel {
		display: flex;
		flex-direction: column;
		gap: 12px;
		padding-top: 4px;
	}

	.hint,
	.file-name {
		margin: 0;
		font-size: 12px;
	}

	.tab-panel input[type='url'],
	.tab-panel input[type='text'],
	.tab-panel textarea {
		width: 100%;
		box-sizing: border-box;
	}

	.paste-area {
		font-family: var(--font-mono);
		min-height: 160px;
	}

	.candidate-list {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	.candidate-row {
		display: flex;
		align-items: flex-start;
		gap: 10px;
		padding: 10px 12px;
		border: 1px solid var(--line);
		border-radius: var(--radius);
		cursor: pointer;
	}

	.candidate-row:hover {
		background: var(--bg-soft);
	}

	.candidate-info {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}

	.candidate-name {
		font-weight: 500;
	}

	.candidate-desc,
	.candidate-path {
		font-size: 12px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.candidate-path {
		font-family: var(--font-mono);
	}

	.candidate-row.broken {
		cursor: default;
		opacity: 0.6;
	}

	.candidate-error {
		font-size: 12px;
		color: var(--danger);
	}

	.error-text {
		margin: 0;
		font-size: 13px;
		color: var(--danger);
	}

	.modal-actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}
</style>
