/** Adding a machine (#859): the one install command per system. No DOM here. */
export type SystemId = "mac" | "linux" | "win";

export const SYSTEMS: ReadonlyArray<{
  id: SystemId;
  label: string;
  /** Where the command is pasted. */
  shell: string;
  /** What the system asks for on the way. */
  rights: string;
  /** Stops the program until the next start of the system or log-in. */
  stop: string;
  /** Removes the program's service, identity and settings. */
  remove: string;
}> = [
  {
    id: "mac",
    label: "macOS",
    shell: "Terminal",
    rights: "The installer asks for your Mac password when it needs it.",
    stop: "iogridd stop",
    remove: "iogridd uninstall",
  },
  {
    id: "linux",
    label: "Linux",
    shell: "a terminal",
    rights: "The installer asks for your password when it needs it. A new Alpine has no curl: start with apk add curl, as root.",
    stop: "iogridd stop",
    remove: "iogridd uninstall",
  },
  {
    id: "win",
    label: "Windows",
    shell: "PowerShell",
    rights: "Windows asks once whether the installer may make changes.",
    // Both in a PowerShell that runs as administrator.
    stop: "sc.exe stop iogridd",
    remove: '& "$env:ProgramFiles\\iogrid\\iogridd.exe" uninstall',
  },
];

/** Where this installation is: siteUrl() and apiUrl() of lib/hosts.ts. */
export interface Installation {
  site: string;
  api: string;
}

/** The server that the installer and the program use when nobody names one. */
const DEFAULT_API = "https://api.iogrid.org";

/**
 * The install command. With a token it installs, pairs and starts; without one
 * it updates a machine that is paired already. Another installation than
 * iogrid.org names its own server: only that one knows the token.
 */
export function installCommand(
  system: SystemId,
  { site, api }: Installation,
  token?: string,
): string {
  const settings: [name: string, value: string][] = [];
  if (api !== DEFAULT_API) settings.push(["IOGRID_COORDINATOR_URL", api]);
  if (token) settings.push(["IOGRID_PAIR_CODE", token]);
  if (system === "win") {
    const env = settings.map(([name, value]) => `$env:${name}='${value}'; `);
    return `${env.join("")}iwr -useb ${site}/install/win | iex`;
  }
  const env = settings.map(([name, value]) => `${name}=${value} `);
  return `curl -fsSL ${site}/install/${system} | ${env.join("")}sh`;
}

const loadImage = (folder: string, name: string) =>
  `file=${name}-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/').tar.gz && ` +
  `curl -fL --remote-name-all "${folder}$file" "${folder}$file.sha256" && ` +
  'sha256sum -c "$file.sha256" && docker load -i "$file"';

/** ioGrid in Docker or Podman, each step one line: what installer/README.md says. The images are in `folder`. */
export function containerCommands(folder: string, { api }: Pick<Installation, "api">) {
  const server = api === DEFAULT_API ? "" : `-e IOGRID_COORDINATOR_URL=${api} `;
  return {
    load: loadImage(folder, "iogrid-container"),
    start:
      'docker run -d --name iogrid --hostname "$(hostname)" --restart unless-stopped ' +
      "--read-only --cap-drop ALL --cap-add NET_ADMIN --device /dev/net/tun " +
      "--sysctl net.ipv4.ip_forward=1 -p 51820:51820/udp -v iogrid:/var/lib/iogrid " +
      `-e IOGRID_SHARE_CONNECTION=yes ${server}localhost/iogrid`,
    connect: "docker exec -it iogrid iogridd pair",
  };
}

/** The same for the VPN alone, whose network other containers use. */
export const vpnContainerCommands = (folder: string) => ({
  load: loadImage(folder, "iogrid-vpn-container"),
  start:
    "docker run -d --name vpn --restart unless-stopped --read-only " +
    "--cap-drop ALL --cap-add NET_ADMIN --device /dev/net/tun " +
    "-e IOGRID_VPN_PLACE=de -v iogrid-vpn:/var/lib/iogrid-vpn localhost/iogrid-vpn",
});

/** The system of a browser, or null for a phone and anything unknown. */
export function detectSystem(userAgent: string): SystemId | null {
  const ua = userAgent.toLowerCase();
  if (/android|iphone|ipad|ipod|mobile|cros/.test(ua)) return null;
  if (/windows/.test(ua)) return "win";
  if (/mac os x|macintosh/.test(ua)) return "mac";
  if (/linux|x11/.test(ua)) return "linux";
  return null;
}
