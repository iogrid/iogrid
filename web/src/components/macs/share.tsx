"use client";

import * as React from "react";

import { ButtonLink, Switch, Tag } from "@/design";
import { LINE_IS_YOURS } from "@/content/products";
import type { HomeMac } from "@/lib/home/answer";
import { countsAs, kind, never, osOf, press } from "@/lib/home/macs";
import { leaves } from "@/lib/machine";
import { useFresh } from "@/lib/use-while-seen";
import { VPN_SHARES, type VpnShares } from "@/lib/vpn";
import { SharedLine } from "@/components/vpn/share";
import type { Pauses } from "@/lib/home/use-pauses";

/**
 * The one switch of a computer: it is shared, or it is not. ioGrid brings the work that it can do. Off is what "Pause" is
 * elsewhere, and on is "Go on": a build goes to its end, an open phone closes, and it can be pressed from any device.
 * Whether a kind of work may run there at all is said at the computer itself (docs/adr/0011).
 */
export function ShareSwitch({ mac, pauses }: { mac: HomeMac; pauses: Pauses }) {
  const it = kind(mac);
  const can = press(mac);
  if (!can && !mac.mac && never(mac)) {
    return (
      <div className="share1">
        <div className="t1">
          <h2>Share this computer</h2>
          <span className="none1" aria-hidden="true" />
        </div>
        <p>
          Customers cannot order anything for a Windows or Linux computer yet, so there is nothing to switch on here. It is connected, and waits for the day.
          {osOf(mac) === "linux" ? " Your yes to their programs you can give already, in ioGrid on the computer itself." : null}
        </p>
        <p>
          <ButtonLink look="word" href="/soon/box">
            Tell me when it can earn
          </ButtonLink>
        </p>
      </div>
    );
  }
  if (!can) return null;
  const on = can === "pause";
  const busy = pauses.busy.includes(mac.id);
  return (
    <div className="share1">
      <div className="t1">
        <h2>{`Share this ${it}`}</h2>
        <Switch on={on} label={`Share ${mac.name}`} aria-busy={busy || undefined} aria-disabled={busy || undefined} onSwitch={(now) => busy || pauses.press([mac], !now)} />
      </div>
      <p>{on ? "ioGrid brings it the work that it can do. You choose nothing more." : "It takes no new work. What it earned stays yours."}</p>
    </div>
  );
}

/** The one thing that needs a yes of its own, because of the country and the contract. */
export function InternetLine({ mac }: { mac: HomeMac }) {
  const { does, hears, only } = mac.about;
  const may = leaves(only, "BANDWIDTH");
  const counts = countsAs(mac);
  const { value: shares, ask: again } = useFresh<VpnShares>(VPN_SHARES);
  const its = shares?.on && !does.connection ? shares.computers?.find((c) => c.id === mac.id) : undefined;
  if (its) {
    return (
      <div className="line1" data-testid="line">
        <SharedLine mac={mac} its={its} month={shares?.month} again={again} />
        {counts ? <p>{counts}</p> : null}
        <p>{LINE_IS_YOURS}</p>
      </div>
    );
  }
  return (
    <div className="line1" data-testid="line">
      <div className="t1">
        <h2>Others may use my internet line</h2>
        <Tag>{does.connection ? "On" : may ? "Not open yet" : "Not on this one"}</Tag>
      </div>
      <p>
        {does.connection ? (
          <>
            On, and it brings nothing yet.
            {hears ? (
              <>
                {" "}
                To stop that, run on it: <code className="break-all">sudo iogridd configure --share-connection no</code>
              </>
            ) : null}
          </>
        ) : may ? (
          "It stays off until you switch it on yourself. The large switch does not change it."
        ) : (
          `This ${kind(mac)} was added for other work, so nobody uses its internet.`
        )}
      </p>
      {counts ? <p>{counts}</p> : null}
      <p>{LINE_IS_YOURS}</p>
    </div>
  );
}
