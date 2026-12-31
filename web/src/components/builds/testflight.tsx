"use client";

import * as React from "react";

import { Mistake, Question } from "@/components/macs/parts";
import { Button, ButtonLink, Choice, Choices, Details, Input, Progress, Row, Rows, Section, useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import type { OneOrdered } from "@/lib/builds";
import { appleKeyAt, KEY_PLACE, uploadsAt, whyNotToApple, wrongPart, type AppleKey, type Upload } from "@/lib/testflight";
import { useFresh } from "@/lib/use-while-seen";

const CONNECT = "https://appstoreconnect.apple.com/";
/** Apple's file has about 260 letters. */
const LARGEST_FILE = 16_000;

/** The way of a finished app to TestFlight, in the customer's own Apple account (docs/adr/0031-to-the-customers-own-testflight.md). */
export function ToTestFlight({ workspace, b }: { workspace: string; b: OneOrdered }) {
  const [goes, setGoes] = React.useState(false);
  const { value, failed, ask } = useFresh<{ uploads: Upload[] }>(uploadsAt(workspace, b.id), goes ? 5_000 : 30_000);
  const theirs = useFresh<{ key: AppleKey | null }>(appleKeyAt(workspace));
  const [busy, setBusy] = React.useState<string>();
  const [mistake, setMistake] = React.useState<string>();
  const uploads = value?.uploads ?? [];
  const moves = uploads.some((u) => u.state === "uploading");
  React.useEffect(() => setGoes(moves), [moves]);

  const apps = [...new Set([...b.results.filter((r) => /\.ipa$/i.test(r)), ...uploads.map((u) => u.file)])];
  if (apps.length === 0) return null;
  const known = value && theirs.value;
  const key = theirs.value?.key;

  const send = async (file: string) => {
    setBusy(file);
    setMistake(undefined);
    try {
      await browserApi().post(`/api/v1/customer/builds/${b.id}/testflight`, { workspace_id: workspace, file });
    } catch (e) {
      setMistake(whyNotToApple(e));
    }
    setBusy(undefined);
    ask();
  };

  return (
    <Section title="TestFlight">
      <p className="soft" style={{ margin: "6px 0 18px", maxWidth: "42rem" }}>
        ioGrid brings this app to TestFlight in your own Apple account. It goes from us straight to Apple.
      </p>
      {!known ? (
        <p role={failed || theirs.failed ? "alert" : "status"} className="soft">
          {failed || theirs.failed ? "We cannot see right now how it stands. What is on its way goes on, and we keep asking." : "One moment."}
        </p>
      ) : (
        <>
          <Rows label="Apps for TestFlight">
            {apps.map((file) => {
              const u = uploads.find((u) => u.file === file);
              const open = b.results.includes(file) && (!u || u.state === "failed");
              return (
                <Row
                  key={file}
                  title={file}
                  more={
                    <>
                      <span aria-live={u?.state === "uploading" ? "off" : "polite"}>{u ? u.message : key ? "It is not sent yet." : "To send it, give your Apple key first."}</span>
                      {u?.state === "uploading" ? (
                        <span style={{ display: "block", marginTop: 10, maxWidth: "24rem" }}>
                          <Progress label={`Upload of ${file}`} value={u.bytes ? (100 * u.bytes_sent) / u.bytes : 0} />
                        </span>
                      ) : null}
                    </>
                  }
                >
                  {open && key ? (
                    <Button small busy={busy === file} about={file} onClick={() => void send(file)}>
                      {u ? "Send it again" : "Send it to TestFlight"}
                    </Button>
                  ) : u && u.state !== "uploading" ? (
                    <ButtonLink small look="line" plain href={CONNECT} target="_blank" rel="noreferrer">
                      Open App Store Connect
                    </ButtonLink>
                  ) : null}
                </Row>
              );
            })}
          </Rows>
          {mistake ? <Mistake>{mistake}</Mistake> : null}
          {failed ? (
            <p role="status" className="small soft" style={{ marginTop: 10 }}>
              This is not the newest state: ioGrid does not answer right now. We keep asking.
            </p>
          ) : null}
          <TheKey
            workspace={workspace}
            has={key ?? null}
            now={(key) => {
              setMistake(undefined);
              theirs.set({ key });
              ask();
            }}
          />
        </>
      )}
    </Section>
  );
}

const day = (iso: string) => new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" });

/** Which key is there, how to change it, and the form for one. The key itself is never here again once it is sent. */
function TheKey({ workspace, has, now }: { workspace: string; has: AppleKey | null; now: (key: AppleKey | null) => void }) {
  const say = useSay();
  const [other, setOther] = React.useState(false);
  const [asks, setAsks] = React.useState(false);
  return (
    <div style={{ marginTop: 28 }}>
      {has ? (
        <Rows label="Your Apple key">
          <Row title={`Your Apple key ${has.key_id}`} more={`${has.kind === "team" ? "A team key" : "An individual key"}, given on ${day(has.set_at)}. We keep it sealed and show only its ID.`}>
            <div className="row">
              <Button small look="line" aria-expanded={other} onClick={() => setOther(!other)}>
                Give another one
              </Button>
              <Button look="word" onClick={() => setAsks(true)}>
                Delete it
              </Button>
            </div>
          </Row>
        </Rows>
      ) : null}
      {!has || other ? (
        <KeyForm
          workspace={workspace}
          done={(key) => {
            setOther(false);
            now(key);
            say(`Apple takes the key ${key.key_id}. Now you can send your app.`);
          }}
        />
      ) : null}
      <Question
        open={asks}
        title={`Delete the Apple key ${has?.key_id ?? ""}?`}
        points={["We forget it at once, and send no more apps to Apple for this account.", "An upload that goes on right now stops. What Apple has already stays there.", "At Apple the key stays good until you revoke it in App Store Connect."]}
        yes="Delete the key"
        no="Keep it"
        call={() => browserApi().del(appleKeyAt(workspace))}
        done={() => {
          now(null);
          say("The Apple key is deleted.");
        }}
        onClose={() => setAsks(false)}
      />
    </div>
  );
}

const NEEDS_ISSUER = "A team key needs its issuer ID. It stands above the team keys.";

function KeyForm({ workspace, done }: { workspace: string; done: (key: AppleKey) => void }) {
  const [team, setTeam] = React.useState(true);
  const [busy, setBusy] = React.useState(false);
  const [wrong, setWrong] = React.useState<{ part?: string; text: string; asked: number }>();
  const no = (text: string, part?: string) => setWrong((w) => ({ part, text, asked: (w?.asked ?? 0) + 1 }));

  const give = async (form: HTMLFormElement) => {
    const said = new FormData(form);
    const file = (form.elements.namedItem("file") as HTMLInputElement).files?.[0];
    const issuer = String(said.get("issuer") ?? "").trim();
    if (!file?.size || file.size > LARGEST_FILE) return no(wrongPart.private_key, "private_key");
    if (team && !issuer) return no(NEEDS_ISSUER, "issuer_id"); // without it, it would be taken for an individual key
    setBusy(true);
    setWrong(undefined);
    try {
      const { key } = await browserApi().put<{ key: AppleKey }>(KEY_PLACE, {
        workspace_id: workspace,
        key_id: String(said.get("key-id") ?? "").trim(),
        issuer_id: team ? issuer : "",
        private_key: await file.text(),
      });
      form.reset();
      done(key);
    } catch (e) {
      const part = e instanceof ApiError ? (e.said as { field?: string } | undefined)?.field : undefined;
      if (part && part in wrongPart) no(wrongPart[part as keyof typeof wrongPart], part);
      else no(whyNotToApple(e));
    }
    setBusy(false);
  };
  const mistake = (part: string) => (wrong?.part === part ? { mistake: wrong.text, asked: wrong.asked } : {});

  return (
    // `method`: before this page is awake a browser would put what is typed into the address.
    <form
      method="post"
      aria-label="Your Apple key"
      style={{ margin: "24px 0 8px", maxWidth: "30rem" }}
      onSubmit={(e) => {
        e.preventDefault();
        if (!busy) void give(e.currentTarget);
      }}
    >
      <p style={{ marginBottom: 14 }}>
        <b>Your Apple key</b>
      </p>
      <p className="soft" style={{ marginBottom: 14 }}>
        It lets us upload apps to your Apple account, and nothing goes there without it. We keep it sealed, use it only for this, and never show it again. No Mac that builds for you gets it. You can delete it here and revoke it at Apple at any time.
      </p>
      <Details title="Where do I get one?">
        <ul className="dots">
          <li>
            At Apple, in{" "}
            <a className="txt" href={CONNECT} target="_blank" rel="noreferrer">
              App Store Connect
            </a>
            .
          </li>
          <li>
            For a team key, open Users and Access, then Integrations, then App Store Connect API, and make a new key with the role Developer. It is the smallest role that may upload an app. Such a key reaches all apps of your Apple account, and
            only an Admin can make it.
          </li>
          <li>For an individual key, open your own profile there. It may do what you may do, and reaches only the apps that you can see.</li>
          <li>Then load the file of the key. Apple gives it only once.</li>
          <li>To end a key later, choose Revoke Key at the same place.</li>
        </ul>
      </Details>
      <Choices label="Which kind of key is it?" className="mt-3.5">
        <Choice name="kind" value="team" title="A team key" more="From the list of team keys." checked={team} onChange={() => setTeam(true)} />
        <Choice name="kind" value="individual" title="An individual key" more="From your own profile. It has no issuer ID." checked={!team} onChange={() => setTeam(false)} />
      </Choices>
      <div style={{ display: "grid", gap: 16, marginTop: 16 }}>
        {/* No `accept`: an iPhone does not know what a .p8 is, and would not let him choose it. */}
        <Input
          label="The file from Apple"
          hint="Its name ends in .p8."
          name="file"
          type="file"
          className="h-auto py-2.5"
          {...mistake("private_key")}
          onChange={({ target }) => {
            const id = /Key_([A-Z0-9]{8,20})/.exec(target.files?.[0]?.name ?? "")?.[1];
            const field = target.form?.elements.namedItem("key-id") as HTMLInputElement | null;
            if (id && field && !field.value) field.value = id;
          }}
        />
        <Input label="Key ID" hint="Ten letters and digits, from the name of the file." name="key-id" autoComplete="off" autoCapitalize="characters" spellCheck={false} {...mistake("key_id")} />
        {team ? <Input label="Issuer ID" hint="It stands above the team keys in App Store Connect." name="issuer" autoComplete="off" spellCheck={false} {...mistake("issuer_id")} /> : null}
      </div>
      {wrong && !wrong.part ? <Mistake key={wrong.asked}>{wrong.text}</Mistake> : null}
      <p style={{ marginTop: 16 }}>
        <Button type="submit" look="line" busy={busy}>
          Give this key
        </Button>
      </p>
      <p className="small soft" style={{ marginTop: 10 }}>
        We ask Apple first whether it is good, and keep it only then.
      </p>
    </form>
  );
}
