"use client";

import * as React from "react";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Place } from "@/components/phones/place";
import { Button, ButtonLink, Head, Section } from "@/design";
import { became, buildAt, isOver, ordered, shownAt, titleOf, type OneOrdered, type Shown } from "@/lib/builds";
import { formatBytes } from "@/lib/format";
import { LIVE_MS, useFresh } from "@/lib/use-while-seen";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";

import { ToTestFlight } from "./testflight";

/** /builds/<id>: what became of it, the film and the pictures of its tests, and its way to TestFlight. */
export function OneBuild({ id }: { id: string }) {
  const { id: workspace, error } = useWorkspace();
  if (workspace) return <One key={workspace + id} workspace={workspace} id={id} />;
  return (
    <Around title="Your build" lead={error ? undefined : "One moment."}>
      {error ? <WorkspaceNotice error={error} /> : null}
    </Around>
  );
}

function Around({ title, lead, children, below }: { title: string; lead?: string; children?: React.ReactNode; below?: React.ReactNode }) {
  const link = useWorkspaceLink();
  return (
    <Place>
      <Head title={title} lead={lead} live back={{ href: link("/builds"), word: "All builds" }}>
        {children}
      </Head>
      {below}
    </Place>
  );
}

function One({ workspace, id }: { workspace: string; id: string }) {
  const { value: b, failed, ask } = useFresh<OneOrdered>(buildAt(workspace, id), LIVE_MS);
  if (!b)
    return (
      <Around title="Your build" lead={failed ? "We cannot show this build. Perhaps it is not there any more, or ioGrid does not answer right now." : "One moment."}>
        {failed ? <Button onClick={ask}>Try again</Button> : null}
      </Around>
    );
  return (
    <Around
      title={titleOf(b)}
      lead={became(b)}
      below={
        <>
          <Films workspace={workspace} b={b} />
          {b.platform === "ios" && b.status === "succeeded" ? <ToTestFlight workspace={workspace} b={b} /> : null}
        </>
      }
    >
      <p className="soft" style={{ marginTop: 10 }}>
        {ordered(b)}
      </p>
      {failed ? (
        <p role="status" className="small soft" style={{ marginTop: 10 }}>
          This is not the newest state: ioGrid does not answer right now. We keep asking.
        </p>
      ) : null}
    </Around>
  );
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long" });

function Films({ workspace, b }: { workspace: string; b: OneOrdered }) {
  const films = b.shown.filter((f) => f.type === "video/mp4");
  const pictures = b.shown.filter((f) => f.type === "image/png");
  if (b.shown.length === 0)
    return isOver(b) ? (
      <Section title="Film and pictures">
        <p className="soft" style={{ marginTop: 10, maxWidth: "42rem" }}>
          None are here. When you order a build with <code>--test</code>, the simulator is filmed while your tests run, and you see the film here, also when a test fails.
        </p>
      </Section>
    ) : null;
  return (
    <Section title={films.length > 0 ? "The film" : "Pictures"}>
      <p className="soft" style={{ margin: "6px 0 18px", maxWidth: "42rem" }}>
        Only members of this account see {b.shown.length === 1 ? "it" : "them"}
        {b.shown_until ? `, until ${day(b.shown_until)}` : ""}.
      </p>
      {films.map((f) => (
        <Film key={f.name} at={shownAt(workspace, b.id, f.name)} f={f} />
      ))}
      {pictures.length > 0 ? (
        <ul className="grid list-none grid-cols-2 gap-4 p-0 sm:grid-cols-3 lg:grid-cols-4" aria-label="Pictures" style={{ marginTop: films.length > 0 ? 28 : 0 }}>
          {pictures.map((f) => {
            const name = f.name.replace(/\.png$/i, "");
            return (
              <li key={f.name}>
                <a href={shownAt(workspace, b.id, f.name)} target="_blank" rel="noreferrer">
                  {/* eslint-disable-next-line @next/next/no-img-element -- it is behind the sign-in: the optimizer of Next.js cannot load it */}
                  <img src={shownAt(workspace, b.id, f.name)} alt={`Picture “${name}”`} loading="lazy" className="block h-auto w-full rounded-lg" />
                </a>
                <span className="small soft" style={{ display: "block", marginTop: 6, overflowWrap: "anywhere" }}>
                  {name}
                </span>
              </li>
            );
          })}
        </ul>
      ) : null}
    </Section>
  );
}

function Film({ at, f }: { at: string; f: Shown }) {
  const [broken, setBroken] = React.useState(false);
  return (
    <figure style={{ margin: "0 0 24px" }}>
      {/* It has no sound, so there is nothing to write below it. */}
      <video
        controls
        playsInline
        preload="metadata"
        src={at}
        aria-label={`Film “${f.name}”`}
        className="block max-w-full rounded-lg"
        style={{ maxHeight: "70vh" }}
        onError={() => setBroken(true)}
        onLoadedMetadata={() => setBroken(false)}
      />
      {broken ? (
        <p role="alert" style={{ marginTop: 10 }}>
          Your browser cannot play this film right now. Load this page again, or save the film.
        </p>
      ) : null}
      <figcaption className="row" style={{ marginTop: 10 }}>
        <ButtonLink look="word" plain href={at} download={f.name} about={f.name}>
          Save it
        </ButtonLink>
        <span className="small soft">
          {f.name}, {formatBytes(f.size_bytes)}
        </span>
      </figcaption>
    </figure>
  );
}
