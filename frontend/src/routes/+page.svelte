<script lang="ts">
	import { onMount } from 'svelte';
	import { api, ApiError } from '#lib/api.ts';
	import { extractAndSaveZodSchema } from '#lib/zodExtract.ts';
	import type { CharacterListItem, ImportResult } from '#lib/types.ts';

	interface ImportEntry {
		filename: string;
		status: 'uploading' | 'done' | 'error';
		result?: ImportResult;
		error?: string;
		presetActivated?: boolean;
		zodStatus?: string;
	}

	let characters = $state<CharacterListItem[]>([]);
	let loading = $state(true);
	let loadError = $state('');
	let dragging = $state(false);
	let imports = $state<ImportEntry[]>([]);
	let fileInput: HTMLInputElement | undefined = $state();

	const kindLabels: Record<ImportResult['kind'], string> = {
		card: '角色卡',
		preset: '预设',
		lorebook: '世界书',
		regex: '正则'
	};

	async function loadCharacters() {
		loading = true;
		loadError = '';
		try {
			characters = await api.listCharacters();
		} catch (err) {
			loadError = err instanceof ApiError ? err.message : '加载角色列表失败';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadCharacters();
	});

	async function handleFiles(fileList: FileList | null) {
		if (!fileList || fileList.length === 0) return;
		const files = Array.from(fileList);

		for (const file of files) {
			const idx = imports.length;
			imports = [...imports, { filename: file.name, status: 'uploading' }];
			try {
				const res = await api.importFile(file);
				imports[idx] = { filename: file.name, status: 'done', result: res };
				imports = [...imports];
				if (res.kind === 'card') {
					await loadCharacters();
					if ((res.report.mvu?.zod_scripts?.length ?? 0) > 0) {
						imports[idx] = { ...imports[idx], zodStatus: '解析 Zod schema 中…' };
						imports = [...imports];
						const zodRes = await extractAndSaveZodSchema(res.id);
						imports[idx] = {
							...imports[idx],
							zodStatus: zodRes.ok
								? `已应用精确 schema（${zodRes.fieldCount ?? 0} 字段）`
								: `Zod 解析未完成：${zodRes.error || '未知错误'}`
						};
						imports = [...imports];
					}
				}
			} catch (err) {
				imports[idx] = {
					filename: file.name,
					status: 'error',
					error: err instanceof ApiError ? err.message : '导入失败'
				};
				imports = [...imports];
			}
		}
	}

	function onDrop(e: DragEvent) {
		e.preventDefault();
		dragging = false;
		void handleFiles(e.dataTransfer?.files ?? null);
	}

	function onFileChange(e: Event) {
		const target = e.currentTarget as HTMLInputElement;
		void handleFiles(target.files);
		target.value = '';
	}

	async function setActivePreset(entryIdx: number, presetId: number) {
		try {
			await api.putSettings({ active_preset_id: presetId });
			imports[entryIdx] = { ...imports[entryIdx], presetActivated: true };
			imports = [...imports];
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '设置当前预设失败');
		}
	}

	function countWarnings(res: ImportResult): number {
		const r = res.report;
		return (
			(r.warnings?.length ?? 0) +
			(r.unsupported_macros?.length ?? 0) +
			(r.skipped_markers?.length ?? 0) +
			(r.dropped_regex?.length ?? 0) +
			(r.assistant_entries?.length ?? 0)
		);
	}
</script>

