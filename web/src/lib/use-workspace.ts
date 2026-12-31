"use client";

import * as React from "react";
import { useSearchParams } from "next/navigation";

import { LATER } from "@/lib/workspace-words";

export type Workspace = {
  id: string;
  name: string;
  created_at?: string;
  /** The one that is the person's own: what he earns belongs there. At most one. */
  own?: boolean;
};
type Mine = { person?: string; first: string; all: Workspace[] };

/** What the hook says when the address names a workspace of somebody else. */
export const NOT_YOURS = "This workspace is not one of yours.";

let asked: Promise<Mine> | undefined;

/**
 * The workspaces of whoever is signed in, from the server, which makes one when
 * there is none. Kept until the page is loaded again, never in the browser's
 * storage: the next person on this computer would work with them.
 */
function askForWorkspaces(): Promise<Mine> {
  asked ??= (async () => {
    const res = await fetch("/api/customer/workspaces/init", { method: "POST" }).catch(() => Response.error());
    const body = (await res.json().catch(() => ({}))) as {
      person?: string;
      workspace_id?: string;
      workspaces?: Workspace[];
      message?: string;
    };
    if (!res.ok || !body.workspace_id) {
      throw new Error(body.message ?? LATER);
    }
    return { person: body.person, first: body.workspace_id, all: body.workspaces ?? [] };
  })();
  asked.catch(() => (asked = undefined));
  return asked;
}

/** The workspace that the address of the page names (`?workspace=<id>`). */
export function useChosenWorkspace(): string {
  return useSearchParams()?.get("workspace") ?? "";
}

/** Makes an address of this site keep the chosen workspace. */
export function useWorkspaceLink(): (href: string) => string {
  const chosen = useChosenWorkspace();
  return (href) =>
    chosen
      ? `${href}${href.includes("?") ? "&" : "?"}${new URLSearchParams({ workspace: chosen })}`
      : href;
}

/**
 * The workspace that the page is about: the chosen one, else the person's first
 * one. The services check on every call that the person belongs to it.
 */
export function useWorkspace(): {
  id: string | null;
  /** A sentence for the page. */
  error: string | null;
  all: Workspace[];
  /** Whose they are. Somebody else can sign in later in this browser, in another tab. */
  person?: string;
} {
  const chosen = useChosenWorkspace();
  const [mine, setMine] = React.useState<Mine | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  React.useEffect(() => {
    let gone = false;
    askForWorkspaces().then(
      (mine) => !gone && setMine(mine),
      (err: Error) => !gone && setError(err.message),
    );
    return () => {
      gone = true;
    };
  }, []);
  if (!mine) return { id: null, error, all: [] };
  if (chosen && !mine.all.some((w) => w.id === chosen)) {
    return { id: null, error: NOT_YOURS, all: mine.all };
  }
  return { id: chosen || mine.first, error: null, all: mine.all, person: mine.person };
}
