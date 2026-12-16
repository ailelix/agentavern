import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import {
	baseUrlAfterSourceChange,
	clearableSecretFields,
	CUSTOM_PROVIDER_SOURCES,
	NAMED_PROVIDER_SOURCES,
	PROVIDER_SOURCES,
	formatProviderSummary,
	getProviderSourceMeta,
	isCustomSource,
	isDefaultCustomUrl,
	sourceAllowsBaseUrl,
	sourceSupportsRemoteModels
} from './providerSources.ts';
import type { Provider } from './types.ts';

function makeProvider(overrides: Partial<Provider>): Provider {
	return {
		id: 1,
		created_at: '',
		updated_at: '',
		name: 'Test',
		source: 'custom_openai_chat',
		base_url: '',
		config: {},
		has_secrets: false,
		secret_fields: [],
		...overrides
	};
}

describe('providerSources', () => {
	it('defines all 16 canonical sources in exact order', () => {
		assert.equal(PROVIDER_SOURCES.length, 16);
		assert.deepEqual(
			PROVIDER_SOURCES.map((s) => s.id),
			[
				'custom_openai_chat',
				'custom_openai_responses',
				'custom_anthropic',
				'custom_gemini',
				'bedrock',
				'azure',
				'vertex',
				'mistral',
				'xai',
				'deepseek',
				'minimax',
				'cohere',
				'groq',
				'perplexity',
				'openrouter',
				'cloudflare'
			]
		);
		assert.equal(CUSTOM_PROVIDER_SOURCES.length, 4);
		assert.equal(NAMED_PROVIDER_SOURCES.length, 12);
	});

	it('identifies custom sources and default custom URLs', () => {
		assert.equal(isCustomSource('custom_openai_chat'), true);
		assert.equal(isCustomSource('custom_openai_responses'), true);
		assert.equal(isCustomSource('custom_anthropic'), true);
		assert.equal(isCustomSource('custom_gemini'), true);
		assert.equal(isCustomSource('deepseek'), false);
		assert.equal(isCustomSource('bedrock'), false);

		assert.equal(isDefaultCustomUrl(''), true);
		assert.equal(isDefaultCustomUrl('  '), true);
		assert.equal(isDefaultCustomUrl('https://api.openai.com/v1'), true);
		assert.equal(isDefaultCustomUrl('https://api.anthropic.com'), true);
		assert.equal(isDefaultCustomUrl('https://generativelanguage.googleapis.com'), true);
		assert.equal(isDefaultCustomUrl('http://localhost:11434/v1'), false);
	});

	it('checks base_url and remote model listing capabilities', () => {
		for (const s of [
			'custom_openai_chat',
			'custom_openai_responses',
			'custom_anthropic',
			'custom_gemini',
			'bedrock',
			'azure',
			'vertex',
			'cloudflare'
		] as const) {
			assert.equal(sourceAllowsBaseUrl(s), true, `expected base_url allowed for ${s}`);
		}
		for (const s of [
			'mistral',
			'xai',
			'deepseek',
			'minimax',
			'cohere',
			'groq',
			'perplexity',
			'openrouter'
		] as const) {
			assert.equal(sourceAllowsBaseUrl(s), false, `expected base_url disallowed for ${s}`);
		}

		for (const s of [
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
		] as const) {
			assert.equal(sourceSupportsRemoteModels(s), true, `expected remote models for ${s}`);
		}
		for (const s of [
			'bedrock',
			'azure',
			'vertex',
			'minimax',
			'perplexity',
			'cloudflare'
		] as const) {
			assert.equal(sourceSupportsRemoteModels(s), false, `expected catalog sync for ${s}`);
		}
	});

	it('formats provider summaries for all source shapes', () => {
		const labels = { intl: '国际站', cn: '国内站', official: '' };

		assert.equal(
			formatProviderSummary(
				makeProvider({ source: 'custom_openai_chat', base_url: 'https://api.openai.com/v1' }),
				labels
			),
			'https://api.openai.com/v1'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({ source: 'azure', base_url: 'https://my.openai.azure.com' }),
				labels
			),
			'https://my.openai.azure.com'
		);
		assert.equal(
			formatProviderSummary(makeProvider({ source: 'bedrock', config: {} }), labels),
			'us-east-1'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({
					source: 'bedrock',
					config: { region: 'ap-northeast-1' },
					base_url: 'https://proxy.example.com'
				}),
				labels
			),
			'ap-northeast-1 · https://proxy.example.com'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({ source: 'vertex', config: { project: 'my-proj', location: 'global' } }),
				labels
			),
			'my-proj · global'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({
					source: 'cloudflare',
					config: { account_id: 'acc-123' }
				}),
				labels
			),
			'acc-123'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({
					source: 'cloudflare',
					config: { account_id: 'acc-123' },
					base_url: 'https://gateway.ai.cloudflare.com/v1/acc/gw'
				}),
				labels
			),
			'https://gateway.ai.cloudflare.com/v1/acc/gw'
		);
		assert.equal(
			formatProviderSummary(
				makeProvider({ source: 'minimax', config: { station: 'intl' } }),
				labels
			),
			'国际站 · api.minimax.io'
		);
		assert.equal(
			formatProviderSummary(makeProvider({ source: 'minimax', config: { station: 'cn' } }), labels),
			'国内站 · api.minimaxi.com'
		);
		assert.equal(
			formatProviderSummary(makeProvider({ source: 'deepseek' }), labels),
			'api.deepseek.com'
		);
		assert.equal(
			formatProviderSummary(makeProvider({ source: 'openrouter' }), labels),
			'openrouter.ai'
		);
		assert.equal(getProviderSourceMeta('openrouter').label, 'OpenRouter');
	});
});

