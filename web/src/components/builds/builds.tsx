"use client";

import type { Route } from "next";
import Link from "next/link";
import * as React from "react";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Place, Whose } from "@/components/phones/place";
import { AppSign, Button, ButtonLink, Head, Row, Rows, Section } from "@/design";
import { became, buildsAt, ordered, titleOf, type Ordered } from "@/lib/builds";
import { showOf } from "@/lib/links";
import { listApps, phonesOf, type PhoneApp } from "@/lib/phones";
import { useLate } from "@/lib/use-late";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";

import { Guides } from "./guides";
import { Keys } from "./keys";

const LEAD = "ioGrid builds an app from its code, on a Mac. A tool orders it, with a key.";
/** So many stand there at once. */
const FIRST = 10;

/** What the tools have ordered, and the keys that programs are signed in with. */
export function Builds() {
  const { id, error } = useWorkspace();
  return (
    <Place>
      <Head title="Builds and keys" lead={LEAD} back={{ href: id ? phonesOf(id) : "/phones", word: "My phones" }}>
        {id ? <Whose workspace={id} /> : null}
        {id ? null : error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}
      </Head>
      {id ? <Mine key={id} workspace={id} /> : null}
    </Place>
  );
}

function Mine({ workspace }: { workspace: string }) {
  const { value, failed, ask } = useFresh<{ builds: Ordered[] }>(buildsAt(workspace));
  const late = useLate(!value && !failed);
  const link = useWorkspaceLink();
  const [all, setAll] = React.useState(false);
  /** What goes on a phone. Without an answer there is no button, and everything else stands. */
  const [here, setHere] = React.useState<PhoneApp[]>([]);
  const done = value?.builds.filter((b) => b.results.length > 0).length ?? 0;
  React.useEffect(() => {
    if (done === 0) return;
    let gone = false;
    listApps(workspace).then(({ apps }) => !gone && setHere(apps), () => undefined);
    return () => {
      gone = true;
    };
  }, [workspace, done]);
  const builds = value?.builds ?? [];
  return (
    <>
      <Section title="Builds">
        {!value ? (
          failed ? (
            <>
              <p role="alert">Your builds cannot be shown right now. They are not lost.</p>
              <p style={{ marginTop: 14 }}>
                <Button look="line" small onClick={ask}>
                  Try again
                </Button>
              </p>
            </>
          ) : (
            <p role="status" className="soft">
              {late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
            </p>
          )
        ) : builds.length === 0 ? (
          <Rows>
            <Row title="None yet" more="A finished build stands here and goes on a phone with one press." />
            <Row title="How you order one" more="Make a key below and give it to your tool. Its guide has every line that it needs.">
              <Guides />
            </Row>
          </Rows>
        ) : (
          <>
            <Rows label="Builds">
              {(all ? builds : builds.slice(0, FIRST)).map((b) => {
                const app = here.find((a) => a.build_id === b.id);
                return (
                  <Row
                    key={b.id}
                    picture={<AppSign name={titleOf(b)} os={b.platform} />}
                    title={
                      <Link className="txt" href={link(`/builds/${b.id}`) as Route}>
                        {titleOf(b)}
                      </Link>
                    }
                    more={
                      <>
                        {became(b)} <span className="soft">{ordered(b)}</span>
                      </>
                    }
                  >
                    {app ? (
                      <div className="row">
                        <ButtonLink small look="line" about={titleOf(b)} href={`/phones/new?${new URLSearchParams({ build: app.build_id, file: app.artifact, workspace })}`}>
                          Put it on a phone
                        </ButtonLink>
                        <ButtonLink look="word" about={titleOf(b)} href={showOf(workspace, app)}>
                          Show it to others
                        </ButtonLink>
                      </div>
                    ) : null}
                  </Row>
                );
              })}
            </Rows>
            {builds.length > FIRST && !all ? (
              <p style={{ marginTop: 14 }}>
                <Button look="word" onClick={() => setAll(true)}>
                  Show the {builds.length - FIRST} before them
                </Button>
              </p>
            ) : null}
            {failed ? (
              <p role="status" className="small soft" style={{ marginTop: 10 }}>
                This is not the newest state: ioGrid does not answer right now. We keep asking.
              </p>
            ) : null}
          </>
        )}
      </Section>
      <Keys workspace={workspace} />
    </>
  );
}
