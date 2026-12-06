<script lang="ts">
	import { onMount } from 'svelte';
	import { api, ApiError } from '#lib/api.ts';
	import type {
		AppSettings,
		ConnectionParams,
		ConnectionTestResult,
		ConnectionView,
		Persona,
		PresetEntry,
		PresetItem
	} from '#lib/types.ts';

	type Tab = 'connections' | 'agent' | 'memory' | 'personas' | 'presets';
	let activeTab = $state<Tab>('connections');

	let connections = $state<ConnectionView[]>([]);
	let settings = $state<AppSettings | null>(null);
	let personas = $state<Persona[]>([]);
	let presets = $state<PresetItem[]>([]);

	let loading = $state(true);
	let bannerError = $state('');
	let bannerOk = $state('');

	// Connection form state
	let editingConnId = $state<number | null>(null);
	let originalBaseUrl = $state('');
	let connName = $state('');
	let connProvider = $state<ConnectionView['provider']>('openai_chat');
	let connBaseUrl = $state('');
	let connModel = $state('');
	let connApiKey = $state('');
	let connTemp = $state('');
	let connTopP = $state('');
	let connMaxTokens = $state('');
	let connDialect = $state<'' | 'deepseek'>('');
	let savingConn = $state(false);
	let testResults = $state<Record<number, ConnectionTestResult | 'testing'>>({});

	let urlChanged = $derived(
		editingConnId !== null && connBaseUrl.trim() !== originalBaseUrl.trim()
	);

	// Agent & Memory settings drafts
	let mainConnId = $state('');
	let bgConnId = $state('');
	let maxSteps = $state(6);
	let reviewEnabled = $state(false);
	let extractorEnabled = $state(false);
	let memoryMode = $state<'compaction' | 'every_reply'>('compaction');
	let rawWindowTokens = $state(30000);
	let compactionChunkTokens = $state(8000);
	let maxContextTokens = $state(120000);
	let renderDepth = $state(5);
	let savingSettings = $state(false);

	// Persona form state
	let editingPersonaId = $state<number | null>(null);
	let personaName = $state('');
	let personaDesc = $state('');
	let personaDefault = $state(false);
	let savingPersona = $state(false);

	// Preset inspection state
	let expandedPresetId = $state<number | null>(null);
	let presetEntries = $state<PresetEntry[]>([]);
	let loadingEntries = $state(false);
	let editingPresetEntryId = $state<number | null>(null);
	let presetEntryContent = $state('');
	let savingPresetEntry = $state(false);

	const providerLabels: Record<ConnectionView['provider'], string> = {
		openai_chat: 'OpenAI Chat Completions',
		openai_responses: 'OpenAI Responses',
		anthropic: 'Anthropic Messages',
		gemini: 'Google Gemini'
	};

	function flashOk(msg: string) {
		bannerError = '';
		bannerOk = msg;
	}

	function flashErr(msg: string) {
		bannerOk = '';
		bannerError = msg;
	}

	async function loadAll() {
		loading = true;
		bannerError = '';
		try {
			const [conns, st, ps, prs] = await Promise.all([
				api.listConnections(),
				api.getSettings(),
				api.listPersonas(),
				api.listPresets()
			]);
			connections = conns;
			applySettingsToDraft(st);
			personas = ps;
			presets = prs;
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '加载设置失败');
		} finally {
			loading = false;
		}
	}

	function applySettingsToDraft(st: AppSettings) {
		settings = st;
		mainConnId = st.main_connection_id ? String(st.main_connection_id) : '';
		bgConnId = st.background_connection_id ? String(st.background_connection_id) : '';
		maxSteps = st.agent_max_steps;
		reviewEnabled = st.review_enabled;
		extractorEnabled = st.state_extractor_enabled;
		memoryMode = st.memory_update_mode;
		rawWindowTokens = st.raw_window_tokens;
		compactionChunkTokens = st.compaction_chunk_tokens;
		maxContextTokens = st.max_context_tokens;
		renderDepth = st.render_depth ?? 5;
	}

	onMount(() => {
		void loadAll();
	});

	function resetConnForm() {
		editingConnId = null;
		originalBaseUrl = '';
		connName = '';
		connProvider = 'openai_chat';
		connBaseUrl = '';
		connModel = '';
		connApiKey = '';
		connTemp = '';
		connTopP = '';
		connMaxTokens = '';
		connDialect = '';
	}

	function editConn(c: ConnectionView) {
		editingConnId = c.id;
		originalBaseUrl = c.base_url;
		connName = c.name;
		connProvider = c.provider;
		connBaseUrl = c.base_url;
		connModel = c.model;
		connApiKey = '';
		connTemp = c.params?.temperature !== undefined ? String(c.params.temperature) : '';
		connTopP = c.params?.top_p !== undefined ? String(c.params.top_p) : '';
		connMaxTokens =
			c.params?.max_output_tokens !== undefined ? String(c.params.max_output_tokens) : '';
		connDialect = c.params?.dialect === 'deepseek' ? 'deepseek' : '';
	}

	function buildConnParams(): ConnectionParams | undefined {
		const params: ConnectionParams = {};
		if (connTemp.trim() !== '') params.temperature = Number(connTemp);
		if (connTopP.trim() !== '') params.top_p = Number(connTopP);
		if (connMaxTokens.trim() !== '') params.max_output_tokens = Number(connMaxTokens);
		if (connDialect) params.dialect = connDialect;
		return Object.keys(params).length > 0 ? params : undefined;
	}

	async function submitConnection(e: SubmitEvent) {
		e.preventDefault();
		if (urlChanged && !connApiKey.trim()) {
			flashErr('修改 Base URL 时必须重新填写 API Key');
			return;
		}
		savingConn = true;
		bannerError = '';
		bannerOk = '';
		try {
			const params = buildConnParams() ?? {};
			if (editingConnId === null) {
				const created = await api.createConnection({
					name: connName.trim(),
					provider: connProvider,
					base_url: connBaseUrl.trim(),
					api_key: connApiKey,
					model: connModel.trim(),
					params
				});
				connections = [...connections, created];
				flashOk(`连接「${created.name}」已创建`);
			} else {
				const updated = await api.patchConnection(editingConnId, {
					name: connName.trim(),
					provider: connProvider,
					base_url: connBaseUrl.trim(),
					api_key: connApiKey || undefined,
					model: connModel.trim(),
					params
				});
				connections = connections.map((c) => (c.id === updated.id ? updated : c));
				flashOk(`连接「${updated.name}」已更新`);
			}
			resetConnForm();
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '保存连接失败');
		} finally {
			savingConn = false;
		}
	}

	async function removeConnection(c: ConnectionView) {
		if (!confirm(`确定删除连接「${c.name}」吗？`)) return;
		try {
			await api.deleteConnection(c.id);
			connections = connections.filter((x) => x.id !== c.id);
			if (editingConnId === c.id) resetConnForm();
			const st = await api.getSettings();
			applySettingsToDraft(st);
			flashOk(`连接「${c.name}」已删除`);
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '删除连接失败');
		}
	}

	async function runConnTest(id: number) {
		testResults = { ...testResults, [id]: 'testing' };
		try {
			const res = await api.testConnection(id);
			testResults = { ...testResults, [id]: res };
		} catch (err) {
			testResults = {
				...testResults,
				[id]: {
					ok: false,
					latency_ms: 0,
					error: err instanceof ApiError ? err.message : '测试请求失败'
				}
			};
		}
	}

	async function saveAgentSettings(e: SubmitEvent) {
		e.preventDefault();
		savingSettings = true;
		try {
			const updated = await api.putSettings({
				main_connection_id: mainConnId ? Number(mainConnId) : null,
				background_connection_id: bgConnId ? Number(bgConnId) : null,
				agent_max_steps: Number(maxSteps),
				review_enabled: reviewEnabled,
				state_extractor_enabled: extractorEnabled,
				render_depth: Number(renderDepth)
			});
			applySettingsToDraft(updated);
			flashOk('模型与 Agent 设置已保存');
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '保存失败');
		} finally {
			savingSettings = false;
		}
	}

	async function saveMemorySettings(e: SubmitEvent) {
		e.preventDefault();
		savingSettings = true;
		try {
			const updated = await api.putSettings({
				memory_update_mode: memoryMode,
				raw_window_tokens: Number(rawWindowTokens),
				compaction_chunk_tokens: Number(compactionChunkTokens),
				max_context_tokens: Number(maxContextTokens)
			});
			applySettingsToDraft(updated);
			flashOk('记忆设置已保存');
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '保存失败');
		} finally {
			savingSettings = false;
		}
	}

	function resetPersonaForm() {
		editingPersonaId = null;
		personaName = '';
		personaDesc = '';
		personaDefault = false;
	}

	function editPersona(p: Persona) {
		editingPersonaId = p.id;
		personaName = p.name;
		personaDesc = p.description;
		personaDefault = p.is_default;
	}

	async function submitPersona(e: SubmitEvent) {
		e.preventDefault();
		savingPersona = true;
		try {
			if (editingPersonaId === null) {
				await api.createPersona({
					name: personaName.trim(),
					description: personaDesc,
					is_default: personaDefault
				});
				flashOk('人设已创建');
			} else {
				await api.patchPersona(editingPersonaId, {
					name: personaName.trim(),
					description: personaDesc,
					is_default: personaDefault
				});
				flashOk('人设已更新');
			}
			personas = await api.listPersonas();
			resetPersonaForm();
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '保存人设失败');
		} finally {
			savingPersona = false;
		}
	}

	async function setDefaultPersona(p: Persona) {
		try {
			await api.patchPersona(p.id, { is_default: true });
			personas = await api.listPersonas();
			flashOk(`已将「${p.name}」设为默认人设`);
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '设置默认人设失败');
		}
	}

	async function removePersona(p: Persona) {
		if (!confirm(`确定删除人设「${p.name}」吗？`)) return;
		try {
			await api.deletePersona(p.id);
			personas = personas.filter((x) => x.id !== p.id);
			if (editingPersonaId === p.id) resetPersonaForm();
			flashOk(`人设「${p.name}」已删除`);
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '删除人设失败');
		}
	}

	async function activatePreset(presetId: number) {
		try {
			const st = await api.putSettings({ active_preset_id: presetId });
			applySettingsToDraft(st);
			flashOk('已切换当前预设');
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '设置当前预设失败');
		}
	}

	async function removePreset(p: PresetItem) {
		if (!confirm(`确定删除预设「${p.name}」吗？`)) return;
		try {
			await api.deletePreset(p.id);
			presets = presets.filter((x) => x.id !== p.id);
			if (expandedPresetId === p.id) {
				expandedPresetId = null;
				presetEntries = [];
			}
			const st = await api.getSettings();
			applySettingsToDraft(st);
			flashOk(`预设「${p.name}」已删除`);
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '删除预设失败');
		}
	}

	async function toggleExpandPreset(presetId: number) {
		if (expandedPresetId === presetId) {
			expandedPresetId = null;
			presetEntries = [];
			editingPresetEntryId = null;
			return;
		}
		expandedPresetId = presetId;
		editingPresetEntryId = null;
		loadingEntries = true;
		try {
			presetEntries = await api.listPresetEntries(presetId);
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '加载预设条目失败');
		} finally {
			loadingEntries = false;
		}
	}

	async function togglePresetEntry(entry: PresetEntry) {
		try {
			const updated = await api.patchPresetEntry(entry.id, { enabled: !entry.enabled });
			presetEntries = presetEntries.map((x) => (x.id === entry.id ? updated : x));
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '更新预设条目失败');
		}
	}

	function openEditPresetEntry(entry: PresetEntry) {
		if (editingPresetEntryId === entry.id) {
			editingPresetEntryId = null;
			return;
		}
		editingPresetEntryId = entry.id;
		presetEntryContent = entry.content;
	}

	async function savePresetEntryContent(entryId: number) {
		savingPresetEntry = true;
		try {
			const updated = await api.patchPresetEntry(entryId, { content: presetEntryContent });
			presetEntries = presetEntries.map((x) => (x.id === entryId ? updated : x));
			editingPresetEntryId = null;
			flashOk('预设条目内容已保存');
		} catch (err) {
			flashErr(err instanceof ApiError ? err.message : '保存预设条目失败');
		} finally {
			savingPresetEntry = false;
		}
	}
