"use client";

import * as React from "react";

import { AppSign, Button, ButtonLink, Row, Rows, Section, Sheet, Still, useSay } from "@/design";
import { endLink, endVisit, opened, showOf, standing, type ShownLink, type ShownLinks } from "@/lib/links";
import { when, why } from "@/lib/phones";
import { useSettled } from "@/lib/use-settled";

interface Props {
  workspace: string;
  /** Null: nobody has said it yet. */
  shown: ShownLinks | null;
  failed: boolean;
  onChanged(): void;
}

/** The links that show his apps to others: what came of each one, and its end. Nothing stands here while there is none. */
export function Shown({ workspace, shown, failed, onChanged }: Props) {
  const say = useSay();
  const [asks, setAsks] = React.useState<ShownLink>();
  const [busy, setBusy] = React.useState<string>();
  // Under a finger that has just taken one off the list stands the next one.
  const ready = useSettled(shown?.links.map((l) => l.id).join());
  // The words stay while the sheet closes.
  const last = React.useRef<ShownLink>();
  if (asks) last.current = asks;
  const it = last.current;

  if (!shown)
    return failed ? (
      <Section title="Shown to others">
        <p role="status">These links cannot be shown right now. They go on working.</p>
        <p style={{ marginTop: 14 }}>
          <Button look="line" small onClick={onChanged}>
            Try again
          </Button>
        </p>
      </Section>
    ) : null;
  if (shown.links.length === 0) return null;

  const end = async (l: ShownLink, only?: "visit") => {
    setAsks(undefined);
    setBusy(l.id);
    try {
      await (only ? endVisit(workspace, l.id, l.open!.id) : endLink(workspace, l.id));
      say(only ? `${l.app} is closed there. The link still works.` : l.over ? "It is off the list." : `The link to ${l.app} is ended.`);
    } catch (e) {
      say(`${only ? "It is still open there." : "The link is not ended."} ${why(e)}`);
    }
    setBusy(undefined);
    onChanged();
  };
  const links = (label: string, all: ShownLink[]) => (
    <Rows label={label}>
      {all.map((l) => (
        <Row key={l.id} picture={<AppSign name={l.app} os={l.platform} />} title={opened(l, shown.counted_days)} more={standing(l)}>
          <Still ready={ready || !l.over} className="row">
            <ButtonLink look="line" small about={`to ${l.app}`} href={showOf(workspace, l)}>
              Make a new link
            </ButtonLink>
            {l.over && !l.open ? (
              <Button look="word" about={l.app} busy={busy === l.id} onClick={() => void end(l)}>
                Take it off the list
              </Button>
            ) : (
              <Button look="word" about={`the link to ${l.app}`} busy={busy === l.id} onClick={() => setAsks(l)}>
                End it
              </Button>
            )}
          </Still>
        </Row>
      ))}
    </Rows>
  );
  return (
    <Section title="Shown to others">
      {links("Shown to others", shown.links)}
      {failed ? (
        <p role="status" className="small soft" style={{ marginTop: 10 }}>
          This is not the newest state: ioGrid does not answer right now. We keep asking.
        </p>
      ) : null}
      <Sheet open={!!asks} title={it?.open ? `Somebody has ${it.app} open.` : `End the link to ${it?.app}?`} onClose={() => setAsks(undefined)}>
        {it ? (
          <>
            <p>
              The link was made {when(it.created_at)}.{" "}
              {it.open
                ? it.over
                  ? "Whoever has it open is out at once. It cannot be opened again."
                  : "Close it only there, and the link still works for the next one. End the link, and it opens nothing any more, for nobody."
                : "Whoever opens it then reads that it is closed. You can make a new link at any time."}
            </p>
            <div className="row" style={{ marginTop: 22 }}>
              <Button onClick={() => setAsks(undefined)}>Keep it</Button>
              {it.open ? (
                <Button look="line" onClick={() => void end(it, "visit")}>
                  Close it there
                </Button>
              ) : null}
              {it.open && it.over ? null : (
                <Button look="line" onClick={() => void end(it)}>
                  End the link
                </Button>
              )}
            </div>
          </>
        ) : null}
      </Sheet>
    </Section>
  );
}
