export interface ScrollView {
	scrollTop: number;
	scrollHeight: number;
	clientHeight: number;
}

/** Distance from the bottom that still counts as "at the bottom" (sub-pixel scroll positions, zoom). */
const BOTTOM_SLACK_PX = 8;

/**
 * Whether the message list should keep pinning itself to the newest content, recomputed on every
 * scroll event. Driven by scroll position rather than wheel/touch events on the list, because those
 * never reach the list when the pointer is over a card iframe (the iframe still scroll-chains).
 */
export function nextFollowBottom(
	follow: boolean,
	lastScrollTop: number,
	view: ScrollView
): boolean {
	const distance = view.scrollHeight - view.scrollTop - view.clientHeight;
	// Exactly at the bottom, also when shrinking content clamped the view there.
	if (distance <= 1) return true;
	// Any upward move releases, even within the slack: trackpads scroll a few pixels per event,
	// and re-pinning in between would make the bottom impossible to leave while streaming.
	if (view.scrollTop < lastScrollTop) return false;
	if (distance <= BOTTOM_SLACK_PX) return true;
	return follow;
}
