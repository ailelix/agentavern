import type { Provider, ProviderConfig, ProviderSource } from './types.ts';

export type ProviderSourceGroup = 'custom' | 'named';

export interface ProviderSourceMeta {
	id: ProviderSource;
	group: ProviderSourceGroup;
	label: string;
	defaultBaseUrl?: string;
	officialHost?: string;
}

export const PROVIDER_SOURCES: readonly ProviderSourceMeta[] = [
	{
		id: 'custom_openai_chat',
		group: 'custom',
		label: 'Custom (OpenAI Completions)',
		defaultBaseUrl: 'https://api.openai.com/v1'
	},
	{
		id: 'custom_openai_responses',
		group: 'custom',
		label: 'Custom (OpenAI Responses)',
		defaultBaseUrl: 'https://api.openai.com/v1'
	},
	{
		id: 'custom_anthropic',
		group: 'custom',
		label: 'Custom (Anthropic Messages)',
		defaultBaseUrl: 'https://api.anthropic.com'
	},
	{
		id: 'custom_gemini',
		group: 'custom',
		label: 'Custom (Gemini)',
		defaultBaseUrl: 'https://generativelanguage.googleapis.com'
	},
	{ id: 'bedrock', group: 'named', label: 'AWS Bedrock' },
	{ id: 'azure', group: 'named', label: 'Azure' },
	{ id: 'vertex', group: 'named', label: 'Vertex AI' },
	{ id: 'mistral', group: 'named', label: 'Mistral', officialHost: 'api.mistral.ai' },
	{ id: 'xai', group: 'named', label: 'xAI', officialHost: 'api.x.ai' },
	{ id: 'deepseek', group: 'named', label: 'DeepSeek', officialHost: 'api.deepseek.com' },
	{ id: 'minimax', group: 'named', label: 'MiniMax' },
	{ id: 'cohere', group: 'named', label: 'Cohere', officialHost: 'api.cohere.com' },
	{ id: 'groq', group: 'named', label: 'Groq', officialHost: 'api.groq.com' },
	{ id: 'perplexity', group: 'named', label: 'Perplexity', officialHost: 'api.perplexity.ai' },
	{ id: 'openrouter', group: 'named', label: 'OpenRouter', officialHost: 'openrouter.ai' },
	{ id: 'cloudflare', group: 'named', label: 'Cloudflare Workers AI' }
];

export const CUSTOM_PROVIDER_SOURCES = PROVIDER_SOURCES.filter((s) => s.group === 'custom');
export const NAMED_PROVIDER_SOURCES = PROVIDER_SOURCES.filter((s) => s.group === 'named');

const SOURCE_META_MAP = new Map<string, ProviderSourceMeta>(
	PROVIDER_SOURCES.map((meta) => [meta.id, meta])
);

const CUSTOM_DEFAULT_URLS = new Set<string>(
	CUSTOM_PROVIDER_SOURCES.map((s) => s.defaultBaseUrl).filter((u): u is string => Boolean(u))
);

const BASE_URL_ALLOWED_SOURCES = new Set<ProviderSource>([
	'custom_openai_chat',
	'custom_openai_responses',
	'custom_anthropic',
	'custom_gemini',
	'bedrock',
	'azure',
	'vertex',
	'cloudflare'
]);

const REMOTE_MODELS_SOURCES = new Set<ProviderSource>([
	'custom_openai_chat',
	'custom_openai_responses',
	'custom_anthropic',
	'custom_gemini',
	'mistral',
	'xai',
	'deepseek',
	'cohere',
	'groq',
	'openrouter'
]);

export function getProviderSourceMeta(source: string): ProviderSourceMeta {
	return (
		SOURCE_META_MAP.get(source) ?? {
			id: source as ProviderSource,
			group: 'custom',
			label: source || 'Custom'
		}
	);
}

export function isCustomSource(source: ProviderSource): boolean {
	return (
		source === 'custom_openai_chat' ||
		source === 'custom_openai_responses' ||
		source === 'custom_anthropic' ||
		source === 'custom_gemini'
	);
}

export function isDefaultCustomUrl(url: string): boolean {
	const trimmed = url.trim();
	return trimmed === '' || CUSTOM_DEFAULT_URLS.has(trimmed);
}

export function sourceAllowsBaseUrl(source: ProviderSource): boolean {
	return BASE_URL_ALLOWED_SOURCES.has(source);
}

export function sourceSupportsRemoteModels(source: ProviderSource): boolean {
	return REMOTE_MODELS_SOURCES.has(source);
}

/**
 * Base URL to show after the user switches the source picker. A relay URL only survives a
 * switch between custom protocols; anything else would send the new credentials to the
 * previous source's endpoint.
 */
export function baseUrlAfterSourceChange(
	prev: ProviderSource,
	next: ProviderSource,
	baseUrl: string
): string {
	if (!isCustomSource(next)) return '';
	if (isCustomSource(prev) && !isDefaultCustomUrl(baseUrl)) return baseUrl;
	return getProviderSourceMeta(next).defaultBaseUrl ?? '';
}

/** Optional secret fields that may be cleared on their own (mirrors model.ClearableSecretFields). */
export function clearableSecretFields(source: ProviderSource, cfg: ProviderConfig): string[] {
	if (isCustomSource(source)) return ['api_key'];
	if (source === 'bedrock' && cfg.auth_mode !== 'bearer') return ['session_token'];
	return [];
}

export function formatProviderSummary(
	prov: Provider,
	labels: { intl: string; cn: string; official: string }
): string {
	const cfg = prov.config ?? {};
	if (isCustomSource(prov.source) || prov.source === 'azure') {
		return prov.base_url || '—';
	}
	if (prov.source === 'bedrock') {
		const region = cfg.region || 'us-east-1';
		return prov.base_url ? `${region} · ${prov.base_url}` : region;
	}
	if (prov.source === 'vertex') {
		const base = [cfg.project, cfg.location || 'us-central1'].filter(Boolean).join(' · ');
		return prov.base_url ? `${base} · ${prov.base_url}` : base;
	}
	if (prov.source === 'cloudflare') {
		return prov.base_url || cfg.account_id || '—';
	}
	if (prov.source === 'minimax') {
		const isCn = cfg.station === 'cn';
		const stationLabel = isCn ? labels.cn : labels.intl;
		const host = isCn ? 'api.minimaxi.com' : 'api.minimax.io';
		return `${stationLabel} · ${host}`;
	}
	const meta = getProviderSourceMeta(prov.source);
	if (meta.officialHost) {
		return labels.official ? `${labels.official} · ${meta.officialHost}` : meta.officialHost;
	}
	return prov.base_url || '—';
}
