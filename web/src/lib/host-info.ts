import type { HostInfo } from "@/lib/types";

const PLATFORMS: Record<string, string> = {
  PLATFORM_MACOS: "macOS",
  PLATFORM_LINUX: "Linux",
  PLATFORM_WINDOWS: "Windows",
};

const ARCHITECTURES: Record<string, string> = {
  ARCHITECTURE_ARM64: "arm64",
  ARCHITECTURE_AMD64: "amd64",
};

/**
 * Two short lines: the system, and the hardware. What is not known is left out, and so
 * is a line with nothing in it: nobody has to read "Unknown" (#318).
 */
export function hostInfoLines(host: HostInfo | null | undefined): string[] {
  if (!host) return [];
  const cores = host.cpuLogicalCores ?? 0;
  const gb = Math.round(Number(host.totalMemoryMib ?? 0) / 1024);
  const lines = [
    [
      host.osVersion || PLATFORMS[host.platform ?? ""],
      ARCHITECTURES[host.architecture ?? ""],
      host.daemonVersion && `iogrid ${host.daemonVersion}`,
    ],
    [
      host.cpuModel,
      cores > 0 && `${cores} ${cores === 1 ? "processor" : "processors"}`,
      gb > 0 && `${gb} GB memory`,
    ],
  ];
  return lines.map((l) => l.filter(Boolean).join(" · ")).filter(Boolean);
}
