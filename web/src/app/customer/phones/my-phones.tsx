"use client";

import * as React from "react";
import Link from "next/link";
import { Plus } from "lucide-react";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Button } from "@/components/ui/button";
import { billingOf, bringBack, listPhones, together, wasTemporary, why, type Phone, type Phones } from "@/lib/phones";
import { useWorkspace } from "@/lib/use-workspace";

import { NewPhone } from "./new-phone";
import { PhoneCard } from "./phone-card";

/** So often the page looks again while somebody sees it: a phone starts, stops, and uses tokens. */
const AGAIN = 5_000;

function usePhones(workspace: string) {
  const [all, setAll] = React.useState<Phones>();
  const [failed, setFailed] = React.useState<string>();
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      if (document.visibilityState !== "hidden") {
        try {
          const now = await listPhones(workspace);
          if (gone) return;
          if (!Array.isArray(now.phones)) throw new Error("not a list");
          setAll(now);
          setFailed(undefined);
        } catch (e) {
          if (gone) return;
          setFailed(why(e));
        }
      }
      if (!gone) timer = setTimeout(look, AGAIN);
    };
    // He comes back from the window of a phone.
    const back = () => void look();
    window.addEventListener("focus", back);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      window.removeEventListener("focus", back);
    };
  }, [workspace, asked]);
  /** It is there at once, not only when the next answer is. */
  const add = (made: Phone) => {
    setAll((was) => was && { ...was, phones: [made, ...was.phones.filter((p) => p.id !== made.id)] });
    again();
  };
  return { all, failed, again, add };
}

export function MyPhones() {
  const { id, error } = useWorkspace();
  return id ? <List key={id} workspace={id} /> : <WorkspaceNotice error={error} />;
}

function List({ workspace }: { workspace: string }) {
  const { all, failed, again, add } = usePhones(workspace);
  const [making, setMaking] = React.useState(false);
  const [made, setMade] = React.useState<string>();
  /** The name of a temporary phone that he has just closed. */
  const [gone, setGone] = React.useState<string>();
  if (!all) {
    return failed ? (
      <section role="alert" className="rounded-md border border-border bg-card p-4 text-sm">
        <p>Your phones cannot be shown right now. They are not lost. {failed}</p>
        <Button className="mt-3" variant="outline" onClick={again}>
          Try again
        </Button>
      </section>
    ) : (
      <p role="status" className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground">
        Looking for your phones…
      </p>
    );
  }
  const there = all.phones.filter((p) => p.state !== "deleted");
  const deleted = all.phones.filter((p) => p.state === "deleted");
  const asks = making || there.length === 0;
  const open = there.filter((p) => p.state === "running");
  const all_open = together(there, all.credit, all.together);
  return (
    <div className="max-w-3xl space-y-6">
      {all.platforms.length === 0 ? (
        <p className="rounded-md border border-border bg-card p-4 text-sm">
          New phones are switched off at the moment. {there.length ? "The ones that you have stay here." : "Please try again later."}
        </p>
      ) : asks ? (
        <NewPhone
          workspace={workspace}
          platforms={all.platforms}
          keeps={all.platforms.every((p) => all.keeps_data?.includes(p))}
          whole={all.platforms.filter((p) => all.whole?.includes(p))}
          credit={all.credit}
          costs={all.new_phone}
          onMade={(phone) => {
            setMaking(false);
            setMade(phone.id);
            setGone(undefined);
            add(phone);
          }}
          onClose={there.length ? () => setMaking(false) : undefined}
        />
      ) : (
        <Button size="lg" onClick={() => setMaking(true)}>
          <Plus aria-hidden="true" className="h-4 w-4" /> New phone
        </Button>
      )}
      <p role="status" className={gone ? "rounded-md border border-border bg-card p-4 text-sm" : "sr-only"}>
        {gone && wasTemporary(`“${gone}”`)}
      </p>
      {there.length > 0 && (
        <>
          {all_open && (
            <p className="rounded-md border border-border bg-card p-4 text-sm">
              {all_open.text}
              {all_open.little && (
                <>
                  {" "}
                  <Link href={billingOf(workspace)} className="font-medium underline underline-offset-4">
                    Buy tokens
                  </Link>
                </>
              )}
            </p>
          )}
          <ul aria-label="Phones" className="space-y-4">
            {there.map((p) => (
              <li key={p.id}>
                <PhoneCard
                  workspace={workspace}
                  phone={p}
                  whole={!!all.whole?.includes(p.platform)}
                  credit={all.credit}
                  others={open.some((o) => o.id !== p.id)}
                  isNew={p.id === made}
                  onChanged={again}
                  onGone={() => setGone(p.name)}
                />
              </li>
            ))}
          </ul>
        </>
      )}
      <p role="status" className={failed ? "text-sm text-muted-foreground" : "sr-only"}>
        {failed ? "This is not the newest state: there is no answer right now. The page keeps trying." : ""}
      </p>
      {deleted.length > 0 && <Deleted workspace={workspace} phones={deleted} onChanged={again} />}
    </div>
  );
}

function Deleted({ workspace, phones, onChanged }: { workspace: string; phones: Phone[]; onChanged(): void }) {
  const [failed, setFailed] = React.useState<string>();
  const back = async (id: string) => {
    setFailed(undefined);
    await bringBack(workspace, id).catch((e: unknown) => setFailed(why(e)));
    onChanged();
  };
  return (
    <section aria-labelledby="deleted">
      <h2 id="deleted" className="text-sm font-medium">
        Deleted
      </h2>
      <ul className="mt-2 divide-y divide-border rounded-md border border-border">
        {phones.map((p) => (
          <li key={p.id} className="flex items-center justify-between gap-4 p-3 text-sm">
            <span className="min-w-0">
              <span className="block truncate font-medium">{p.name}</span>
              {p.gone_at && (
                <span className="text-muted-foreground">
                  You can bring it back until {new Date(p.gone_at).toLocaleDateString(undefined, { day: "numeric", month: "long" })}.
                </span>
              )}
            </span>
            <Button variant="outline" aria-label={`Bring back ${p.name}`} onClick={() => void back(p.id)}>
              Bring back
            </Button>
          </li>
        ))}
      </ul>
      {failed && (
        <p role="alert" className="mt-2 text-sm">
          {failed}
        </p>
      )}
    </section>
  );
}
