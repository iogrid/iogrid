/**
 * ConnectionNotice — a card under the connect button that says in plain words what is
 * wrong with the VPN. The screen lets VoiceOver say its title. With `onSwitchOff` it has
 * the one button that ends the tunnel.
 */

import { Pressable, StyleSheet, View } from 'react-native';

import { ThemedText } from '@/components/themed-text';
import { Card, Radii, Spacing, TypeScale } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';
import type { Notice } from '@/lib/connection-notice';

interface Props {
  notice: Notice;
  onSwitchOff?: () => void;
}

export function ConnectionNotice({ notice, onSwitchOff }: Props) {
  const theme = useTheme();
  return (
    <View
      testID="connection-notice"
      style={[
        styles.card,
        { backgroundColor: theme.backgroundCard, borderColor: theme.warning },
      ]}
    >
      <ThemedText accessibilityRole="header" style={[styles.title, { color: theme.text }]}>
        {notice.title}
      </ThemedText>
      <ThemedText style={[styles.text, { color: theme.textSecondary }]}>
        {notice.text}
      </ThemedText>
      {onSwitchOff ? (
        <Pressable
          testID="switch-off-button"
          onPress={onSwitchOff}
          accessibilityRole="button"
          style={({ pressed }) => [
            styles.button,
            { backgroundColor: theme.text },
            pressed ? styles.pressed : null,
          ]}
        >
          <ThemedText style={[styles.buttonLabel, { color: theme.textInverse }]}>
            Switch the VPN off
          </ThemedText>
        </Pressable>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  card: {
    padding: Card.padding,
    borderRadius: Radii.lg,
    borderWidth: 1,
    marginBottom: Card.marginVertical,
    gap: Spacing.sm,
  },
  title: {
    ...TypeScale.bodyL,
    fontWeight: '600',
  },
  text: {
    ...TypeScale.bodyM,
  },
  button: {
    marginTop: Spacing.sm,
    paddingVertical: Spacing.lg,
    borderRadius: Radii.md,
    alignItems: 'center',
  },
  buttonLabel: {
    ...TypeScale.button,
  },
  pressed: {
    opacity: 0.7,
  },
});
