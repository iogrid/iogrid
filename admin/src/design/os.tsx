import * as React from "react";

/**
 * The signs that everybody knows, as on the website (web/src/design/os.tsx): what system a machine has. They belong to
 * others and are not changed. Where each comes from and its licence: web/THIRD_PARTY.md.
 */
const WINDOWS = (
  <svg viewBox="0 0 4875 4875" aria-hidden="true" fill="currentColor">
    <path d="M0 0h2311v2310H0zm2564 0h2311v2311H2564zM0 2564h2311v2311H0zm2564 0h2311v2311H2564" />
  </svg>
);

const APPLE = (
  <svg viewBox="0 0 814 1000" aria-hidden="true" fill="currentColor">
    <path d="M788.1 340.9c-5.8 4.5-108.2 62.2-108.2 190.5 0 148.4 130.3 200.9 134.2 202.2-.6 3.2-20.7 71.9-68.7 141.9-42.8 61.6-87.5 123.1-155.5 123.1s-85.5-39.5-164-39.5c-76.5 0-103.7 40.8-165.9 40.8s-105.6-57-155.5-127C46.7 790.7 0 663 0 541.8c0-194.4 126.4-297.5 250.8-297.5 66.1 0 121.2 43.4 162.7 43.4 39.5 0 101.1-46 176.3-46 28.5 0 130.9 2.6 198.3 99.2zm-234-181.5c31.1-36.9 53.1-88.1 53.1-139.3 0-7.1-.6-14.3-1.9-20.1-50.6 1.9-110.8 33.7-147.1 75.8-28.5 32.4-55.1 83.6-55.1 135.5 0 7.8 1.3 15.6 1.9 18.1 3.2.6 8.4 1.3 13.6 1.3 45.4 0 102.5-30.4 135.5-71.3z" />
  </svg>
);

// eslint-disable-next-line @next/next/no-img-element -- a drawing of 50 KB: one file for all of them
const TUX = <img src="/signs/tux.svg" alt="" width={216} height={256} />;

const SIGN: Record<string, [name: string, sign: React.ReactElement]> = {
  PLATFORM_WINDOWS: ["win", WINDOWS],
  PLATFORM_LINUX: ["linux", TUX],
  PLATFORM_MACOS: ["mac", APPLE],
};

/** One em high. The system stands beside it in words, so it is hidden from a screen reader. Of a machine that has not said what it is, its place stays empty. */
export function OsSign({ platform }: { platform?: string }) {
  const [name, sign] = SIGN[platform ?? ""] ?? [];
  return (
    <span className={`os ${name ?? ""}`} aria-hidden="true">
      {sign}
    </span>
  );
}
