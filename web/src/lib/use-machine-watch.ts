"use client";

import * as React from "react";

import { ApiError, browserApi } from "@/lib/api";
import { findMachine, type Baseline, type FoundMachine } from "@/lib/pairing";
import type { GetSchedulingConfigResponse } from "@/lib/types";

/** The list of my machines; the same call as on /provider/schedule. */
export const MACHINES_PATH = "/api/v1/provide/schedule";

export const POLL_MS = 5_000;

export interface IssuedCommand {
  token: string;
  before: Baseline;
  /** When the token expires, on this browser's clock. */
  deadline: number;
}

export interface MachineWatch {
  found: FoundMachine | null;
  /** Why the page stopped looking, or null while it looks. */
  end: "online" | "expired" | "signed-out" | null;
  /** The last request failed; the next one may work. */
  failing: boolean;
}

const START: MachineWatch = { found: null, end: null, failing: false };

/**
 * Asks for the list of my machines until the new one is online, at most every
 * five seconds, not while the page is hidden and not after the token expired.
 */
export function useMachineWatch(issued: IssuedCommand | null): MachineWatch {
  const [state, setState] = React.useState({ issued, watch: START });

  React.useEffect(() => {
    if (!issued) return;

    let current = START;
    let last = Date.now(); // the list was read just before the token was made
    let timer: ReturnType<typeof setTimeout> | undefined;
    let running = false;
    let stopped = false;

    const update = (change: Partial<MachineWatch>) => {
      current = { ...current, ...change };
      if (current.end) stopped = true;
      setState({ issued, watch: current });
    };
    const schedule = () => {
      clearTimeout(timer);
      if (stopped || running || document.hidden) return;
      timer = setTimeout(poll, Math.max(0, last + POLL_MS - Date.now()));
    };
    const poll = async () => {
      running = true;
      last = Date.now();
      let change: Partial<MachineWatch>;
      try {
        const answer =
          await browserApi().get<GetSchedulingConfigResponse>(MACHINES_PATH);
        const found = findMachine(
          answer.providers ?? [],
          issued.before,
          current.found,
        );
        change = {
          found,
          failing: false,
          end: found?.isNew && found.online ? "online" : null,
        };
      } catch (err) {
        change =
          err instanceof ApiError && err.status === 401
            ? { end: "signed-out" }
            : { failing: true };
      }
      running = false;
      if (stopped) return;
      if (!change.end && Date.now() >= issued.deadline) change.end = "expired";
      update(change);
      schedule();
    };

    schedule();
    document.addEventListener("visibilitychange", schedule);
    return () => {
      stopped = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [issued]);

  // What was seen for an earlier command does not count for this one.
  return state.issued === issued ? state.watch : START;
}
