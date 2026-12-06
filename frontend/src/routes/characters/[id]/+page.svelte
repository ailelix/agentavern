<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api, ApiError } from '#lib/api.ts';
	import { extractAndSaveZodSchema } from '#lib/zodExtract.ts';
	import type {
		CardScriptSummary,
		CharacterDetail,
		ChatListItem,
		LoreEntry,
		Persona,
		RegexScript
	} from '#lib/types.ts';

	let charId = $derived(Number(page.params.id));

	let char = $state<CharacterDetail | null>(null);
	let chats = $state<ChatListItem[]>([]);
	let personas = $state<Persona[]>([]);
	let loreEntries = $state<LoreEntry[]>([]);
	let regexScripts = $state<RegexScript[]>([]);

	let loading = $state(true);
	let error = $state('');

	let selectedGreeting = $state(0);
	let selectedPersonaId = $state<string>('');
	let creatingChat = $state(false);

	let confirmingDeleteChar = $state(false);
	let editingEntryId = $state<number | null>(null);
	let editTitle = $state('');
	let editContent = $state('');
	let editKeys = $state('');
	let savingEntry = $state(false);
	let zodParsing = $state(false);
	let zodNotice = $state('');

	let greetingOptions = $derived.by(() => {
		if (!char) return [];
		const list = [{ index: 0, label: '主开场白', text: char.first_mes }];
		char.alt_greetings.forEach((g, idx) => {
			list.push({ index: idx + 1, label: `额外开场白 #${idx + 1}`, text: g });
		});
		return list;
	});

	let mvuGroups = $derived.by(() => {
		const initvar = loreEntries.filter((e) => e.mvu_role === 'initvar');
		const rule = loreEntries.filter((e) => e.mvu_role === 'rule');
		const output_format = loreEntries.filter((e) => e.mvu_role === 'output_format');
		return { initvar, rule, output_format };
	});

	async function loadAll() {
		if (!charId || Number.isNaN(charId)) return;
		loading = true;
		error = '';
		try {
			const [ch, chatList, personaList, rxList] = await Promise.all([
				api.getCharacter(charId),
				api.listCharacterChats(charId),
				api.listPersonas(),
				api.listRegex('character', charId)
			]);
			char = ch;
			chats = chatList;
			personas = personaList;
			regexScripts = rxList;
			const defPersona = personaList.find((p) => p.is_default);
			if (defPersona) {
				selectedPersonaId = String(defPersona.id);
			}
			if (ch.lorebook_id) {
				loreEntries = await api.listLoreEntries(ch.lorebook_id);
			} else {
				loreEntries = [];
			}
		} catch (err) {
			error = err instanceof ApiError ? err.message : '加载角色详情失败';
		} finally {
			loading = false;
		}
	}

	onMount(() => {
		void loadAll();
	});

	function preview60(text: string): string {
		const flat = text.replace(/\s+/g, ' ').trim();
		return flat.length > 60 ? flat.slice(0, 60) + '…' : flat || '（空）';
	}

	async function startNewChat() {
		if (!char) return;
		creatingChat = true;
		try {
			const personaId = selectedPersonaId ? Number(selectedPersonaId) : null;
			const created = await api.createCharacterChat(char.id, {
				persona_id: personaId,
				greeting: selectedGreeting
			});
			void goto(`/chat/${created.id}`);
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '新建聊天失败');
		} finally {
			creatingChat = false;
		}
	}

	async function removeChat(chatId: number) {
		if (!confirm('确定要删除这个聊天及其全部消息吗？')) return;
		try {
			await api.deleteChat(chatId);
			chats = chats.filter((c) => c.id !== chatId);
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '删除聊天失败');
		}
	}

	async function removeCharacter() {
		if (!char) return;
		try {
			await api.deleteCharacter(char.id);
			void goto('/');
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '删除角色失败');
		}
	}

	async function patchLore(id: number, patch: Parameters<typeof api.patchLoreEntry>[1]) {
		try {
			const updated = await api.patchLoreEntry(id, patch);
			loreEntries = loreEntries.map((e) => (e.id === id ? updated : e));
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '更新世界书条目失败');
		}
	}

	function openEditLore(entry: LoreEntry) {
		if (editingEntryId === entry.id) {
			editingEntryId = null;
			return;
		}
		editingEntryId = entry.id;
		editTitle = entry.title;
		editContent = entry.content;
		editKeys = entry.keys.join(', ');
	}

	async function saveEditLore(entryId: number) {
		savingEntry = true;
		try {
			const keys = editKeys
				.split(',')
				.map((s) => s.trim())
				.filter(Boolean);
			const updated = await api.patchLoreEntry(entryId, {
				title: editTitle,
				content: editContent,
				keys
			});
			loreEntries = loreEntries.map((e) => (e.id === entryId ? updated : e));
			editingEntryId = null;
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '保存世界书条目失败');
		} finally {
			savingEntry = false;
		}
	}

	async function toggleRegex(r: RegexScript) {
		try {
			const updated = await api.patchRegex(r.id, !r.disabled);
			regexScripts = regexScripts.map((x) => (x.id === r.id ? updated : x));
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '更新正则失败');
		}
	}

	async function toggleCardScript(sc: CardScriptSummary) {
		if (!char) return;
		try {
			const updated = await api.patchCardScript(sc.id, !sc.enabled);
			char = {
				...char,
				card_scripts: char.card_scripts.map((x) => (x.id === sc.id ? updated : x))
			};
		} catch (err) {
			alert(err instanceof ApiError ? err.message : '更新脚本开关失败');
		}
	}

	async function reparseZodSchema() {
		if (!char || zodParsing) return;
		zodParsing = true;
		zodNotice = '';
		try {
			const res = await extractAndSaveZodSchema(char.id);
			if (res.ok) {
				zodNotice = `已更新状态模板（${res.fieldCount ?? 0} 字段 / ${res.tupleCount ?? 0} 元组）`;
				await loadAll();
			} else {
				zodNotice = `解析失败：${res.error || '未知错误'}`;
			}
		} catch (err) {
			zodNotice = `解析失败：${err instanceof Error ? err.message : String(err)}`;
		} finally {
			zodParsing = false;
		}
	}