<div class="page">
	<header class="page-head">
		<div>
			<h1>角色列表</h1>
			<p class="muted">导入 SillyTavern 角色卡、预设、世界书或正则脚本，选择角色开始对话</p>
		</div>
	</header>

	<section
		class="dropzone card"
		class:dragging
		role="button"
		tabindex="0"
		ondragover={(e) => {
			e.preventDefault();
			dragging = true;
		}}
		ondragleave={() => (dragging = false)}
		ondrop={onDrop}
		onclick={() => fileInput?.click()}
		onkeydown={(e) => {
			if (e.key === 'Enter' || e.key === ' ') {
				e.preventDefault();
				fileInput?.click();
			}
		}}
	>
		<input
			bind:this={fileInput}
			type="file"
			multiple
			accept=".png,.json"
			hidden
			onchange={onFileChange}
		/>
		<div class="drop-title">拖放文件到此处，或点击选择文件（支持多选）</div>
		<div class="muted drop-sub">
			支持 PNG / JSON 角色卡、预设、世界书与正则脚本（单文件上限 20MB）
		</div>
	</section>

	{#if imports.length > 0}
		<section class="import-results">
			{#each imports as item, idx (item.filename + '-' + idx)}
				<div class="card import-panel">
					<div class="import-head">
						<div class="import-meta">
							{#if item.status === 'uploading'}
								<span class="spinner"></span>
								<strong>{item.filename}</strong>
								<span class="muted">导入中…</span>
							{:else if item.status === 'error'}
								<span class="badge warn">失败</span>
								<strong>{item.filename}</strong>
								<span class="err-text">{item.error}</span>
							{:else if item.result}
								{@const warns = countWarnings(item.result)}
								<span class="badge accent">{kindLabels[item.result.kind]}</span>
								<strong>{item.filename}</strong>
								{#if warns > 0}
									<span class="badge warn">{warns} 项提示</span>
								{:else}
									<span class="badge ok">无警告</span>
								{/if}
								{#if item.result.kind === 'card'}
									<a class="link-btn" href={`/characters/${item.result.id}`}>查看角色</a>
									{#if item.zodStatus}
										<span class="badge">{item.zodStatus}</span>
									{/if}
								{:else if item.result.kind === 'preset'}
									<button
										type="button"
										class="small"
										disabled={item.presetActivated}
										onclick={() => item.result && setActivePreset(idx, item.result.id)}
									>
										{item.presetActivated ? '已设为当前预设' : '设为当前预设'}
									</button>
								{/if}
							{/if}
						</div>
					</div>

					{#if item.result}
						{@const rep = item.result.report}
						<details class="report-details">
							<summary>查看完整导入报告</summary>
							<div class="report-body">
								{#if rep.warnings?.length}
									<div>
										<strong>警告：</strong>
										<ul>
											{#each rep.warnings as w}
												<li>{w}</li>
											{/each}
										</ul>
									</div>
								{/if}
								{#if rep.unsupported_macros?.length}
									<div>
										<strong>不支持的宏：</strong>
										<ul>
											{#each rep.unsupported_macros as m}
												<li>{m.location}：<code>{m.macro}</code></li>
											{/each}
										</ul>
									</div>
								{/if}
								{#if rep.skipped_markers?.length}
									<div>
										<strong>跳过的标记：</strong>
										<span>{rep.skipped_markers.join('、')}</span>
									</div>
								{/if}
								{#if rep.dropped_regex?.length}
									<div>
										<strong>被丢弃的正则：</strong>
										<span>{rep.dropped_regex.join('、')}</span>
									</div>
								{/if}
								{#if rep.assistant_entries?.length}
									<div>
										<strong>原为 assistant 角色的条目：</strong>
										<span>{rep.assistant_entries.join('、')}</span>
									</div>
								{/if}
								{#if rep.mvu}
									<div>
										<strong>MVU 识别：</strong>
										<span class="muted">信号：{rep.mvu.signals?.join('、') || '无'}</span>
										<ul>
											{#if rep.mvu.init_var_entries?.length}
												<li>初始值条目：{rep.mvu.init_var_entries.join('、')}</li>
											{/if}
											{#if rep.mvu.rule_entries?.length}
												<li>规则条目：{rep.mvu.rule_entries.join('、')}</li>
											{/if}
											{#if rep.mvu.output_format_entries?.length}
												<li>已禁用的输出格式条目：{rep.mvu.output_format_entries.join('、')}</li>
											{/if}
											{#if rep.mvu.zod_scripts?.length}
												<li>zod schema 脚本：{rep.mvu.zod_scripts.join('、')}</li>
											{/if}
											{#if rep.mvu.bundle_scripts?.length}
												<li>MVU 脚本包（由内置 Mvu 代替）：{rep.mvu.bundle_scripts.join('、')}</li>
											{/if}
										</ul>
									</div>
								{/if}
								{#if rep.prompt_template?.features?.length || rep.prompt_template?.hidden_render_count}
									<div>
										<strong>Prompt Template（EJS 扩展）：</strong>
										<ul>
											{#each rep.prompt_template.features ?? [] as f}
												<li>
													<code>{f.feature}</code>：{f.handling}{#if f.entries?.length}<span
															class="muted"
														>
															（{f.entries.join('、')}）
														</span>{/if}
												</li>
											{/each}
											{#if rep.prompt_template.hidden_render_count}
												<li>楼层渲染条目暂不显示：{rep.prompt_template.hidden_render_count} 条</li>
											{/if}
										</ul>
									</div>
								{/if}
								{#if !rep.warnings?.length && !rep.unsupported_macros?.length && !rep.skipped_markers?.length && !rep.dropped_regex?.length && !rep.assistant_entries?.length && !rep.mvu && !rep.prompt_template}
									<span class="muted">没有任何警告或异常条目。</span>
								{/if}
							</div>
						</details>
					{/if}
				</div>
			{/each}
		</section>
	{/if}

	{#if loadError}
		<div class="error-banner">{loadError}</div>
	{/if}

	{#if loading}
		<p class="muted">正在加载角色…</p>
	{:else if characters.length === 0}
		<div class="card empty-state">
			<p class="muted">还没有导入角色卡，拖放或点击上方区域开始导入。</p>
		</div>
	{:else}
		<div class="char-grid">
			{#each characters as ch (ch.id)}
				<a href={`/characters/${ch.id}`} class="card char-card">
					<div class="avatar-wrap">
						{#if ch.avatar}
							<img src={ch.avatar} alt={ch.name} loading="lazy" />
						{:else}
							<div class="avatar-fallback">{ch.name.slice(0, 1).toUpperCase()}</div>
						{/if}
					</div>
					<div class="char-info">
						<div class="char-title-row">
							<strong class="char-name">{ch.name}</strong>
							{#if ch.is_mvu}
								<span class="badge accent">MVU</span>
							{/if}
						</div>
						<div class="muted char-meta">{ch.chat_count} 个聊天</div>
						{#if ch.tags.length > 0}
							<div class="tags">
								{#each ch.tags.slice(0, 4) as tag}
									<span class="badge">{tag}</span>
								{/each}
							</div>
						{/if}
					</div>
				</a>
			{/each}
		</div>
	{/if}
</div>

<style>
	.page {
		max-width: 1100px;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		gap: 18px;
	}
	.page-head h1 {
		margin: 0 0 4px;
		font-size: 22px;
	}
	.page-head p {
		margin: 0;
	}
	.dropzone {
		border-style: dashed;
		border-width: 2px;
		text-align: center;
		padding: 24px 16px;
		cursor: pointer;
		transition:
			border-color 0.15s,
			background 0.15s;
	}
	.dropzone:hover,
	.dropzone.dragging {
		border-color: var(--accent);
		background: var(--accent-soft);
	}
	.drop-title {
		font-weight: 600;
		margin-bottom: 4px;
	}
	.drop-sub {
		font-size: 13px;
	}
	.import-results {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.import-panel {
		padding: 12px 14px;
	}
	.import-meta {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px;
	}
	.err-text {
		color: #f8a7b2;
	}
	.link-btn {
		font-size: 13px;
		font-weight: 500;
	}
	button.small {
		padding: 3px 10px;
		font-size: 12px;
	}
	.report-details {
		margin-top: 8px;
		font-size: 13px;
	}
	.report-details summary {
		cursor: pointer;
		color: var(--text-muted);
	}
	.report-body {
		margin-top: 8px;
		padding-top: 8px;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.report-body ul {
		margin: 4px 0 0 18px;
		padding: 0;
	}
	.char-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(230px, 1fr));
		gap: 14px;
	}
	.char-card {
		display: flex;
		flex-direction: column;
		gap: 10px;
		color: inherit;
		text-decoration: none;
		transition:
			border-color 0.15s,
			transform 0.15s;
	}
	.char-card:hover {
		border-color: var(--accent);
		transform: translateY(-1px);
		text-decoration: none;
	}
	.avatar-wrap {
		width: 100%;
		aspect-ratio: 4 / 3;
		border-radius: var(--radius-sm);
		overflow: hidden;
		background: var(--surface-2);
		display: flex;
		align-items: center;
		justify-content: center;
	}
	.avatar-wrap img {
		width: 100%;
		height: 100%;
		object-fit: cover;
	}
	.avatar-fallback {
		font-size: 36px;
		font-weight: 700;
		color: var(--text-muted);
	}
	.char-title-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 6px;
	}
	.char-name {
		font-size: 15px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.char-meta {
		font-size: 12px;
		margin-top: 2px;
	}
	.tags {
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
		margin-top: 8px;
	}
	.empty-state {
		text-align: center;
		padding: 32px;
	}
</style>