describe('baseUrlAfterSourceChange', () => {
	const relay = 'https://relay.example.com/v1';

	it('keeps a relay URL when switching between custom protocols', () => {
		assert.equal(baseUrlAfterSourceChange('custom_openai_chat', 'custom_anthropic', relay), relay);
	});

	it('swaps a default custom URL for the next protocol default', () => {
		assert.equal(
			baseUrlAfterSourceChange(
				'custom_openai_chat',
				'custom_anthropic',
				'https://api.openai.com/v1'
			),
			'https://api.anthropic.com'
		);
		assert.equal(
			baseUrlAfterSourceChange('custom_gemini', 'custom_openai_chat', ''),
			'https://api.openai.com/v1'
		);
	});

	it('never carries a custom relay URL into a named source', () => {
		for (const next of ['bedrock', 'azure', 'vertex', 'cloudflare', 'deepseek'] as const) {
			assert.equal(baseUrlAfterSourceChange('custom_openai_chat', next, relay), '', next);
		}
	});

	it('does not carry one named source endpoint into another', () => {
		const azure = 'https://my.openai.azure.com';
		assert.equal(baseUrlAfterSourceChange('azure', 'bedrock', azure), '');
		assert.equal(
			baseUrlAfterSourceChange('azure', 'custom_openai_chat', azure),
			'https://api.openai.com/v1'
		);
	});
});

describe('clearableSecretFields', () => {
	it('allows clearing only optional credentials', () => {
		assert.deepEqual(clearableSecretFields('custom_anthropic', {}), ['api_key']);
		assert.deepEqual(clearableSecretFields('bedrock', { auth_mode: 'iam' }), ['session_token']);
		assert.deepEqual(clearableSecretFields('bedrock', {}), ['session_token']);
		assert.deepEqual(clearableSecretFields('bedrock', { auth_mode: 'bearer' }), []);
		assert.deepEqual(clearableSecretFields('deepseek', {}), []);
		assert.deepEqual(clearableSecretFields('vertex', {}), []);
	});
});
