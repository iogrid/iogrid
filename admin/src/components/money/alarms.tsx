"use client";

import * as React from "react";

import { Button, ButtonLink, Trouble } from "@/design";
import { browserApi } from "@/lib/api";
import { isBuild, isUuid } from "@/lib/ids";
import { read, useLook, type Look } from "@/lib/look";
import { ago } from "@/lib/words";

import { Cases, useDone, useSend } from "../cases";
import { pageOfMac } from "../people/find";
import { RefundSheet } from "./refund";

export type Alarm = {
  id: number;
  /** What kind it is, and the build, Mac, owner or payment that it is about. */
  kind?: string;
  reference?: string;
  text: string;
  created_at: string;
  mailed_at?: string;
};

export const useAlarms = () => useLook(() => read<{ alarms: Alarm[] }>("/api/v1/admin/alarms"));

/** billing-svc names no more than these. */
const MOST = 200;

/** What an alarm is about, by the beginning of its kind. The first that fits. */
const ABOUT: [kind: RegExp, about: string][] = [
  [/^ping_/, "A payment through Ping"],
  [/payout|^owner_waits/, "A payout"],
  [/^(old_hold|build_|charge_|close_|slice_)/, "The GRID of a build"],
  [/^(earning|credit_waits)/, "What the owner of a Mac has earned"],
  [/^books_/, "Our books"],
  [/^money_/, "Money that was booked"],
  [/^(event_waits|dead_letter)/, "A message between our services"],
];

const about = (kind = "") => ABOUT.find(([is]) => is.test(kind))?.[1] ?? "Something is not as it should be";

/** The open alarms. Each stays until somebody closes it, also when no mail about it could be sent. */
export function Alarms({ look, now }: { look: Look<{ alarms: Alarm[] }>; now: number }) {
  const done = useDone(look.at);
  const [refund, setRefund] = React.useState<Alarm | null>(null);
  const alarms = look.data?.alarms.filter((a) => !done.hides(String(a.id))) ?? null;
  const close = (alarm: Alarm) => browserApi().post(`/api/v1/admin/alarms/${alarm.id}/close`, {});

  /** Closes it and says so. An alarm that somebody else has closed is closed: that is no mistake. */
  async function end(alarm: Alarm, says: string) {
    await close(alarm);
    done.say(String(alarm.id), says);
    await look.again();
  }

  return (
    <>
      {look.error ? <Trouble>The alarms could not be loaded, so there may be some: {look.error}</Trouble> : null}
      {look.data && look.data.alarms.length >= MOST ? <p className="soft small">Only the {MOST} newest alarms stand here.</p> : null}
      <Cases keys={alarms?.map((a) => String(a.id)) ?? null} done={done}>
        {alarms?.map((alarm) => (
          <One key={alarm.id} alarm={alarm} now={now} end={end} onRefund={() => setRefund(alarm)} />
        ))}
      </Cases>
      <RefundSheet
        build={refund?.reference ?? null}
        onClose={() => setRefund(null)}
        onDone={(says) => {
          const alarm = refund!;
          setRefund(null);
          // The GRID are back. When the alarm does not close, it stays, and says so by standing there.
          end(alarm, says).catch(() => look.again());
        }}
      />
    </>
  );
}

function One({ alarm, now, end, onRefund }: { alarm: Alarm; now: number; end: (a: Alarm, says: string) => Promise<void>; onRefund: () => void }) {
  const { busy, send } = useSend();
  const { kind = "", reference = "" } = alarm;
  const held = (kind === "old_hold" || kind === "build_not_closed") && isBuild(reference);
  const mac = kind === "earning_stays" && isUuid(reference);
  return (
    <li className="case card" data-testid="alarm">
      <h3>{about(kind)}</h3>
      <p className="soft small">
        {ago(alarm.created_at, now)}
        {alarm.mailed_at ? "" : ", not mailed"}
      </p>
      <p style={{ marginTop: 8 }}>{alarm.text}</p>
      <div className="row">
        {held ? (
          <Button small onClick={onRefund}>
            Give the GRID back
          </Button>
        ) : null}
        {mac ? (
          <ButtonLink small href={pageOfMac(reference)}>
            Look at the Mac
          </ButtonLink>
        ) : null}
        <Button small look="line" busy={busy} about={`alarm ${alarm.id}`} onClick={() => void send(() => end(alarm, `Closed: ${about(kind)}.`))}>
          Close
        </Button>
      </div>
    </li>
  );
}
