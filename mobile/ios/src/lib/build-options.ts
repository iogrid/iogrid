import Constants from 'expo-constants';

/**
 * Does this build have accounts: signing in with Apple, and a wallet? The VPN needs none. An
 * app for the registered iPhones of our own team (scripts/build-for-iphone.sh) has only the
 * right for the tunnel, so it leaves out what would need an account.
 */
export const HAS_ACCOUNTS = Constants.expoConfig?.extra?.accounts !== false;

export const VERSION = Constants.expoConfig?.version ?? '';
