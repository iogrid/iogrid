"use client";

import { ButtonLink, Facts, Progress, Trouble } from "@/design";
import type { Look } from "@/lib/look";
import { count } from "@/lib/words";

import { notHereYet, type Person } from "../asked/people";
import { type MacList, newer, type Programs } from "../macs/macs";
import { forWhom, WAYS } from "../macs/orders";
import type { Balances } from "../money/balances";

/** billing-svc names no more holds than these. */
const MOST_HOLDS = 100;

export interface NowProps {
  programs: Look<Programs>;
  macs: Look<MacList>;
  balances: Look<Balances>;
  everybody: Person[] | null;
}

/** How it goes now, only in numbers that an answer of ours gives. What could not be read is not there. */
export function Now({ programs, macs, balances, everybody }: NowProps) {
  const all = programs.data?.machines;
  const holds = balances.data?.open_holds;
  const phones = holds?.filter((h) => h.phone_id).length ?? 0;
  const or = holds && holds.length >= MOST_HOLDS ? " or more" : "";
  const failed = [programs, macs, balances].map((look) => look.error).find(Boolean);
  return (
    <>
      {failed ? <Trouble>Not all of it could be loaded: {failed}</Trouble> : null}
      <Facts
        facts={[
          all && { name: "Heard in the last 5 minutes", value: `${all.filter((m) => !m.silent).length} of ${count(all.length, "machine")}` },
          macs.data && {
            name: "May work with private apps",
            value: count(macs.data.macs.filter((m) => m.buildCheck?.checked && !m.removedAt).length, "Mac"),
          },
          holds && { name: "Phones that hold GRID", value: `${phones}${or}` },
          holds && { name: "Builds that hold GRID", value: `${holds.length - phones}${or}` },
          balances.data && { name: "Balances that are stopped", value: balances.data.accounts.filter((a) => a.frozen_at).length },
          everybody && { name: "Asked and invited, not here yet", value: notHereYet(everybody).length },
        ]}
      />
    </>
  );
}

/** Which version most of the machines should have, how many have it, and the way to all of it. */
export function version(programs: Programs) {
  const orders = [...(programs.orders ?? [])].sort((a, b) => newer(a.version, b.version));
  const newest = orders[0]?.version ?? Object.keys(programs.versions ?? {}).filter(Boolean).sort(newer)[0];
  return { newest, orders: orders.filter((o) => o.version === newest) };
}

export function VersionNow({ programs }: { programs: Programs }) {
  const { newest, orders } = version(programs);
  const all = programs.machines.length;
  const have = programs.machines.filter((m) => m.version && newest && newer(newest, m.version) >= 0).length;
  const failed = programs.machines.filter((m) => m.state === "failed").length;
  return (
    <>
      {all === 0 ? (
        <p className="soft" style={{ marginTop: 8 }}>
          No machine is here yet.
        </p>
      ) : (
        <>
          <p className="soft" style={{ margin: "8px 0 14px" }}>
            {have} of {count(all, "machine")} {have === 1 ? "has" : "have"} it.{" "}
            {failed ? <b style={{ color: "var(--bad)" }}>{failed} did not take it.</b> : null}
          </p>
          <div style={{ color: "var(--o)" }}>
            <Progress label={`Machines with ${newest}`} value={(have / all) * 100} />
          </div>
        </>
      )}
      {orders.map((o) => (
        <p key={`${o.version} ${o.way}`} className="soft small" style={{ marginTop: 12 }}>
          Ordered for {forWhom(o)}. {WAYS[o.way]}.
        </p>
      ))}
      <p style={{ marginTop: 16 }}>
        <ButtonLink href="/versions" look="line" small>
          Give out a version
        </ButtonLink>
      </p>
    </>
  );
}
