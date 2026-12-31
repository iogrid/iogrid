"use client";

import * as React from "react";

import { Row, Rows, Switch, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { useFresh } from "@/lib/use-while-seen";

const PATH = "/api/v1/account/notifications";

/** What identity-svc reads before it sends a mail (its package mails). Whatever is not there is on. */
type Prefs = Record<string, { email?: boolean } | undefined>;

const MAILS = [
  ["computer_ready", "A computer is ready, or did its first work", "One mail for each."],
  ["computer_silent", "A computer of mine is silent", "After an hour, and at most once a week for each."],
  ["grid_low", "My GRID are nearly used up", "While a phone is open, at most once a day."],
  ["opened", "Something I asked for opens", "One mail, on the day it opens."],
] as const;

/** The mails that somebody can do without, each with its switch. The others are about money or about getting in. */
export function MailSwitches() {
  const { value, failed, set } = useFresh<{ prefs: Prefs | null; mails?: boolean }>(PATH);
  const [busy, setBusy] = React.useState(false);
  const say = useSay();
  // Saving writes all of them, so nothing can be saved before they are known.
  const prefs = value ? (value.prefs ?? {}) : null;

  const turn = async (key: string, email: boolean) => {
    if (!prefs || busy) return;
    const next = { ...prefs, [key]: { ...prefs[key], email } };
    setBusy(true);
    set({ ...value, prefs: next });
    try {
      await browserApi().post(PATH, { prefs: next });
      set({ ...value, prefs: next });
    } catch {
      set({ ...value, prefs });
      say("That did not work. Try it again.");
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Rows label="Mails that you can switch off">
        {MAILS.map(([key, title, more]) => (
          <Row key={key} title={title} more={more}>
            {prefs ? <Switch on={prefs[key]?.email !== false} label={title} onSwitch={(on) => void turn(key, on)} /> : null}
          </Row>
        ))}
      </Rows>
      <p className="soft small" style={{ marginTop: 14 }}>
        {failed && !prefs
          ? "What you have chosen cannot be read just now."
          : value && !value.mails
            ? "We send none of these yet. What you choose counts from the first one."
            : "We also write when GRID that you bought are here, and when your GRID are used up while a phone keeps something."}
      </p>
    </>
  );
}
