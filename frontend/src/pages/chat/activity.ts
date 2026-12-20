import { t } from '../../i18n/index.ts';

const KNOWN_ACTIVITY_TOOLS = new Set([
	'lore_search',
	'lore_read',
	'history_search',
	'history_read',
	'dice_roll',
	'state_get',
	'state_patch',
	'wiki_search',
	'web_search',
	'web_fetch',
	'read_draft',
	'edit_draft',
	'commit_draft'
]);

/** Maps an active tool name (or null when generating text) to a localized activity label. */
export function activityLabel(toolName: string | null): string {
	if (toolName && KNOWN_ACTIVITY_TOOLS.has(toolName)) {
		return t(`activity.${toolName}`);
	}
	return t('activity.default');
}