</script>

<div class="page">
	<header class="page-head">
		<h1>设置</h1>
		<div class="tabs" role="tablist">
			{#each [
				{ id: 'connections', label: '连接' },
				{ id: 'agent', label: '模型与 Agent' },
				{ id: 'memory', label: '记忆' },
				{ id: 'personas', label: '人设' },
				{ id: 'presets', label: '预设' }
			] as t}
				<button
					type="button"
					role="tab"
					aria-selected={activeTab === t.id}
					class="tab-btn"
					class:active={activeTab === t.id}
					onclick={() => (activeTab = t.id as Tab)}
				>
					{t.label}
				</button>
			{/each}
		</div>
	</header>

	{#if bannerError}
		<div class="error-banner">{bannerError}</div>
	{/if}
	{#if bannerOk}
		<div class="ok-banner">{bannerOk}</div>
	{/if}

	{#if loading}
		<p class="muted">加载中…</p>
	{:else if activeTab === 'connections'}
		<div class="split">
			<section class="card">
				<h2>{editingConnId === null ? '新建连接' : '编辑连接'}</h2>
				<form class="form-stack" onsubmit={submitConnection}>
					<label>
						<span>名称</span>
						<input type="text" bind:value={connName} placeholder="例如：DeepSeek 主力" required />
					</label>
					<label>
						<span>接口类型</span>
						<select bind:value={connProvider}>
							<option value="openai_chat">OpenAI Chat Completions (openai_chat)</option>
							<option value="openai_responses">OpenAI Responses (openai_responses)</option>
							<option value="anthropic">Anthropic Messages (anthropic)</option>
							<option value="gemini">Google Gemini (gemini)</option>
						</select>
					</label>
					<label>
						<span>Base URL</span>
						<input type="url" bind:value={connBaseUrl} placeholder="可选，留空使用官方默认地址" />
					</label>
					<label>
						<span>模型</span>
						<input type="text" bind:value={connModel} placeholder="例如：deepseek-chat / gpt-4o" required />
					</label>
					<label>
						<span>
							API Key
							{#if editingConnId !== null}
								<em class="muted">（留空表示不修改）</em>
							{/if}
						</span>
						<input
							type="password"
							bind:value={connApiKey}
							required={urlChanged}
							placeholder={editingConnId === null
								? '输入 API Key'
								: urlChanged
									? 'Base URL 已更改，必须重新填写 Key'
									: '留空保持原有 Key'}
						/>
						{#if urlChanged}
							<small class="warn-text">安全提示：修改 Base URL 时必须重新填写 API Key。</small>
						{/if}
					</label>

					<div class="grid-2">
						<label>
							<span>temperature</span>
							<input type="number" step="0.01" min="0" max="2" bind:value={connTemp} placeholder="默认" />
						</label>
						<label>
							<span>top_p</span>
							<input type="number" step="0.01" min="0.01" max="1" bind:value={connTopP} placeholder="默认" />
						</label>
						<label>
							<span>max_output_tokens</span>
							<input type="number" min="1" bind:value={connMaxTokens} placeholder="默认" />
						</label>
						<label>
							<span>dialect</span>
							<select bind:value={connDialect}>
								<option value="">无</option>
								<option value="deepseek">deepseek</option>
							</select>
						</label>
					</div>

					<div class="row-actions">
						<button type="submit" class="primary" disabled={savingConn}>
							{savingConn ? '保存中…' : editingConnId === null ? '创建连接' : '保存修改'}
						</button>
						{#if editingConnId !== null}
							<button type="button" onclick={resetConnForm}>取消编辑</button>
						{/if}
					</div>
				</form>
			</section>

			<section class="card">
				<h2>已配置连接 ({connections.length})</h2>
				{#if connections.length === 0}
					<p class="muted">暂无连接，请先在左侧添加一个连接。</p>
				{:else}
					<div class="item-list">
						{#each connections as c (c.id)}
							{@const tr = testResults[c.id]}
							<div class="list-item">
								<div class="item-head">
									<div>
										<strong>{c.name}</strong>
										<span class="badge">{providerLabels[c.provider]}</span>
										<span class="badge {c.has_key ? 'ok' : 'warn'}">
											Key: {c.has_key ? '已设置' : '未设置'}
										</span>
									</div>
									<div class="row-actions">
										<button
											type="button"
											disabled={tr === 'testing'}
											onclick={() => runConnTest(c.id)}
										>
											{tr === 'testing' ? '测试中…' : '测试连接'}
										</button>
										<button type="button" onclick={() => editConn(c)}>编辑</button>
										<button type="button" class="danger" onclick={() => removeConnection(c)}>
											删除
										</button>
									</div>
								</div>
								<div class="muted item-sub">
									模型：{c.model} · 地址：{c.base_url || '默认官方'}
									{#if c.params?.dialect}
										· 方言：{c.params.dialect}
									{/if}
								</div>
								{#if tr && tr !== 'testing'}
									<div class="test-res {tr.ok ? 'ok' : 'err'}">
										{#if tr.ok}
											测试成功（延迟 {tr.latency_ms} ms）
										{:else}
											测试失败（{tr.latency_ms} ms）：{tr.error}
										{/if}
									</div>
								{/if}
							</div>
						{/each}
					</div>
				{/if}
			</section>
		</div>
	{:else if activeTab === 'agent'}
		<section class="card narrow">
			<h2>模型与 Agent</h2>
			<form class="form-stack" onsubmit={saveAgentSettings}>
				<label>
					<span>主连接</span>
					<select bind:value={mainConnId}>
						<option value="">未设置</option>
						{#each connections as c}
							<option value={String(c.id)}>{c.name} ({c.model})</option>
						{/each}
					</select>
				</label>
				<label>
					<span>后台连接（记忆整理与状态提取）</span>
					<select bind:value={bgConnId}>
						<option value="">跟随主连接</option>
						{#each connections as c}
							<option value={String(c.id)}>{c.name} ({c.model})</option>
						{/each}
					</select>
				</label>
				<label>
					<span>Agent 最大工具步数 (1–50)</span>
					<input type="number" min="1" max="50" bind:value={maxSteps} />
				</label>
				<label>
					<span>前端卡渲染楼层深度 (1–9999)</span>
					<input type="number" min="1" max="9999" bind:value={renderDepth} />
					<small class="muted">仅自动渲染最近 N 层楼的 HTML/iframe 代码块，更早楼层折叠显示。</small>
				</label>
				<label class="check-row">
					<input type="checkbox" bind:checked={reviewEnabled} />
					<span>开启草稿审稿（生成正文后执行一次审稿核对）</span>
				</label>
				<label class="check-row">
					<input type="checkbox" bind:checked={extractorEnabled} />
					<span>开启后台状态兜底提取（主 Agent 未主动调用 state_patch 时由后台补充）</span>
				</label>
				<div>
					<button type="submit" class="primary" disabled={savingSettings}>
						{savingSettings ? '保存中…' : '保存设置'}
					</button>
				</div>
			</form>
		</section>
	{:else if activeTab === 'memory'}
		<section class="card narrow">
			<h2>记忆与上下文</h2>
			<form class="form-stack" onsubmit={saveMemorySettings}>
				<label>
					<span>记忆更新方式</span>
					<select bind:value={memoryMode}>
						<option value="compaction">压缩时更新（仅当原文窗口超限触发压缩时整理记忆）</option>
						<option value="every_reply">每次回复后更新（每回合后台生成待合并记忆，压缩时直接提升）</option>
					</select>
					<small class="muted">决定后台整理结构化记忆与摘要的时机。</small>
				</label>
				<label>
					<span>原文窗口大小（token）</span>
					<input type="number" min="1000" max="500000" step="500" bind:value={rawWindowTokens} />
					<small class="muted">保留在上下文中不进行压缩的最近对话原文 token 上限。</small>
				</label>
				<label>
					<span>分段大小（token）</span>
					<input type="number" min="500" max="200000" step="500" bind:value={compactionChunkTokens} />
					<small class="muted">原文窗口超出「窗口 + 分段」时，从最旧一端取出约该长度的完整回合进行压缩。</small>
				</label>
				<label>
					<span>上下文上限（token）</span>
					<input type="number" min="2000" max="2000000" step="1000" bind:value={maxContextTokens} />
					<small class="muted">单次请求总上下文预算，超过时在请求内临时裁掉最旧原文回合（不改数据库）。</small>
				</label>
				<div>
					<button type="submit" class="primary" disabled={savingSettings}>
						{savingSettings ? '保存中…' : '保存设置'}
					</button>
				</div>
			</form>
		</section>
	{:else if activeTab === 'personas'}
		<div class="split">
			<section class="card">
				<h2>{editingPersonaId === null ? '新建人设' : '编辑人设'}</h2>
				<form class="form-stack" onsubmit={submitPersona}>
					<label>
						<span>名称</span>
						<input type="text" bind:value={personaName} placeholder="例如：旅人" required />
					</label>
					<label>
						<span>人设描述</span>
						<textarea rows="5" bind:value={personaDesc} placeholder="介绍你的角色设定…"></textarea>
					</label>
					<label class="check-row">
						<input type="checkbox" bind:checked={personaDefault} />
						<span>设为默认人设</span>
					</label>
					<div class="row-actions">
						<button type="submit" class="primary" disabled={savingPersona}>
							{savingPersona ? '保存中…' : editingPersonaId === null ? '创建人设' : '保存修改'}
						</button>
						{#if editingPersonaId !== null}
							<button type="button" onclick={resetPersonaForm}>取消</button>
						{/if}
					</div>
				</form>
			</section>

			<section class="card">
				<h2>人设列表 ({personas.length})</h2>
				{#if personas.length === 0}
					<p class="muted">暂无人设，创建聊天的默认用户名为 User。</p>
				{:else}
					<div class="item-list">
						{#each personas as p (p.id)}
							<div class="list-item">
								<div class="item-head">
									<div>
										<strong>{p.name}</strong>
										{#if p.is_default}
											<span class="badge ok">默认</span>
										{/if}
									</div>
									<div class="row-actions">
										{#if !p.is_default}
											<button type="button" onclick={() => setDefaultPersona(p)}>设为默认</button>
										{/if}
										<button type="button" onclick={() => editPersona(p)}>编辑</button>
										<button type="button" class="danger" onclick={() => removePersona(p)}>删除</button>
									</div>
								</div>
								{#if p.description}
									<p class="muted item-desc">{p.description}</p>
								{/if}
							</div>
						{/each}
					</div>
				{/if}
			</section>
		</div>
	{:else if activeTab === 'presets'}
		<section class="card">
			<h2>预设列表 ({presets.length})</h2>
			{#if presets.length === 0}
				<p class="muted">暂无预设，请先在「角色」页面导入 SillyTavern 预设 JSON。</p>
			{:else}
				<div class="item-list">
					{#each presets as p (p.id)}
						{@const isActive = settings?.active_preset_id === p.id}
						<div class="list-item">
							<div class="item-head">
								<div>
									<strong>{p.name}</strong>
									{#if isActive}
										<span class="badge accent">当前预设</span>
									{/if}
								</div>
								<div class="row-actions">
									<button
										type="button"
										disabled={isActive}
										onclick={() => activatePreset(p.id)}
									>
										{isActive ? '已启用' : '设为当前预设'}
									</button>
									<button type="button" onclick={() => toggleExpandPreset(p.id)}>
										{expandedPresetId === p.id ? '收起条目' : '查看/编辑条目'}
									</button>
									<button type="button" class="danger" onclick={() => removePreset(p)}>删除</button>
								</div>
							</div>

							{#if expandedPresetId === p.id}
								<div class="preset-entries">
									{#if loadingEntries}
										<p class="muted">加载条目中…</p>
									{:else}
										{#each presetEntries as entry (entry.id)}
											{#if entry.marker && entry.identifier === 'chatHistory'}
												<div class="chat-history-divider">
													<span>对话历史分隔线 (chatHistory)</span>
												</div>
											{:else if entry.marker}
												<div class="marker-row">
													<span class="muted">〔{entry.name || entry.identifier}〕</span>
													<label class="check-row small-check">
														<input
															type="checkbox"
															checked={entry.enabled}
															onchange={() => togglePresetEntry(entry)}
														/>
														<span class="muted">{entry.enabled ? '启用' : '禁用'}</span>
													</label>
												</div>
											{:else}
												<div class="preset-entry">
													<div class="item-head">
														<div class="entry-title-group">
															<input
																type="checkbox"
																checked={entry.enabled}
																onchange={() => togglePresetEntry(entry)}
															/>
															<strong>{entry.name || entry.identifier}</strong>
															<span class="badge">{entry.zone}</span>
															{#if entry.has_ejs}
																<span class="badge accent">EJS</span>
															{/if}
														</div>
														<button type="button" onclick={() => openEditPresetEntry(entry)}>
															{editingPresetEntryId === entry.id ? '收起' : '编辑内容'}
														</button>
													</div>
													{#if editingPresetEntryId === entry.id}
														<div class="entry-editor">
															<textarea rows="6" bind:value={presetEntryContent}></textarea>
															<div class="row-actions">
																<button
																	type="button"
																	class="primary"
																	disabled={savingPresetEntry}
																	onclick={() => savePresetEntryContent(entry.id)}
																>
																	{savingPresetEntry ? '保存中…' : '保存'}
																</button>
																<button type="button" onclick={() => (editingPresetEntryId = null)}>
																	取消
																</button>
															</div>
														</div>
													{/if}
												</div>
											{/if}
										{/each}
									{/if}
								</div>
							{/if}
						</div>
					{/each}
				</div>
			{/if}
		</section>
	{/if}
</div>

<style>
	.page {
		max-width: 1100px;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	.page-head h1 {
		margin: 0 0 12px;
		font-size: 22px;
	}
	.tabs {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		border-bottom: 1px solid var(--border);
		padding-bottom: 10px;
	}
	.tab-btn {
		background: transparent;
		border-color: transparent;
		color: var(--text-muted);
	}
	.tab-btn.active {
		background: var(--accent-soft);
		color: var(--accent-hover);
		border-color: rgba(124, 110, 246, 0.35);
	}
	.split {
		display: grid;
		grid-template-columns: minmax(280px, 1fr) minmax(320px, 1.3fr);
		gap: 16px;
		align-items: start;
	}
	@media (max-width: 860px) {
		.split {
			grid-template-columns: 1fr;
		}
	}
	.narrow {
		max-width: 640px;
	}
	h2 {
		margin: 0 0 12px;
		font-size: 16px;
	}
	.form-stack {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.form-stack label {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.form-stack label > span {
		font-size: 13px;
		color: var(--text-muted);
	}
	.form-stack label.check-row {
		flex-direction: row;
		align-items: center;
		gap: 8px;
		cursor: pointer;
	}
	.form-stack label.check-row span {
		color: var(--text);
		font-size: 14px;
	}
	.check-row input[type='checkbox'] {
		width: auto;
	}
	.grid-2 {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 10px;
	}
	.row-actions {
		display: flex;
		flex-wrap: wrap;
		gap: 6px;
		align-items: center;
	}
	.item-list {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.list-item {
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: 10px 12px;
	}
	.item-head {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
	}
	.item-sub {
		font-size: 12px;
		margin-top: 6px;
		word-break: break-all;
	}
	.item-desc {
		margin: 6px 0 0;
		font-size: 13px;
		white-space: pre-wrap;
	}
	.warn-text {
		color: var(--warn);
		font-size: 12px;
	}
	.test-res {
		margin-top: 8px;
		padding: 6px 8px;
		border-radius: 4px;
		font-size: 12px;
	}
	.test-res.ok {
		background: var(--ok-soft);
		color: #8ee5bc;
	}
	.test-res.err {
		background: var(--danger-soft);
		color: #f8a7b2;
	}
	.preset-entries {
		margin-top: 12px;
		padding-top: 10px;
		border-top: 1px solid var(--border);
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.chat-history-divider {
		display: flex;
		align-items: center;
		gap: 10px;
		margin: 6px 0;
		color: var(--accent-hover);
		font-size: 12px;
	}
	.chat-history-divider::before,
	.chat-history-divider::after {
		content: '';
		flex: 1;
		height: 1px;
		background: var(--border);
	}
	.marker-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: 5px 10px;
		background: rgba(255, 255, 255, 0.02);
		border-radius: 4px;
		font-size: 13px;
	}
	.small-check {
		display: inline-flex;
		align-items: center;
		gap: 4px;
	}
	.preset-entry {
		padding: 8px 10px;
		background: var(--surface);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
	}
	.entry-title-group {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.entry-title-group input[type='checkbox'] {
		width: auto;
	}
	.entry-editor {
		margin-top: 8px;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
</style>
