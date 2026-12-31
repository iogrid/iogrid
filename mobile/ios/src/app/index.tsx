/**
 * Main screen — the home of iogrid.
 *
 * v2 rewrite per mobile/ios/docs/ux-wireframes-v2.md Screens 5/6/7.
 * Drops the iOS Switch + tiny status text in favor of:
 *
 *   - Giant 180pt ConnectButton (Mullvad-style)
 *   - Region card (tap → /regions)
 *   - Wallet card with $GRID balance + burn ticker when CONNECTED
 *   - Settings affordance in the top-right
 *   - Egress IP + live stats card shown only in CONNECTED state
 *
 * What the screen says about the tunnel comes from src/lib/tunnel-monitor.ts:
 * "Connected" only while answers come back, "No connection" with one button to
 * switch the VPN off when they stop. Before a person connects it says when no
 * home is online.
 *
 * Refs #580, #591.
 */

import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Pressable, ScrollView, StyleSheet, View } from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { router, useFocusEffect } from 'expo-router';
import AsyncStorage from '@react-native-async-storage/async-storage';

import { ConnectButton } from '@/components/connect-button';
import { GearIcon } from '@/components/icons';
import { ConnectionNotice } from '@/components/connection-notice';
import {
  ConnectionStatus,
  DEFAULT_CONNECTING_STEPS,
} from '@/components/connection-status';
import { ThemedText } from '@/components/themed-text';
import { ThemedView } from '@/components/themed-view';
import { Card, Spacing, TypeScale } from '@/constants/theme';
import { useAnnouncement } from '@/hooks/use-announcement';
import { useTheme } from '@/hooks/use-theme';
import { AUTO_REGION_SENTINEL } from '@/app/regions';
import { loadOrCreateIdentity } from '@/lib/account';
import { listRegions, requestMobileSession, type RegionRow } from '@/lib/coordinator';
import {
  failActiveConnectingStep,
  lastConnectingStep,
  tunnelToConnectState,
} from '@/lib/connection-steps';
import { canSwitchOff } from '@/lib/connection-gate';
import {
  connectionNotice,
  COULD_NOT_SWITCH_OFF,
  couldNotConnect,
  homesOnline,
  noHomeFree,
  SPOKEN,
  type Notice,
} from '@/lib/connection-notice';
import { HAS_ACCOUNTS } from '@/lib/build-options';
import { formatBytes } from '@/lib/format-bytes';
import { placeName } from '@/lib/region-grouping';
import { FIRST_VIEW, TunnelMonitor } from '@/lib/tunnel-monitor';
import * as Clipboard from 'expo-clipboard';
import { TunnelControl } from 'iogrid-tunnel-control';

const SELECTED_REGION_KEY = 'iogrid.region.selected';
/** Where the VPN goes out, as our server said at the last connect. It outlives the app. */
const CONNECTED_REGION_KEY = 'iogrid.region.connected';
/** How often the screen looks whether a home is online, while the VPN is off. */
const LOOK_FOR_HOMES_MS = 30_000;
/** A failed attempt shows its failed step at least this long before the alert covers it. */
const FAILURE_VISIBLE_MS = 1_500;
/** How long the alert waits for the reason. */
const REASON_WAIT_MS = 1_000;

/** Runs only forward, also when a person sets the clock of the phone. */
const now = () => performance.now();

/** What iOS says about the end of the tunnel. It must not keep the person waiting. */
const whyItEnded = () =>
  Promise.race([
    TunnelControl.whyItEnded().catch(() => null),
    new Promise<null>((resolve) => setTimeout(() => resolve(null), REASON_WAIT_MS)),
  ]);

const showAlert = ({ title, text }: Notice) => Alert.alert(title, text);

