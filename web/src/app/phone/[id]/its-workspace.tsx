"use client";

import * as React from "react";

import { Button } from "@/design";
import { ApiError } from "@/lib/api";
import { door } from "@/lib/door";
import { inTime } from "@/lib/in-time";
import { onePhone } from "@/lib/phones";
import { useWorkspace } from "@/lib/use-workspace";

import { Told, Way, Whole } from "./frame";
import { OwnPhone } from "./own-phone";

/** Not in this workspace, or not for this person: then perhaps in the next one. */
const isElsewhere = (e: unknown) => e instanceof ApiError && [403, 404].includes(e.status);

/** Which of these the phone is in. Undefined: in none of them. */
async function find(id: string, all: string[]): Promise<string | undefined> {
  for (const workspace of all) {
    try {
      await inTime(onePhone(workspace, id));
      return workspace;
    } catch (e) {
      if (!isElsewhere(e)) throw e;
    }
  }
  return undefined;
}

/**
 * /phone/<id> alone: somebody has shortened the address, or written it down. The page asks in each of their workspaces, and
 * goes on where the phone is. For the phone of somebody else the answer is the same as for one that is gone.
 */
export function ItsWorkspace({ buildUrl, id }: { buildUrl: string; id: string }) {
  const { all, id: first, error } = useWorkspace();
  const [found, setFound] = React.useState<string>();
  const [failed, setFailed] = React.useState(false);
  // One value for the same list, so that nobody is asked twice.
  const ids = all.map((w) => w.id).join(" ");
  React.useEffect(() => {
    if (!first || found) return; // the new address gives `first` another value
    let gone = false;
    find(id, ids ? ids.split(" ") : [first]).then(
      (workspace) => {
        if (gone) return;
        // The address says it from now on, for a page that is loaded again and for one that is kept.
        if (workspace) window.history.replaceState(window.history.state, "", `${window.location.pathname}?${new URLSearchParams({ workspace })}`);
        setFound(workspace ?? first);
      },
      (e: unknown) => {
        if (gone) return;
        if (e instanceof ApiError && e.status === 401) window.location.assign(door(window.location.pathname));
        else setFailed(true);
      },
    );
    return () => {
      gone = true;
    };
  }, [id, ids, first, found]);

  if (found) return <OwnPhone buildUrl={buildUrl} id={id} workspace={found} />;
  if (failed || error)
    return (
      <Told title="We cannot reach ioGrid." text="Your phone stays as it is. Try it again in a moment.">
        <Button onClick={() => window.location.reload()}>Try again</Button>
      </Told>
    );
  return (
    <Whole of="wait">
      <div className="rise">
        <div className="rl field night">
          <div className="rt">
            <Way />
            <h1 className="rh">Your phone</h1>
            <p role="status" className="note">
              One moment.
            </p>
          </div>
        </div>
      </div>
    </Whole>
  );
}
