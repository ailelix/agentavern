import type { SkillCandidate, SkillInstallResult } from './types.ts';

export function isCandidates(
	r: SkillInstallResult
): r is { candidates: SkillCandidate[] } {
	return 'candidates' in r;
}

export function formatTokens(n: number): string {
	if (n < 1000) return `约 ${n} token`;
	return `约 ${(n / 1000).toFixed(1)}k token`;
}