export default function MainScreen() {
  const theme = useTheme();
  const [view, setView] = useState(FIRST_VIEW);
  /** The person chose another place while the VPN is on: connect again as soon as it is off. */
  const moveOn = useRef(false);
  const [monitor] = useState(
    () =>
      new TunnelMonitor({
        control: TunnelControl,
        now,
        onView: setView,
        onProblem: (problem) => {
          moveOn.current = false;
          if (problem === 'could-not-switch-off') return showAlert(COULD_NOT_SWITCH_OFF);
          void whyItEnded().then((why) => showAlert(couldNotConnect(why)));
        },
      }),
  );
  useEffect(() => monitor.start(), [monitor]);
  const { state } = view;

  /** The region the person chose; null for "Best (auto)". */
  const [chosenRegion, setChosenRegion] = useState<string | null>(null);
  const region = chosenRegion ? placeName(chosenRegion) : 'Best (auto)';
  const [connectedRegion, setConnectedRegion] = useState<string | null>(null);
  // Nothing fills these yet; the lines that show them stay hidden.
  const [stats] = useState<{
    egressIP: string | null;
    latencyMs: number | null;
  }>({
    egressIP: null,
    latencyMs: null,
  });

  useEffect(() => {
    AsyncStorage.getItem(CONNECTED_REGION_KEY).then(setConnectedRegion, () => undefined);
  }, []);

  // Back from the list of places. With the VPN on, another place means: go there.
  const choice = useRef<string | null>(null);
  const isOn = useRef(false);
  useEffect(() => {
    isOn.current = canSwitchOff(state);
  }, [state]);
  useFocusEffect(
    useCallback(() => {
      AsyncStorage.getItem(SELECTED_REGION_KEY)
        .then((stored) => {
          const before = choice.current;
          const now = stored ?? AUTO_REGION_SENTINEL;
          choice.current = now;
          setChosenRegion(now === AUTO_REGION_SENTINEL ? null : now);
          if (before === null || before === now || !isOn.current) return;
          moveOn.current = true;
          void monitor.switchOff();
        })
        .catch(() => undefined);
    }, [monitor]),
  );

  // ── Is a home online? Said before the person connects ───────────
  const [regions, setRegions] = useState<RegionRow[] | null>(null);
  const isOff = state === 'OFF';
  useFocusEffect(
    useCallback(() => {
      if (!isOff) return undefined;
      let current = true;
      const look = () => {
        listRegions()
          .catch(() => null) // our server does not answer: say nothing about homes
          .then((rows) => current && setRegions(rows));
      };
      look();
      const timer = setInterval(look, LOOK_FOR_HOMES_MS);
      return () => {
        current = false;
        clearInterval(timer);
      };
    }, [isOff]),
  );
  const homes = regions ? homesOnline(regions, chosenRegion) : 'unknown';

  const connect = useCallback(async () => {
    if (!monitor.connectBegins()) return;
    setConnectingSteps(DEFAULT_CONNECTING_STEPS);
    const begun = now();
    const fail = async (notice: Notice) => {
      setConnectingSteps(failActiveConnectingStep);
      const remaining = begun + FAILURE_VISIBLE_MS - now();
      if (remaining > 0) await new Promise((resolve) => setTimeout(resolve, remaining));
      monitor.connectEnds();
      showAlert(notice);
    };

    try {
      const identity = await loadOrCreateIdentity();
      const persistedRegion =
        (await AsyncStorage.getItem(SELECTED_REGION_KEY)) ?? AUTO_REGION_SENTINEL;

      // #588/#605: single-shot mobile session bring-up. Calls the new
      // POST /v1/vpn/sessions/mobile endpoint that returns the WG peer
      // config in one round-trip.
      // #701: register the device's REAL WireGuard public key with
      // vpn-svc. The keypair is generated and kept natively; its private
      // half goes to the tunnel through TunnelControl, so the provider can
      // accept this device as a peer and the WG handshake can complete.
      const devicePublicKey = await TunnelControl.ensureDeviceKeypair();
      const mobile = await requestMobileSession({
        apiKey: identity.accountNumberRaw,
        customerId: identity.customerId,
        region: persistedRegion,
        clientPublicKey: devicePublicKey,
      });
      if (mobile.status === 429) {
        await fail({
          title: 'Could not connect',
          text: HAS_ACCOUNTS
            ? 'Your free-tier quota is exhausted. Tap Top up to upgrade.'
            : 'The free 2 GB of this month are used up. They begin anew on the first.',
        });
        return;
      }
      // Empty after a 503 (no home), and when the server knows a home but no way to it.
      if (!mobile.peerPublicKey || !mobile.peerEndpoint) {
        await fail(noHomeFree(chosenRegion));
        return;
      }
      await TunnelControl.startTunnel({
        peerPublicKey: mobile.peerPublicKey,
        peerEndpoint: mobile.peerEndpoint,
        customerInnerCIDR: mobile.innerCIDR,
        // #701 client browsing fix: full-tunnel must capture BOTH families.
        // IPv4-only (`0.0.0.0/0`) leaves the device's IPv6 traffic on the
        // raw cellular/Wi-Fi interface — on dual-stack or IPv6-only carriers
        // (most US/EU mobile networks are IPv6-NAT64) browsers prefer IPv6
        // (Happy Eyeballs), so pages either leak past the tunnel or hang
        // when the v6 path is firewalled. Adding `::/0` makes iOS install a
        // default IPv6 route on the utun too; the v4-only WG peer has no v6
        // route so those packets are dropped at the tunnel (no leak) and the
        // app re-tries over the captured IPv4 path. This matches the official
        // WireGuard-iOS "block-all / full-tunnel" allowedIPs.
        allowedIPs: '0.0.0.0/0,::/0',
        region: mobile.region,
        sessionId: mobile.sessionId,
      });
      monitor.connectOrdered();
      setConnectedRegion(mobile.region);
      AsyncStorage.setItem(CONNECTED_REGION_KEY, mobile.region).catch(() => undefined);
    } catch (e) {
      // #690 D2: a THROWN failure (401 unregistered identity, DNS,
      // timeout, 5xx) must never be silent — the user tapped Connect
      // and deserves the same honest alert the explicit 503/429
      // branches show. Fourth instance of the failure-masking
      // pattern (#675/#685/#686) had lived right here.
      console.warn('vpn start failed', e);
      // #701: surface the REAL failing leg, not a generic sentence. The
      // iPhone of a tester reproducibly lands here while the server side is
      // verified healthy (session created, key registered, peer bound) —
      // so the only way to find the failing leg (NEVPN SAVE_FAILED /
      // RELOAD_FAILED / START_FAILED vs an HTTP/parse error) is for the
      // alert itself to say which. Same honesty pattern as #684/#690.
      const errCode = (e as { code?: string } | null)?.code;
      const errMsg = e instanceof Error ? e.message : String(e);
      console.warn(
        `[iogrid/vpn] start failed code=${errCode ?? 'none'} msg=${errMsg}`,
      );
      await fail({
        title: 'Could not connect',
        text: `Something went wrong starting the session. Check your connection and try again.\n\nDiagnostic: ${errCode ? `[${errCode}] ` : ''}${errMsg}`,
      });
    }
  }, [monitor, chosenRegion]);

  const switchOff = useCallback(() => {
    moveOn.current = false;
    void monitor.switchOff();
  }, [monitor]);

  useEffect(() => {
    if (state !== 'OFF' || !moveOn.current) return;
    moveOn.current = false;
    void connect();
  }, [state, connect]);

  // Connecting step-list state (#684 pass 5): on failure the ACTIVE step
  // flips to 'failed' (red ✕) for a moment, so the user sees WHERE the
  // attempt died instead of a frozen spinner vanishing under the alert.
  const [connectingSteps, setConnectingSteps] = useState(DEFAULT_CONNECTING_STEPS);

  // Copy the egress IP to the clipboard with transient confirmation —
  // replaces the prior no-op stub (a Pressable labelled "Copy egress IP"
  // that did nothing was misleading-affordance UX). Matches the
  // established stats-card.tsx pattern (Clipboard.setStringAsync + a
  // 1.5s reset). Activates once Track 3 wires real stats.egressIP.
  const [ipCopied, setIpCopied] = useState(false);
  const copyEgressIP = useCallback(async () => {
    if (!stats.egressIP) return;
    try {
      await Clipboard.setStringAsync(stats.egressIP);
      setIpCopied(true);
      setTimeout(() => setIpCopied(false), 1500);
    } catch {
      // copy is a convenience, not critical — swallow
    }
  }, [stats.egressIP]);

  const isConnected = state === 'CONNECTED';
  const notice = connectionNotice(state, homes);
  useAnnouncement(SPOKEN[state]);
  useAnnouncement(notice?.title ?? null);

  return (
    <ThemedView style={styles.root}>
      <SafeAreaView style={styles.safe} edges={['top', 'left', 'right']}>
        {/* ── Top bar ─────────────────────────────────────────── */}
        <View style={styles.topBar}>
          <ThemedText style={styles.brand}>ioGrid</ThemedText>
          <Pressable
            testID="settings-button"
            onPress={() => router.push('/settings')}
            hitSlop={12}
            accessibilityLabel="Open settings"
            accessibilityRole="button"
            style={({ pressed }) => (pressed ? { opacity: 0.6 } : null)}
          >
            {/* Drawn SVG gear — the literal `⚙` character it replaces was
                emoji-grade chrome (#684). */}
            <GearIcon size={22} color={theme.textSecondary} />
          </Pressable>
        </View>

        <ScrollView
          contentContainerStyle={styles.scrollContent}
          showsVerticalScrollIndicator={false}
        >
          {/* ── Connect button + status label ─────────────────── */}
          <ConnectButton
            state={tunnelToConnectState(state)}
            onPress={isConnected ? switchOff : connect}
          />

          {/* ── What is wrong, in plain words, and the way out ── */}
          {notice ? (
            <ConnectionNotice
              notice={notice}
              onSwitchOff={state === 'NO_CONNECTION' ? switchOff : undefined}
            />
          ) : null}

          {/* Maestro flow 05 asserts `connection-status` while connecting. */}
          {state === 'CONNECTING' ? <ConnectionStatus steps={connectingSteps} /> : null}
          {state === 'VERIFYING' ? (
            <ConnectionStatus steps={lastConnectingStep(DEFAULT_CONNECTING_STEPS)} />
          ) : null}

          {/* ── Connected state extras: city, egress IP, stats ── */}
          {isConnected ? (
            <View style={styles.connectedMeta}>
              {connectedRegion ? (
                <ThemedText
                  testID="connected-city"
                  style={[styles.locationLine, { color: theme.text }]}
                >
                  {placeName(connectedRegion)}
                </ThemedText>
              ) : null}
              {stats.egressIP ? (
                <Pressable
                  testID="egress-ip"
                  onPress={copyEgressIP}
                  hitSlop={8}
                  accessibilityLabel={
                    ipCopied ? 'Egress IP copied' : `Copy egress IP ${stats.egressIP}`
                  }
                  accessibilityRole="button"
                >
                  <ThemedText
                    style={[
                      styles.egressIP,
                      { color: ipCopied ? theme.accentText : theme.textSecondary },
                    ]}
                  >
                    {ipCopied ? '✓ Copied' : stats.egressIP}
                  </ThemedText>
                </Pressable>
              ) : null}
              <View style={styles.statsRow}>
                <ThemedText style={[styles.statLine, { color: theme.textSecondary }]}>
                  ↓ {formatBytes(view.receivedBytes)}
                </ThemedText>
                <ThemedText style={[styles.statLine, { color: theme.textSecondary }]}>
                  ↑ {formatBytes(view.sentBytes)}
                </ThemedText>
                {stats.latencyMs != null ? (
                  <ThemedText style={[styles.statLine, { color: theme.textSecondary }]}>
                    {stats.latencyMs} ms
                  </ThemedText>
                ) : null}
              </View>
            </View>
          ) : null}

          {/* ── Region card ───────────────────────────────────── */}
          <Pressable
            testID="region-card"
            onPress={() => router.push('/regions')}
            style={({ pressed }) => [
              styles.card,
              {
                backgroundColor: theme.backgroundCard,
                borderColor: theme.border,
              },
              pressed ? styles.cardPressed : null,
            ]}
            accessibilityLabel={`Region: ${region}. Tap to change.`}
            accessibilityRole="button"
          >
            <View>
              <ThemedText style={[styles.cardLabel, { color: theme.textSecondary }]}>
                REGION
              </ThemedText>
              <ThemedText style={[styles.cardValue, { color: theme.text }]}>
                {region}
              </ThemedText>
            </View>
            <ThemedText style={[styles.cardChevron, { color: theme.textSecondary }]}>
              ›
            </ThemedText>
          </Pressable>

          {HAS_ACCOUNTS ? (
            <>
              {/* ── Wallet card (stub; #594 owns full implementation) ─ */}
              <View
                testID="wallet-card"
                style={[
                  styles.card,
                  styles.walletCard,
                  {
                    backgroundColor: theme.backgroundCard,
                    borderColor: theme.border,
                  },
                ]}
              >
                <View style={styles.walletTopRow}>
                  <ThemedText style={[styles.cardLabel, { color: theme.textSecondary }]}>
                    WALLET
                  </ThemedText>
                </View>
                <ThemedText style={[styles.walletBalance, { color: theme.text }]}>
                  0 $GRID
                </ThemedText>
                <ThemedText style={[styles.walletSubtle, { color: theme.textSecondary }]}>
                  Connect a wallet to start
                </ThemedText>
                <Pressable
                  testID="wallet-card-topup"
                  onPress={() => router.push('/topup' as any)}
                  style={({ pressed }) => [
                    styles.topupButton,
                    { backgroundColor: theme.backgroundElement },
                    pressed ? styles.cardPressed : null,
                  ]}
                  accessibilityLabel="Top up wallet"
                  accessibilityRole="button"
                >
                  <ThemedText style={[styles.topupLabel, { color: theme.text }]}>
                    Top up ›
                  </ThemedText>
                </Pressable>
              </View>
            </>
          ) : null}

          {/* ── Disconnect; without a connection the notice has it ── */}
          {canSwitchOff(state) && state !== 'NO_CONNECTION' ? (
            <Pressable
              testID="disconnect-button"
              onPress={switchOff}
              hitSlop={8}
              accessibilityLabel="Disconnect from iogrid VPN"
              accessibilityRole="button"
              style={({ pressed }) => [
                styles.disconnectButton,
                pressed ? styles.cardPressed : null,
              ]}
            >
              <ThemedText style={[styles.disconnectLabel, { color: theme.errorText }]}>
                Disconnect
              </ThemedText>
            </Pressable>
          ) : null}
        </ScrollView>
      </SafeAreaView>
    </ThemedView>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  safe: { flex: 1 },
  topBar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: Spacing.lg,
    paddingVertical: Spacing.md,
  },
  brand: {
    ...TypeScale.displayS,
    letterSpacing: -0.4,
  },
  settingsIcon: {
    fontSize: 22,
    fontWeight: '400',
  },
  scrollContent: {
    paddingBottom: Spacing.xxxl,
    paddingHorizontal: Spacing.lg,
  },
  connectedMeta: {
    alignItems: 'center',
    gap: Spacing.sm,
    marginTop: -Spacing.lg, // hug the ConnectButton container
    marginBottom: Spacing.xl,
  },
  locationLine: {
    ...TypeScale.bodyL,
    fontWeight: '500',
  },
  egressIP: {
    ...TypeScale.monoM,
  },
  statsRow: {
    flexDirection: 'row',
    gap: Spacing.lg,
    marginTop: Spacing.sm,
  },
  statLine: {
    ...TypeScale.monoS,
  },
  card: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    padding: Card.padding,
    borderRadius: 16,
    borderWidth: StyleSheet.hairlineWidth,
    marginTop: Card.marginVertical,
  },
  cardPressed: {
    opacity: 0.7,
  },
  cardLabel: {
    ...TypeScale.captionStrong,
    letterSpacing: 1.5,
    marginBottom: 2,
  },
  cardValue: {
    ...TypeScale.bodyL,
    fontWeight: '500',
  },
  cardChevron: {
    fontSize: 24,
    fontWeight: '300',
  },
  walletCard: {
    flexDirection: 'column',
    alignItems: 'stretch',
    gap: Spacing.sm,
  },
  walletTopRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  walletBalance: {
    ...TypeScale.displayS,
    fontVariant: ['tabular-nums'],
  },
  walletSubtle: {
    ...TypeScale.bodyS,
  },
  topupButton: {
    marginTop: Spacing.md,
    paddingVertical: Spacing.md,
    paddingHorizontal: Spacing.lg,
    borderRadius: 12,
    alignItems: 'center',
  },
  topupLabel: {
    ...TypeScale.button,
  },
  disconnectButton: {
    marginTop: Spacing.xl,
    paddingVertical: Spacing.md,
    alignItems: 'center',
  },
  disconnectLabel: {
    ...TypeScale.button,
  },
});
