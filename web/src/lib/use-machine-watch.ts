"use client";

import * as React from "react";

import { ApiError, browserApi } from "@/lib/api";
import type { PairingState } from "@/lib/types";

export const PAIRING_PATH = "/api/v1/provide/pairing-tokens";

export const POLL_MS = 5_000;
/** A request without an answer is given up after this time. */
export const REQUEST_MS = 8_000;

export interface IssuedCommand {
  /** Names the token when the page asks what became of it. Not a secret. */
  id: string;
  token: string;
  /** When the token expires, on this browser's clock. */
  deadline: number;
}

export interface MachineWatch {
  /** The machine that used the command. */
  machine: { id: string; name: string } | null;
  /** The time of the command is over, whatever the server answers. */
  expired: boolean;
  /** Why the page stopped asking, or null while it asks. */
  end: "online" | "expired" | "signed-out" | null;
  /** The last request failed; the next one may work. */
  failing: boolean;
}

const START: MachineWatch = {
  machine: null,
  expired: false,
  end: null,
  failing: false,
};

/**
 * Asks what became of the command until the machine that used it is online: at
 * most every five seconds, not while the page is hidden, and only once more
 * after the command has expired.
 */
export function useMachineWatch(issued: IssuedCommand | null): MachineWatch {
  const [state, setState] = React.useState({ issued, watch: START });

  React.useEffect(() => {
    if (!issued) return;

    let current = START;
    let last = Date.now();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let request: AbortController | null = null;
    let stopped = false;

    const update = (change: Partial<MachineWatch>) => {
      current = { ...current, ...change };
      if (current.end) stopped = true;
      setState({ issued, watch: current });
    };
    const schedule = () => {
      clearTimeout(timer);
      if (stopped || request || document.hidden) return;
      timer = setTimeout(poll, Math.max(0, last + POLL_MS - Date.now()));
    };
    const poll = async () => {
      last = Date.now();
      const abort = (request = new AbortController());
      const limit = setTimeout(() => abort.abort(), REQUEST_MS);
      let change: Partial<MachineWatch>;
      try {
        const answer = await browserApi().get<PairingState>(
          `${PAIRING_PATH}/${encodeURIComponent(issued.id)}`,
          { signal: abort.signal },
        );
        change = { failing: false };
        if ("machine" in answer) change.machine = answer.machine;
        if (answer.state === "online" || answer.state === "expired") {
          change.end = answer.state;
        }
      } catch (err) {
        change =
          err instanceof ApiError && err.status === 401
            ? { end: "signed-out" }
            : { failing: true };
      }
      clearTimeout(limit);
      request = null;
      if (stopped) return;
      if (!change.end && Date.now() >= issued.deadline) change.end = "expired";
      update(change);
      schedule();
    };
    const expiry = setTimeout(
      () => update({ expired: true }),
      issued.deadline - Date.now(),
    );

    schedule();
    document.addEventListener("visibilitychange", schedule);
    return () => {
      stopped = true;
      request?.abort();
      clearTimeout(timer);
      clearTimeout(expiry);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [issued]);

  // What was seen for an earlier command does not count for this one.
  return state.issued === issued ? state.watch : START;
}
