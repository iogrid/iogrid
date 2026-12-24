/**
 * useAnnouncement — VoiceOver says `words` whenever they change (WCAG 2.2, 4.1.3).
 *
 * React Native's `accessibilityLiveRegion` works on Android only. The words wait for
 * what VoiceOver is saying, because a tap that changes the screen makes it speak too.
 */

import { useEffect } from 'react';
import { AccessibilityInfo } from 'react-native';

export function useAnnouncement(words: string | null): void {
  useEffect(() => {
    // The `?.` is for the web build, which has no such function.
    if (words) AccessibilityInfo.announceForAccessibilityWithOptions?.(words, { queue: true });
  }, [words]);
}
