/**
 * The addresses of this installation that a page shows. They are read when the
 * page is asked for: one image is built for every installation (src/app/layout.tsx
 * keeps Next.js from rendering the pages at build time).
 */

/** Where this website is, without a slash at the end. */
export function siteUrl(): string {
  const url = process.env.AUTH_URL || process.env.NEXTAUTH_URL;
  return url ? new URL(url).origin : "https://iogrid.org";
}

/** Where the API is, without a slash at the end. */
export function apiUrl(): string {
  return (process.env.IOGRID_API_URL || "https://api.iogrid.org").replace(
    /\/+$/,
    "",
  );
}

/** Where build-gateway is, for builds and for demos in the browser, without a slash at the end. */
export function buildUrl(): string {
  return (process.env.IOGRID_BUILD_URL || "https://build.iogrid.org").replace(
    /\/+$/,
    "",
  );
}

/**
 * Where one gets the app that opens an install link (/install/b, /install/i). Empty: it is not
 * out yet, and the page says so.
 */
export function installAppUrl(): string {
  return pressedOn("IOGRID_INSTALL_APP_URL");
}

/**
 * The installer for a Mac, one file for everybody. Empty: there is none with Apple's signature,
 * and macOS refuses any other, so no page offers one.
 */
export function macDownloadUrl(): string {
  return pressedOn("IOGRID_MAC_DOWNLOAD_URL");
}

/** The same of the small package with the VPN alone (installer/macos/vpn). Empty: the pages say that it is coming. */
export function macVpnDownloadUrl(): string {
  return pressedOn("IOGRID_MAC_VPN_DOWNLOAD_URL");
}

/** The same of the app for Android without a store (mobile/android). */
export function androidVpnDownloadUrl(): string {
  return pressedOn("IOGRID_ANDROID_VPN_DOWNLOAD_URL");
}

/** And of the one for Windows (installer/windows/vpn). */
export function windowsVpnDownloadUrl(): string {
  return pressedOn("IOGRID_WINDOWS_VPN_DOWNLOAD_URL");
}

/** The folder with the images for Docker and Podman (installer/container), with a slash at the end. Empty: no page speaks of them. */
export function containerFolderUrl(): string {
  return folder("IOGRID_CONTAINER_FOLDER_URL");
}

/** The same for the images with the VPN alone. */
export function vpnContainerFolderUrl(): string {
  return folder("IOGRID_VPN_CONTAINER_FOLDER_URL");
}

function folder(setting: string): string {
  return pressedOn(setting).replace(/([^/])\/*$/, "$1/");
}

/**
 * Whether the installers fetch a program with a switch for each service, which version 0.1.7 is the
 * first to have. Until that one is out the pages keep the sentences of src/content/before-switches.ts.
 */
export function programHasSwitches(): boolean {
  return isSet("IOGRID_PROGRAM_HAS_SWITCHES");
}

/**
 * Whether the package iogrid-vpn of our repositories brings the sign beside the clock and the panel with the
 * switch (vpn/README.md). Until then the pages say that on Linux the VPN is a command.
 */
export function linuxVpnHasSign(): boolean {
  return isSet("IOGRID_LINUX_VPN_HAS_SIGN");
}

/**
 * Whether the package behind macVpnDownloadUrl() fetches its next version itself (docs/adr/0035), which 0.1.24 is the
 * first to do. Whoever has an older one opens the package once more, so /vpn says it only when that one helps.
 */
export function macVpnUpdatesItself(): boolean {
  return isSet("IOGRID_MAC_VPN_UPDATES_ITSELF");
}

function isSet(name: string): boolean {
  const value = process.env[name] ?? "";
  if (!["", "false", "true"].includes(value)) notUsed(name, "true or false");
  return value === "true";
}

/**
 * Whether people at our VPN can go out through the homes of owners (docs/adr/0033). It is the switch of vpn-svc, so that
 * no page and no terms speak of it before.
 */
export function homesArePlaces(): boolean {
  return isOn("VPN_HOMES");
}

/** Whether the service that counts visits runs behind /_m. Without it each page would ask for a file that nobody gives. */
export function countsVisits(): boolean {
  return isOn("IOGRID_COUNTS_VISITS");
}

function isOn(name: string): boolean {
  const value = process.env[name] ?? "";
  if (!["", "off", "on"].includes(value)) notUsed(name, "on or off");
  return value === "on";
}

/** Only an https address counts, because people press on it. */
function pressedOn(name: string): string {
  const value = process.env[name] ?? "";
  if (!value) return "";
  const url = URL.canParse(value) ? new URL(value) : undefined;
  if (url?.protocol === "https:" && !url.username && !url.password) return url.href;
  notUsed(name, "an https address without a login");
  return "";
}

/**
 * The same app as Apple names it, <prefix>.<identifier>: iOS opens an install link in the app
 * that /.well-known/apple-app-site-association names. Empty: in none.
 */
export function installAppId(): string {
  const value = process.env.IOGRID_INSTALL_APP_ID ?? "";
  if (!value || /^[A-Z0-9]{10}\.[A-Za-z0-9.-]{1,155}$/.test(value)) return value;
  notUsed("IOGRID_INSTALL_APP_ID", "<prefix of ten characters>.<bundle identifier>");
  return "";
}

const said = new Set<string>();

/** Once in the log, and the page goes on without the setting. */
function notUsed(name: string, what: string) {
  if (said.has(name)) return;
  said.add(name);
  console.error(`${name} is not used: it is not ${what}`);
}
