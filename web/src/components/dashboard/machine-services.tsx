"use client";

import * as React from "react";
import { toast } from "sonner";
import { AskFirst } from "@/components/dashboard/ask-first";
import { MAC_NEEDS } from "@/content/products";
import { browserApi } from "@/lib/api";
import { isOlder, sharesConnection } from "@/lib/machine";
import { stillOn } from "@/lib/running";
import type { MacSays, ProviderRef } from "@/lib/types";

const SERVICES = [
  {
    platform: "ios",
    name: "iPhone",
    work: "builds of iPhone apps and no more iPhones in the browser",
    gb: MAC_NEEDS.withoutXcode.taken,
    on: (p: ProviderRef) => !!p.capabilities?.iosBuildEnabled,
  },
  {
    platform: "android",
    name: "Android",
    work: "builds of Android apps and no more Android phones in the browser",
    gb: MAC_NEEDS.android.taken,
    on: (p: ProviderRef) => !!p.capabilities?.androidBuildEnabled,
  },
] as const;

/**
 * What a Mac does for others, and the way to switch it off from any device. Switching on needs
 * the Mac itself (docs/adr/0011): whoever has only the account cannot let programs of strangers
 * run in the home of its owner. No switch for a machine that hears no such word: its program is
 * older, or nothing is on there, or its owner has set it up by hand.
 */
export function MachineServices({
  provider,
  name,
  says,
  running,
  onChange,
  switches,
}: {
  provider: ProviderRef;
  name: string;
  says?: MacSays | null;
  /** So many builds and phones run on it now. */
  running: number;
  onChange: () => void;
  /** Whether there is a version to update to, see programHasSwitches(). */
  switches: boolean;
}) {
  const heading = React.useId();
  // What he has switched off here, until the Mac reports in without it.
  const [sent, setSent] = React.useState<string[]>([]);
  const open = sent.filter((platform) => SERVICES.some((s) => s.platform === platform && s.on(provider)));
  if (open.length < sent.length) setSent(open);
  if (!says?.hears) return switches && isOlder(provider) ? <Update provider={provider} /> : null;
  const path = `/api/v1/provide/machines/${encodeURIComponent(provider.id?.value ?? "")}/switch-off`;

  return (
    <section aria-labelledby={heading} data-testid="machine-services" className="space-y-2 py-2">
      <h3 id={heading} className="font-semibold">
        What it does for others
      </h3>
      <ul className="divide-y divide-border rounded-md border border-border">
        {SERVICES.map(({ platform, name: service, work, gb, on }) => {
          const goes = says.renews && sent.includes(platform);
          return (
            <li key={platform} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
              <p>
                <span className="font-medium">{service}</span>{" "}
                <span className="text-muted-foreground">
                  {!on(provider) ? "is off" : goes ? "is on and goes off" : "is on"}
                </span>
              </p>
              {on(provider) && !goes ? (
                <AskFirst
                  button="Switch off"
                  label={`Switch off ${service} on ${name}`}
                  title={`Switch off ${service} on ${name}?`}
                  points={[
                    `It gets no more ${work}.`,
                    "A build that runs there goes to its end. An open phone is saved first, and its customer can open it again on another Mac.",
                    `Then the Mac deletes what it has loaded for it, up to ${gb} GB.`,
                    "You can switch it on again only at the Mac itself, and it then prepares itself anew.",
                  ]}
                  yes="Switch it off"
                  doing="Switching off…"
                  no="Keep it on"
                  call={() => browserApi().post(path, { platforms: [platform] })}
                  done={() => {
                    setSent((all) => [...all, platform]);
                    toast.success(`${name} switches ${service} off as soon as no customer needs it there.`);
                    onChange();
                  }}
                />
              ) : null}
            </li>
          );
        })}
        <li className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
          <p>
            <span className="font-medium">Your internet connection</span>{" "}
            <span className="text-muted-foreground">
              {sharesConnection(provider) ? "is shared with customers" : "is off"}
            </span>
          </p>
          <span className="text-muted-foreground">
            {sharesConnection(provider) ? (
              <>
                To stop that, run on the Mac:{" "}
                <code className="font-mono text-xs">sudo iogridd configure --share-connection no</code>
              </>
            ) : (
              "Not open yet"
            )}
          </span>
        </li>
      </ul>
      {says.renews ? (
        <p>It takes over what you have changed when the last customer has ended. {stillOn(running)}</p>
      ) : null}
      {SERVICES.every(({ on }) => on(provider)) ? null : (
        <p className="text-muted-foreground">
          You switch on only at the Mac itself, so that nobody who has got into your account can let
          programs of strangers run there. Click the ioGrid icon at the top of its screen and choose
          “Choose what this Mac does for others”. Without the icon, run there:{" "}
          <code className="font-mono text-xs">iogridd connect</code>
        </p>
      )}
    </section>
  );
}

const INSTALLERS: Record<string, string> = {
  PLATFORM_MACOS: "mac",
  PLATFORM_LINUX: "linux",
};

/** The installer once more. It needs no code on a machine that is in the account. */
function Update({ provider }: { provider: ProviderRef }) {
  const system = INSTALLERS[provider.hostInfo?.platform ?? ""];
  return (
    <p>
      Update it once: the switches for each service come with the new version.
      {system ? (
        <>
          {" "}
          Run there:{" "}
          <code className="break-all font-mono text-xs">
            curl -fsSL {window.location.origin}/install/{system} | sh
          </code>
        </>
      ) : null}
    </p>
  );
}