</script>

<div class="page">
	<div class="crumb">
		<a href="/">← 返回角色列表</a>
	</div>

	{#if error}
		<div class="error-banner">{error}</div>
	{:else if loading}
		<p class="muted">加载中…</p>
	{:else if char}
		<section class="card hero">
			<div class="hero-left">
				{#if char.avatar}
					<img class="hero-avatar" src={char.avatar} alt={char.name} />
				{:else}
					<div class="hero-avatar placeholder">{char.name.slice(0, 1).toUpperCase()}</div>
				{/if}
				<div>
					<div class="title-row">
						<h1>{char.name}</h1>
						{#if char.report.mvu}
							<span class="badge accent">MVU</span>
						{/if}
						<span class="badge">{char.source_format || 'unknown'}</span>
					</div>
					{#if char.tags.length > 0}
						<div class="tags">
							{#each char.tags as tag}
								<span class="badge">{tag}</span>
							{/each}
						</div>
					{/if}
				</div>
			</div>

			<div class="hero-actions">
				{#if !confirmingDeleteChar}
					<button type="button" class="danger" onclick={() => (confirmingDeleteChar = true)}>
						删除角色
					</button>
				{:else}
					<span class="muted">确认删除此角色及所有聊天？</span>
					<button type="button" class="danger" onclick={removeCharacter}>确认删除</button>
					<button type="button" onclick={() => (confirmingDeleteChar = false)}>取消</button>
				{/if}
			</div>
		</section>

		<div class="two-col">
			<section class="card">
				<h2>新建聊天</h2>
				<div class="form-stack">
					<label>
						<span>选择开场白</span>
						<select bind:value={selectedGreeting}>
							{#each greetingOptions as g}
								<option value={g.index}>{g.label}：{preview60(g.text)}</option>
							{/each}
						</select>
					</label>
					<label>
						<span>选择人设</span>
						<select bind:value={selectedPersonaId}>
							<option value="">默认 / 无</option>
							{#each personas as p}
								<option value={String(p.id)}>
									{p.name}{p.is_default ? '（默认）' : ''}
								</option>
							{/each}
						</select>
					</label>
					<button type="button" class="primary" disabled={creatingChat} onclick={startNewChat}>
						{creatingChat ? '创建中…' : '开始新聊天'}
					</button>
				</div>
			</section>

			<section class="card">
				<h2>已有聊天 ({chats.length})</h2>
				{#if chats.length === 0}
					<p class="muted">暂无聊天记录，从左侧创建一个新聊天。</p>
				{:else}
					<div class="chat-list">
						{#each chats as c (c.id)}
							<div class="chat-row">
								<a href={`/chat/${c.id}`} class="chat-link">
									<strong>{c.title}</strong>
									<span class="muted">{c.floor_count} 楼</span>
								</a>
								<button type="button" class="ghost danger-text" onclick={() => removeChat(c.id)}>
									删除
								</button>
							</div>
						{/each}
					</div>
				{/if}
			</section>
		</div>

		{#if char.state_template}
			<section class="card">
				<h2>状态模板摘要</h2>
				<div class="stats-row">
					<span class="badge accent">字段数：{char.state_template.field_count}</span>
					<span class="badge">元组字段数：{char.state_template.tuple_count}</span>
				</div>
				{#if char.state_template.zod_warnings?.length}
					<div class="warn-list">
						{#each char.state_template.zod_warnings as w}
							<div class="badge warn">{w}</div>
						{/each}
					</div>
				{/if}
			</section>
		{/if}

		{#if char.report.mvu}
			<section class="card">
				<h2>MVU 预览</h2>
				<p class="muted">以下世界书条目在导入时被自动识别为 MVU 相关配置，你可以改为普通世界书条目或重新禁用。</p>

				{#each [
					{ key: 'initvar', label: '初始值（initvar）', items: mvuGroups.initvar },
					{ key: 'rule', label: '规则（rule）', items: mvuGroups.rule },
					{ key: 'output_format', label: '输出格式（output_format）', items: mvuGroups.output_format }
				] as grp}
					<div class="mvu-group">
						<h3>{grp.label} ({grp.items.length})</h3>
						{#if grp.items.length === 0}
							<p class="muted">无</p>
						{:else}
							<div class="mvu-list">
								{#each grp.items as entry (entry.id)}
									<div class="mvu-item">
										<div class="mvu-item-info">
											<strong>{entry.title || `条目 #${entry.id}`}</strong>
											<span class="badge">{entry.enabled ? '已启用' : '已禁用'}</span>
										</div>
										<div class="mvu-item-actions">
											<button
												type="button"
												onclick={() => patchLore(entry.id, { mvu_role: '', enabled: true })}
											>
												改为普通条目
											</button>
											<button
												type="button"
												onclick={() => patchLore(entry.id, { enabled: !entry.enabled })}
											>
												{entry.enabled ? '重新禁用' : '启用'}
											</button>
										</div>
									</div>
								{/each}
							</div>
						{/if}
					</div>
				{/each}
			</section>
		{/if}

		<section class="card">
			<h2>基本信息（只读）</h2>
			<div class="details-stack">
				{#each [
					{ title: '描述', val: char.description },
					{ title: '性格', val: char.personality },
					{ title: '场景', val: char.scenario },
					{ title: '主开场白', val: char.first_mes },
					{ title: '额外开场白', val: char.alt_greetings.join('\n\n---\n\n') },
					{ title: '对话示例', val: char.mes_example },
					{ title: '系统提示', val: char.system_prompt },
					{ title: '历史后指令', val: char.post_history_instructions },
					{ title: '创作者备注', val: char.creator_notes }
				] as sec}
					{#if sec.val}
						<details>
							<summary>{sec.title}</summary>
							<pre class="readonly-pre">{sec.val}</pre>
						</details>
					{/if}
				{/each}
			</div>
		</section>

		{#if loreEntries.length > 0}
			<section class="card">
				<h2>世界书条目 ({loreEntries.length})</h2>
				<div class="table-wrap">
					<table>
						<thead>
							<tr>
								<th>标题</th>
								<th>区域 (zone)</th>
								<th>常驻</th>
								<th>启用</th>
								<th>MVU 角色</th>
								<th>操作</th>
							</tr>
						</thead>
						<tbody>
							{#each loreEntries as entry (entry.id)}
								<tr>
									<td>{entry.title || `条目 #${entry.id}`}</td>
									<td>
										<select
											value={entry.zone}
											onchange={(e) =>
												patchLore(entry.id, {
													zone: (e.currentTarget as HTMLSelectElement).value as LoreEntry['zone']
												})}
										>
											<option value="prefix">prefix</option>
											<option value="tail">tail</option>
											<option value="search">search</option>
										</select>
									</td>
									<td>
										<input
											type="checkbox"
											checked={entry.constant}
											onchange={(e) =>
												patchLore(entry.id, {
													constant: (e.currentTarget as HTMLInputElement).checked
												})}
										/>
									</td>
									<td>
										<input
											type="checkbox"
											checked={entry.enabled}
											onchange={(e) =>
												patchLore(entry.id, {
													enabled: (e.currentTarget as HTMLInputElement).checked
												})}
										/>
									</td>
									<td>
										{#if entry.mvu_role}
											<span class="badge accent">{entry.mvu_role}</span>
										{:else}
											<span class="muted">-</span>
										{/if}
									</td>
									<td>
										<button type="button" onclick={() => openEditLore(entry)}>
											{editingEntryId === entry.id ? '收起' : '编辑正文'}
										</button>
									</td>
								</tr>
								{#if editingEntryId === entry.id}
									<tr>
										<td colspan="6" class="edit-cell">
											<div class="form-stack">
												<label>
													<span>标题</span>
													<input type="text" bind:value={editTitle} />
												</label>
												<label>
													<span>关键词（逗号分隔）</span>
													<input type="text" bind:value={editKeys} />
												</label>
												<label>
													<span>正文</span>
													<textarea rows="6" bind:value={editContent}></textarea>
												</label>
												<div class="row-actions">
													<button
														type="button"
														class="primary"
														disabled={savingEntry}
														onclick={() => saveEditLore(entry.id)}
													>
														{savingEntry ? '保存中…' : '保存'}
													</button>
													<button type="button" onclick={() => (editingEntryId = null)}>取消</button>
												</div>
											</div>
										</td>
									</tr>
								{/if}
							{/each}
						</tbody>
					</table>
				</div>
			</section>
		{/if}

		{#if regexScripts.length > 0}
			<section class="card">
				<h2>角色正则脚本 ({regexScripts.length})</h2>
				<div class="regex-list">
					{#each regexScripts as r (r.id)}
						<div class="regex-row">
							<div>
								<strong>{r.name || `正则 #${r.id}`}</strong>
								<div class="muted regex-sub">
									<code>{r.find_regex}</code>
									{#if r.display_only}<span class="badge">仅显示</span>{/if}
									{#if r.prompt_only}<span class="badge">仅提示词</span>{/if}
								</div>
							</div>
							<label class="toggle">
								<input
									type="checkbox"
									checked={!r.disabled}
									onchange={() => toggleRegex(r)}
								/>
								<span>{r.disabled ? '已禁用' : '已启用'}</span>
							</label>
						</div>
					{/each}
				</div>
			</section>
		{/if}

		{#if char.card_scripts.length > 0}
			<section class="card">
				<div class="section-head">
					<h2>前端卡脚本 ({char.card_scripts.length})</h2>
					{#if char.card_scripts.some((s) => s.is_mvu_zod)}
						<div class="row-actions">
							<button
								type="button"
								class="secondary small"
								disabled={zodParsing}
								onclick={reparseZodSchema}
							>
								{zodParsing ? '解析中…' : '重新解析 zod schema'}
							</button>
						</div>
					{/if}
				</div>
				{#if zodNotice}
					<div class="security-note">{zodNotice}</div>
				{/if}
				<div class="security-note muted">
					提示：卡片脚本与同源界面块在浏览器中运行。仅在信任角色卡来源时保持脚本启用；MVU 包脚本由后端状态引擎接管。
				</div>
				<div class="regex-list">
					{#each char.card_scripts as sc (sc.id)}
						<div class="regex-row">
							<span>{sc.name || `脚本 #${sc.id}`}</span>
							<div class="row-actions">
								{#if sc.is_mvu_bundle}<span class="badge accent">MVU 包</span>{/if}
								{#if sc.is_mvu_zod}<span class="badge warn">Zod</span>{/if}
								<label class="toggle">
									<input
										type="checkbox"
										checked={sc.enabled}
										onchange={() => toggleCardScript(sc)}
									/>
									<span>在聊天中运行</span>
								</label>
							</div>
						</div>
					{/each}
				</div>
			</section>
		{/if}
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
	.crumb {
		font-size: 13px;
	}
	.hero {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 14px;
	}
	.hero-left {
		display: flex;
		align-items: center;
		gap: 14px;
	}
	.hero-avatar {
		width: 72px;
		height: 72px;
		border-radius: var(--radius);
		object-fit: cover;
		background: var(--surface-2);
	}
	.hero-avatar.placeholder {
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 28px;
		font-weight: 700;
		color: var(--text-muted);
	}
	.title-row {
		display: flex;
		align-items: center;
		gap: 8px;
		flex-wrap: wrap;
	}
	h1 {
		margin: 0;
		font-size: 22px;
	}
	h2 {
		margin: 0 0 12px;
		font-size: 16px;
	}
	h3 {
		margin: 10px 0 6px;
		font-size: 14px;
	}
	.tags {
		display: flex;
		flex-wrap: wrap;
		gap: 4px;
		margin-top: 6px;
	}
	.hero-actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.two-col {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(300px, 1fr));
		gap: 16px;
	}
	.form-stack {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	.form-stack label {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.form-stack label span {
		font-size: 13px;
		color: var(--text-muted);
	}
	.chat-list {
		display: flex;
		flex-direction: column;
		gap: 6px;
	}
	.chat-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 6px 10px;
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
	}
	.chat-link {
		display: flex;
		align-items: center;
		gap: 10px;
		flex: 1;
		min-width: 0;
	}
	.danger-text {
		color: var(--danger);
	}
	.stats-row,
	.warn-list,
	.row-actions {
		display: flex;
		flex-wrap: wrap;
		gap: 8px;
		align-items: center;
	}
	.warn-list {
		margin-top: 8px;
	}
	.mvu-list,
	.regex-list,
	.details-stack {
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	.mvu-item,
	.regex-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		padding: 8px 10px;
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
	}
	.mvu-item-info,
	.mvu-item-actions {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	.readonly-pre {
		white-space: pre-wrap;
		word-break: break-word;
		margin: 8px 0 0;
		padding: 10px;
		background: var(--bg);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		font-family: inherit;
		font-size: 13px;
		max-height: 260px;
		overflow-y: auto;
	}
	.table-wrap {
		overflow-x: auto;
	}
	table {
		width: 100%;
		border-collapse: collapse;
	}
	th,
	td {
		text-align: left;
		padding: 8px;
		border-bottom: 1px solid var(--border);
		vertical-align: middle;
	}
	th {
		color: var(--text-muted);
		font-weight: 500;
		font-size: 13px;
	}
	td select {
		width: auto;
		padding: 4px 8px;
	}
	.edit-cell {
		background: var(--bg);
		padding: 12px;
	}
	.regex-sub {
		font-size: 12px;
		display: flex;
		gap: 6px;
		align-items: center;
		margin-top: 2px;
	}
	.toggle {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		cursor: pointer;
	}
	.security-note {
		font-size: 13px;
		padding: 8px 10px;
		border: 1px solid var(--border);
		border-radius: 6px;
		margin-bottom: 10px;
	}
</style>
