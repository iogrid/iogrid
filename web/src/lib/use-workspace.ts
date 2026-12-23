"use client";

import * as React from "react";

let asked: Promise<string> | undefined;

/**
 * The id of the workspace of whoever is signed in, from the server, which makes
 * one when there is none. Kept until the page is loaded again, never in the
 * browser's storage: the next person on this computer would work with it.
 */
function askForWorkspace(): Promise<string> {
  asked ??= (async () => {
    const res = await fetch("/api/customer/workspaces/init", { method: "POST" });
    const body = (await res.json().catch(() => ({}))) as {
      workspace_id?: string;
      message?: string;
    };
    if (!res.ok || !body.workspace_id) {
      throw new Error(body.message ?? `HTTP ${res.status}`);
    }
    return body.workspace_id;
  })();
  asked.catch(() => (asked = undefined));
  return asked;
}

export function useWorkspace(): { id: string | null; error: string | null } {
  const [state, setState] = React.useState<{
    id: string | null;
    error: string | null;
  }>({ id: null, error: null });
  React.useEffect(() => {
    let gone = false;
    askForWorkspace().then(
      (id) => !gone && setState({ id, error: null }),
      (err: Error) => !gone && setState({ id: null, error: err.message }),
    );
    return () => {
      gone = true;
    };
  }, []);
  return state;
}
