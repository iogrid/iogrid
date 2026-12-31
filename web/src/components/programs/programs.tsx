"use client";

import * as React from "react";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Place, Whose } from "@/components/phones/place";
import { Button, ButtonLink, Details, Head, PLACES, Row, Rows, Section } from "@/design";
import { doesNow, grid, isOver, minuteOf, nameOf, OFF, sizeOf, type Program } from "@/lib/programs";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { usePrograms } from "./use-programs";

/** What stands on every page about programs while they are not switched on. */
export const NotYet = () => (
  <div className="refuse" role="status" style={{ boxShadow: "none" }}>
    <p style={{ margin: "0 0 14px" }}>
      <b>{OFF}</b> <span className="soft">You see here how it will be, and nothing can be started or paid.</span>
    </p>
    <ButtonLink href="/soon/box" look="line" small about="programs run">
      Tell me when
    </ButtonLink>
  </div>
);

/** For a page about programs: the workspace first, then its content. */
export function OfWorkspace({ title, children }: { title: string; children: (workspace: string) => React.ReactNode }) {
  const { id, error } = useWorkspace();
  if (id) return <>{children(id)}</>;
  return (
    <Place>
      <Head tone="night" title={title} lead={error ? undefined : "One moment."}>
        {error ? <WorkspaceNotice error={error} /> : null}
      </Head>
    </Place>
  );
}

/** /programs: what of mine runs on other people's computers. */
export const Programs = () => <OfWorkspace title="Computers">{(workspace) => <List key={workspace} workspace={workspace} />}</OfWorkspace>;

const costs = (p: Program) => `${p.grid_per_minute || grid(minuteOf(p.order))} GRID a minute`;

function List({ workspace }: { workspace: string }) {
  const { now, off, failed, again } = usePrograms(workspace);
  const link = useWorkspaceLink();
  const live = now?.filter((p) => !isOver(p)) ?? [];
  const over = now?.filter(isOver) ?? [];
  const run = live.filter((p) => p.state === "ready").length;
  const title = !now
    ? "Computers"
    : live.length === 0
      ? "Your program, on somebody’s computer."
      : run === live.length
        ? run === 1
          ? "Your program runs."
          : `${run} programs run.`
        : `${run} of ${live.length} run.`;
  return (
    <Place>
      <Head
        tone="night"
        on={run > 0}
        title={title}
        lead={live.length > 0 ? undefined : failed && !now ? failed : !now ? "One moment." : "Windows, Linux or Mac, with a graphics card if it needs one. It runs for an hour, or stays day and night."}
      >
        <Whose workspace={workspace} />
        <div className="row acts1">
          {failed && !now ? <Button onClick={again}>Try again</Button> : null}
          {now ? (
            <ButtonLink href={link(`${PLACES.programs}/new`)} look={off ? "line" : "full"}>
              {off ? "See how it will be" : "Start a program"}
            </ButtonLink>
          ) : null}
        </div>
        {off ? (
          <div style={{ marginTop: 24, maxWidth: "40rem" }}>
            <NotYet />
          </div>
        ) : null}
      </Head>
      {failed && now ? (
        <Section>
          <p role="alert">{failed} What stands here is from before.</p>
        </Section>
      ) : null}
      {live.length > 0 ? (
        <Section title="They run now">
          <Rows label="They run now">
            {live.map((p) => (
              <One key={p.id} p={p} href={link(`${PLACES.programs}/${p.id}`)} />
            ))}
          </Rows>
        </Section>
      ) : null}
      {over.length > 0 ? (
        <Section title="They are over">
          <Rows label="They are over">
            {over.map((p) => (
              <One key={p.id} p={p} href={link(`${PLACES.programs}/${p.id}`)} />
            ))}
          </Rows>
        </Section>
      ) : null}
      <Section title="Good to know">
        <div style={{ marginTop: 16 }}>
          <Details title="What is an image?">
            Your program with all that it needs, packed into one file that a registry keeps. Docker makes one. Today the registry has to be one that everybody can read.
          </Details>
          <Details title="From a terminal?">
            The ioGrid tool does the same: <code>iogrid up</code> starts a program that stays, <code>iogrid run</code> one that ends by itself. It needs a key for programs, which you get from us. One that you make for builds orders builds and nothing else.
          </Details>
          <Details title="What about my data?">
            A program keeps nothing when it ends or changes the computer. Write what has to stay to a place of yours.
          </Details>
        </div>
      </Section>
    </Place>
  );
}

const One = ({ p, href }: { p: Program; href: string }) => (
  <Row
    mark={isOver(p) ? undefined : "out"}
    title={nameOf(p)}
    more={
      <>
        It {doesNow(p.state)}
        {p.reason ? `: ${p.reason}` : "."} {isOver(p) ? `${p.grid_charged || "0"} GRID in all.` : `${sizeOf(p.order)}, ${costs(p)}.`}
      </>
    }
  >
    <ButtonLink href={href} look="line" small about={nameOf(p)}>
      See it
    </ButtonLink>
  </Row>
);
