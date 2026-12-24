// Jest mock for `react-native`.
//
// react-native pulls in TurboModule registry, Metro require-context,
// and the iOS/Android native bridges, none of which load under
// `testEnvironment: node`. The mock here surfaces just enough of the
// API for the modules-under-test (root layout, onboarding screens,
// themed components) to import without crashing.
//
// IMPORTANT: this mock makes NO promises about layout. Tests should NOT
// depend on Dimensions returning real pixel sizes or StyleSheet doing
// optimization. Components are host elements with their own name, so
// react-test-renderer shows which ones a screen has, with their props
// (src/lib/__tests__/main-screen.test.tsx).

export const StyleSheet = {
  create<T extends Record<string, any>>(styles: T): T {
    return styles;
  },
  flatten<T>(style: T): T {
    return style;
  },
  hairlineWidth: 1,
  absoluteFillObject: {},
  absoluteFill: {},
};

export const Dimensions = {
  get(_kind: 'window' | 'screen') {
    return { width: 390, height: 844, scale: 3, fontScale: 1 };
  },
  addEventListener() {
    return { remove() {} };
  },
};

export const Platform = {
  OS: 'ios' as const,
  select<T>(spec: { ios?: T; android?: T; native?: T; default?: T }): T | undefined {
    return spec.ios ?? spec.native ?? spec.default;
  },
  Version: '26.0',
};

let colorScheme: 'light' | 'dark' = 'light';
export function useColorScheme(): 'light' | 'dark' {
  return colorScheme;
}
export function __setColorScheme(scheme: 'light' | 'dark'): void {
  colorScheme = scheme;
}

/**
 * What VoiceOver was told to say, in order. Words that do not wait for their turn
 * (`queue`) are marked, because they cut off what it is saying.
 */
export const __announced: string[] = [];
export const AccessibilityInfo = {
  isReduceMotionEnabled: async () => true,
  addEventListener: () => ({ remove() {} }),
  announceForAccessibilityWithOptions: (words: string, options: { queue?: boolean }) =>
    void __announced.push(options.queue ? words : `cuts in: ${words}`),
};

/** The alerts that were shown, by title. */
export const __alerts: string[] = [];
export const Alert = {
  alert: (title: string) => void __alerts.push(title),
};

export function PixelRatio() {
  return { get: () => 3, getFontScale: () => 1 };
}

export const View = 'View';
export const Text = 'Text';
export const Pressable = 'Pressable';
export const TouchableOpacity = 'TouchableOpacity';
export const Image = 'Image';
export const ScrollView = 'ScrollView';
export const SafeAreaView = 'SafeAreaView';
export const ActivityIndicator = 'ActivityIndicator';
export const Switch = 'Switch';
export const TextInput = 'TextInput';
export const Modal = 'Modal';
export const FlatList = 'FlatList';
export const SectionList = 'SectionList';
export const KeyboardAvoidingView = 'KeyboardAvoidingView';
export const RefreshControl = 'RefreshControl';

// Animated namespace — minimal stub so `Animated.View` etc. resolve.
export const Animated = {
  View: 'View',
  Text: 'Text',
  Image: 'Image',
  ScrollView: 'ScrollView',
  createAnimatedComponent: (c: any) => c,
  Value: class {
    constructor(_v: number) {}
    setValue(_v: number) {}
    stopAnimation() {}
    interpolate() {
      return '0deg';
    }
  },
  loop: () => ({ start() {}, stop() {} }),
  timing: () => ({ start: (_cb?: () => void) => _cb?.() }),
  spring: () => ({ start: (_cb?: () => void) => _cb?.() }),
};

export const Easing = {
  linear: (x: number) => x,
  ease: (x: number) => x,
  inOut: (_fn: any) => (x: number) => x,
};

export const NativeModules = {} as Record<string, any>;
export const NativeEventEmitter = class {
  addListener() {
    return { remove() {} };
  }
  removeAllListeners() {}
};

export const Linking = {
  openURL: async (_url: string) => true,
  canOpenURL: async (_url: string) => true,
  addEventListener: (_e: string, _h: any) => ({ remove() {} }),
};

export const Appearance = {
  getColorScheme: () => 'light' as const,
  addChangeListener: () => ({ remove() {} }),
};

export default {
  AccessibilityInfo,
  Alert,
  StyleSheet,
  Dimensions,
  Platform,
  View,
  Text,
  Pressable,
  TouchableOpacity,
  Image,
  ScrollView,
  SafeAreaView,
  ActivityIndicator,
  Animated,
  Easing,
  Linking,
  Appearance,
  useColorScheme,
};
