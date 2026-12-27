"use client";

import * as React from "react";

import { CopyLine, Question } from "@/components/macs/parts";
import { Place } from "@/components/phones/place";
import { Button, Details, Head, OneOf, PLACES, Progress, Receipt, Section, Steps, useSay, type Fact } from "@/design";
import { countryOf, doesNow, isOver, nameOf, sizeOf, stepOf, STEPS, stopProgram, type Program } from "@/lib/programs";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { NotYet, OfWorkspace } from "./programs";
import { useLog, useProgram } from "./use-programs";

/** /programs/<id>: what it does now, its address, what it writes and what it costs. */
export const OneProgram = ({ id }: { id: string }) => (
  <OfWorkspace title="Your program">{(workspace) => <One key={workspace + id} workspace={workspace} id={id} />}</OfWorkspace>
);

const when = (at?: string | null) =>
  at ? new Date(at).toLocaleString("en-GB", { day: "numeric", month: "long", hour: "2-digit", minute: "2-digit" }) : undefined;

function One({ workspace, id }: { workspace: string; id: string }) {
  const { now: p, off, failed, again, set } = useProgram(workspace, id);
  const link = useWorkspaceLink();
  const say = useSay();
  const [asks, setAsks] = React.useState(false);
  const back = { href: link(PLACES.programs), word: "All programs" };
  if (!p)
    return (
      <Place>
        <Head tone="night" title="Your program" back={back} lead={off ? undefined : (failed ?? "One moment.")}>
          {off ? <NotYet /> : failed ? <Button onClick={again}>Try again</Button> : null}
        </Head>
      </Place>
    );

  const name = nameOf(p);
  const over = isOver(p);
  const step = stepOf(p);
  const ready = p.copies.filter((c) => c.state === "ready").length;
  const code = p.copies.find((c) => typeof c.exit_code === "number" && c.exit_code >= 0)?.exit_code;
  const { order } = p;
  const facts = [
    ["Image", <span key="i" style={{ overflowWrap: "anywhere" }}>{order.image}</span>],
    ["Size", sizeOf(order)],
    ["How long", order.stays ? "it stays until you stop it. When it ends, it begins again" : order.ends_after_secs ? `at most ${Math.round(order.ends_after_secs / 60)} minutes` : undefined],
    ["Copies", (order.copies ?? 1) > 1 ? `${order.copies}, each in another home` : undefined],
    ["Country", order.country && (countryOf(order.country) ?? order.country)],
    ["Internet", order.internet ? "yes" : "none, it has no network"],
    ["Settings", order.setting_names?.length ? `${order.setting_names.join(", ")}. Nobody can read their values here` : undefined],
    ["Ordered", when(p.created_at)],
    ["Ended", when(p.ended_at)],
    ["Its id", p.id],
  ].flatMap(([n, value]): Fact[] => (value ? [{ name: String(n), value }] : []));

  return (
    <Place>
      <Head
        tone={p.state === "failed" ? "bad" : "night"}
        on={p.state === "ready"}
        live
        back={back}
        title={`${name} ${doesNow(p.state)}.`}
        lead={
          p.reason
            ? p.reason
            : typeof code === "number"
              ? `It ended by itself with the exit code ${code}.`
              : (order.copies ?? 1) > 1 && !over
                ? `${ready} of ${order.copies} copies run, each in another home.`
                : undefined
        }
      >
        {step >= 0 && step < 3 ? (
          <div style={{ marginTop: 22, maxWidth: "34rem" }}>
            <Steps steps={STEPS} now={step} />
            <div style={{ marginTop: 18 }}>
              <Progress label={STEPS[step]!} />
            </div>
          </div>
        ) : null}
        <p className="rate" style={{ marginTop: 18 }}>
          {p.grid_charged || "0"} <small>GRID so far</small>
        </p>
        <p className="what">
          {over ? "Nothing more is taken." : `${p.grid_per_minute} GRID for each minute that it runs. ${step < 3 && step >= 0 ? "It costs nothing before it runs." : ""}`}
        </p>
        {failed ? (
          <p role="alert" style={{ marginTop: 14 }}>
            {failed} What stands here is from before.
          </p>
        ) : null}
        {over ? null : (
          <div className="row acts1">
            <Button look="line" busy={p.state === "stopping"} onClick={() => setAsks(true)}>
              {p.state === "stopping" ? "It ends" : "Stop it"}
            </Button>
          </div>
        )}
      </Head>

      {p.url && !over ? (
        <Section title="Its address">
          <p className="soft" style={{ margin: "10px 0 14px" }}>
            Only who has an API key of yours gets an answer. The key goes into the header, never into the address.
          </p>
          <div className="addr">
            <CopyLine text={p.url} what="Copy the address" small />
          </div>
          <div style={{ marginTop: 18 }}>
            <Details title="Try it in a terminal">
              <div className="addr">
                <CopyLine text={`curl -H "Authorization: Bearer $IOGRID_API_KEY" ${p.url}`} small />
              </div>
            </Details>
          </div>
        </Section>
      ) : null}
      <Log workspace={workspace} p={p} />
      <Section title="What you ordered">
        <Receipt facts={facts} />
      </Section>
      <Question
        open={asks}
        title={`Stop ${name}?`}
        points={[
          "It gets 10 seconds to end by itself.",
          "What it has kept on the computer is deleted there.",
          order.stays ? "Its address answers no more. Starting it again gives it another one." : "It cannot go on later.",
        ]}
        yes="Stop it"
        no="Let it run"
        call={async () => set(await stopProgram(workspace, id))}
        done={() => {
          say(`${name} ends. Nothing more is taken once it is over.`);
          again();
        }}
        onClose={() => setAsks(false)}
      />
    </Place>
  );
}

function Log({ workspace, p }: { workspace: string; p: Program }) {
  const [copy, setCopy] = React.useState(1);
  const { text, failed } = useLog(workspace, p.id, copy, isOver(p));
  const box = React.useRef<HTMLPreElement>(null);
  // It follows what comes, as long as he has not gone up to read.
  const follows = React.useRef(true);
  React.useEffect(() => {
    if (box.current && follows.current) box.current.scrollTop = box.current.scrollHeight;
  }, [text]);
  return (
    <Section title="What it writes">
      {p.copies.length > 1 ? (
        <div className="copies" style={{ marginTop: 14 }}>
          <p className="soft">Which copy?</p>
          <OneOf label="Which copy" now={String(copy)} all={p.copies.map((c) => ({ value: String(c.copy), word: String(c.copy) }))} onPick={(c) => setCopy(Number(c))} />
        </div>
      ) : null}
      {failed ? <p role="alert" style={{ marginTop: 12 }}>We cannot read it just now. We try again.</p> : null}
      {text ? (
        <pre
          ref={box}
          className="plog"
          tabIndex={0}
          aria-label={`What ${nameOf(p)} writes`}
          onScroll={(e) => (follows.current = e.currentTarget.scrollHeight - e.currentTarget.scrollTop - e.currentTarget.clientHeight < 40)}
        >
          {text}
        </pre>
      ) : (
        <p className="soft" style={{ marginTop: 12 }}>
          {isOver(p) ? "It has written nothing." : "Nothing yet. What it writes to its output comes here."}
        </p>
      )}
      <p className="small soft" style={{ marginTop: 10 }}>
        We keep the last megabyte, for 7 days.
      </p>
    </Section>
  );
}
