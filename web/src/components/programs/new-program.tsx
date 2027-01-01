"use client";

import * as React from "react";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { Place, Whose } from "@/components/phones/place";
import { atMost, Button, ButtonLink, Choice, Choices, Decide, Details, Input, OneOf, PLACES, Stepper, Switch } from "@/design";
import { countryOf, grid, isOff, minuteOf, startProgram, why, type ProgramOrder } from "@/lib/programs";
import { useWorkspaceLink } from "@/lib/use-workspace";
import { sumOf, useWallet } from "@/lib/wallet";
import { NotYet, OfWorkspace } from "./programs";
import { usePrograms } from "./use-programs";

/** /programs/new: which image, how big, how safe, and it starts. */
export const NewProgram = () => <OfWorkspace title="Start a program">{(workspace) => <Form key={workspace} workspace={workspace} />}</OfWorkspace>;

/** Processors, with 2 GB of memory for each. */
const SIZES = ["1", "2", "4", "8", "16"] as const;
type Size = (typeof SIZES)[number];
/** Memory of the graphics card, in GB. */
const CARDS = ["0", "8", "16", "24"] as const;
type Card = (typeof CARDS)[number];
/** What is in the price of a card (section 7 of the contract). */
const WITH_CARD: Size = "4";
const MINUTES_OF_DAY = 24 * 60;

function Form({ workspace }: { workspace: string }) {
  const router = useRouter();
  const link = useWorkspaceLink();
  const { off, failed } = usePrograms(workspace);
  const { all: has } = sumOf(useWallet());
  const [image, setImage] = React.useState("");
  const [name, setName] = React.useState("");
  const [size, setSize] = React.useState<Size>("1");
  const [card, setCard] = React.useState<Card>("0");
  const [stays, setStays] = React.useState(true);
  const [hours, setHours] = React.useState(1);
  const [port, setPort] = React.useState("8080");
  const [internet, setInternet] = React.useState(false);
  const [copies, setCopies] = React.useState(1);
  const [within, setWithin] = React.useState(false);
  const [country, setCountry] = React.useState("");
  const [checked, setChecked] = React.useState(false);
  const [words, setWords] = React.useState("");
  const [settings, setSettings] = React.useState<{ name: string; value: string }[]>([]);
  const [asked, setAsked] = React.useState(0);
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  const group = React.useId();
  // The same order sent twice is one program; a changed one is another.
  const once = React.useRef({ order: "", key: "" });

  const order: ProgramOrder = {
    image: image.trim(),
    ...(name.trim() && { name: name.trim() }),
    cpus: Number(size),
    memory_mib: Number(size) * 2_048,
    ...(card !== "0" && { card_memory_mib: Number(card) * 1_024 }),
    ...(stays ? { stays: true, ...(port.trim() && { port: Number(port) }), ...(copies > 1 && { copies }) } : { ends_after_secs: hours * 3_600 }),
    ...(internet && { internet: true }),
    ...(checked && { checked: true }),
    ...(within && country && { country }),
    ...(words.trim() && { arguments: words.split("\n").map((w) => w.trim()).filter(Boolean) }),
    ...(settings.some((s) => s.name) && { settings: Object.fromEntries(settings.filter((s) => s.name).map((s) => [s.name, s.value])) }),
  };
  const wrong = {
    image: !order.image ? "Which image shall run?" : /^https?:/i.test(order.image) || /\s/.test(order.image) ? "Without https:// and without spaces: ghcr.io/example/app:1" : undefined,
    port: stays && port.trim() && !(Number.isInteger(Number(port)) && Number(port) > 0 && Number(port) < 65_536) ? "A number from 1 to 65535." : undefined,
    country: within && !countryOf(country) ? "Two letters of a country, for example DE." : undefined,
    settings: settings.some((s) => s.name && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(s.name)) ? "A name has letters, digits and _, and begins with no digit." : undefined,
  };
  const says = (of: keyof typeof wrong) => (asked ? wrong[of] : undefined);
  // While programs are not open they have no price, here as on /soon/box.
  const minute = (more: Partial<ProgramOrder>) => (off ? "" : ` ${grid(minuteOf({ ...order, copies: 1, ...more }))} GRID a minute.`);
  const price = minuteOf(order);
  const answers = stays && !!port.trim();

  const go = async () => {
    setMistake(undefined);
    if (Object.values(wrong).some(Boolean)) return setAsked((n) => n + 1);
    const text = JSON.stringify(order);
    if (once.current.order !== text) once.current = { order: text, key: crypto.randomUUID() };
    setBusy(true);
    try {
      const made = await startProgram(workspace, order, once.current.key);
      router.push(link(`${PLACES.programs}/${made.id}`) as Route);
    } catch (e) {
      setBusy(false);
      setMistake(isOff(e) ? undefined : why(e));
    }
  };

  return (
    <Place decides>
      <section className="head field night">
        <div className="in1">
          <Whose workspace={workspace} />
          <h1 tabIndex={-1}>Start a program.</h1>
          <p className="lead" style={{ marginTop: 14 }}>
            It runs on somebody’s own computer: Windows, Linux or Mac. ioGrid finds one.
          </p>
          {off ? (
            <div style={{ marginTop: 20, maxWidth: "40rem" }}>
              <NotYet />
            </div>
          ) : null}
          <form
            className="prog"
            noValidate
            onSubmit={(e) => {
              e.preventDefault();
              if (!busy && !off) void go();
            }}
          >
            <div className="side">
              <Input
                label="Its image"
                hint="From a registry that everybody can read."
                placeholder="ghcr.io/example/app:1"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                value={image}
                mistake={says("image")}
                asked={asked}
                onChange={(e) => setImage(e.target.value)}
              />
              <div>
                <p className="q">
                  <span>
                    How big? <small>{`${size} ${size === "1" ? "processor" : "processors"}, ${Number(size) * 2} GB of memory`}</small>
                  </span>
                </p>
                <OneOf label="How many processors" now={size} all={SIZES.map((value) => ({ value, word: value }))} onPick={setSize} />
              </div>
              <div>
                <p className="q">
                  <span>
                    A graphics card? <small>{card === "0" ? "Without one, more computers can run it." : `One with ${card} GB of memory or more.`}</small>
                  </span>
                </p>
                <OneOf
                  label="Memory of the graphics card"
                  now={card}
                  all={CARDS.map((value) => ({ value, word: value === "0" ? "No" : `${value} GB` }))}
                  onPick={(c) => {
                    setCard(c);
                    if (c !== "0" && Number(size) < Number(WITH_CARD)) setSize(WITH_CARD);
                  }}
                />
              </div>
              <div>
                <p className="q">
                  <span>
                    How long? <small>{stays ? "Day and night, until you stop it. When it ends, it begins again." : `It ends by itself, after ${hours === 1 ? "an hour" : `${hours} hours`} at the latest.`}</small>
                  </span>
                </p>
                <OneOf
                  label="How long it runs"
                  now={stays ? "stays" : "ends"}
                  all={[
                    { value: "stays", word: "It stays" },
                    { value: "ends", word: "It ends" },
                  ]}
                  onPick={(v) => {
                    setStays(v === "stays");
                    if (v === "ends") setCopies(1);
                  }}
                />
                {stays ? null : (
                  <div style={{ marginTop: 12 }}>
                    <Stepper small of="hours at most" value={hours} min={1} max={6} onValue={setHours} />
                  </div>
                )}
              </div>
              {stays ? (
                <Input
                  label="Where it takes requests"
                  hint="Its port. Empty: it takes none, and has no address."
                  inputMode="numeric"
                  autoComplete="off"
                  value={port}
                  mistake={says("port")}
                  asked={asked}
                  onChange={(e) => setPort(e.target.value)}
                />
              ) : null}
              <div className="q">
                <span>
                  It needs the internet
                  <small>{internet ? "It runs only where the owner has said yes to the use of his line." : "Off, it has no network at all."}</small>
                </span>
                <Switch on={internet} label="It needs the internet" onSwitch={setInternet} />
              </div>
              <Details title="Its name, settings and arguments" open={asked > 0 && !!wrong.settings}>
                <div className="plainf">
                  <Input label="Its name" value={name} maxLength={60} autoComplete="off" onChange={(e) => setName(e.target.value)} />
                  {settings.map((s, i) => (
                    <div key={i} className="pair">
                      <Input
                        label={`Setting ${i + 1}`}
                        placeholder="NAME"
                        autoComplete="off"
                        value={s.name}
                        onChange={(e) => setSettings((all) => all.map((o, n) => (n === i ? { ...o, name: e.target.value } : o)))}
                      />
                      <Input
                        label="Its value"
                        type="password"
                        autoComplete="off"
                        value={s.value}
                        onChange={(e) => setSettings((all) => all.map((o, n) => (n === i ? { ...o, value: e.target.value } : o)))}
                      />
                    </div>
                  ))}
                  {says("settings") ? (
                    <p role="alert" className="mistake">
                      {wrong.settings}
                    </p>
                  ) : null}
                  <Button look="line" small onClick={() => setSettings((all) => [...all, { name: "", value: "" }])}>
                    {settings.length ? "One more setting" : "Add a setting"}
                  </Button>
                  <label className="lab">
                    <span style={{ display: "block", fontWeight: 600, marginBottom: 8 }}>What it gets at the start, one on each line</span>
                    <textarea className="inp" rows={3} spellCheck={false} value={words} onChange={(e) => setWords(e.target.value)} />
                  </label>
                  <p className="small soft">Only the computer that runs it gets the settings and this. With any of them your program runs only on computers that ioGrid has looked at.</p>
                </div>
              </Details>
            </div>

            <div className="side">
              <div>
                <h2>How safe?</h2>
                <p className="soft" style={{ marginTop: 8 }}>
                  It is somebody’s computer: it can be switched off at any time.
                </p>
                <p className="small soft" style={{ marginTop: 8 }}>
                  No other customer sees your program. The owner of the computer is not shown it, but somebody with full rights on that computer could look into it
                  while it runs: for what is private, take one that ioGrid has looked at. Requests and answers pass through our servers and are not kept. What your
                  program writes is kept there, encrypted, until 7 days after its end.
                </p>
              </div>
              <Choices label="How safe?">
                <Choice
                  name={group}
                  value="one"
                  title="One computer"
                  more={`When it goes off, your program starts anew on another one.${minute({})}`}
                  checked={copies === 1}
                  onChange={() => setCopies(1)}
                />
                <Choice
                  name={group}
                  value="more"
                  title="It goes on when one goes off"
                  more={stays ? `${copies > 1 ? copies : 2} copies run at the same time, each in another home.${minute({ copies: copies > 1 ? copies : 2 })}` : "Only for a program that stays."}
                  checked={copies > 1}
                  disabled={!stays}
                  onChange={() => setCopies(2)}
                />
              </Choices>
              {copies > 1 ? <Stepper small of="copies" value={copies} min={2} max={10} onValue={setCopies} /> : null}
              <Choices label="And also">
                <Choice
                  kind="checkbox"
                  name={`${group}-country`}
                  value="country"
                  title="Only in one country"
                  more="The address of the computer says where it is. It costs the same, and it may wait longer."
                  checked={within}
                  onChange={(e) => setWithin(e.target.checked)}
                />
                {within ? (
                  <Input
                    label="Which country?"
                    hint={countryOf(country) ?? "Two letters, for example DE."}
                    maxLength={2}
                    autoCapitalize="characters"
                    autoComplete="off"
                    value={country}
                    mistake={says("country")}
                    asked={asked}
                    onChange={(e) => setCountry(e.target.value.toUpperCase())}
                  />
                ) : null}
                <Choice
                  kind="checkbox"
                  name={`${group}-checked`}
                  value="checked"
                  title="Only a computer that ioGrid has looked at"
                  more={
                    answers
                      ? "It costs the same, and it may wait longer."
                      : "Without a port only its computer sees that your program runs, and you pay on its word. Choose this to be sure."
                  }
                  checked={checked}
                  onChange={(e) => setChecked(e.target.checked)}
                />
                <Choice
                  kind="checkbox"
                  name={`${group}-data`}
                  value="data"
                  title="A copy of its data"
                  more="Not possible yet. What it keeps is gone with its computer, so write it to a place of yours."
                  checked={false}
                  disabled
                  readOnly
                />
              </Choices>
              <Decide has={has === null ? null : <>You have <b>{atMost(has)} GRID</b></>} then={off ? null : `${grid(price)} GRID a minute`}>
                <Button type="submit" wide busy={busy} disabled={off} aria-describedby={`${group}-price`}>
                  {off ? "Not open yet" : "Start it"}
                </Button>
                {mistake || (failed && !busy) ? (
                  <p role="alert" className="mistake">
                    {mistake ?? failed}
                  </p>
                ) : null}
              </Decide>
              <p id={`${group}-price`} className="small soft">
                {off ? (
                  "What it costs will stand here before you start it. "
                ) : (
                  <>
                    <b style={{ color: "var(--fg)" }}>{grid(price)} GRID a minute</b>
                    {stays ? `, ${grid(price * MINUTES_OF_DAY)} a day` : `, at most ${grid(price * hours * 60)} in all`}.{" "}
                  </>
                )}
                {answers ? "You pay from its first answer on, and only while it answers." : "You pay from the moment it is ready."} To fetch the image costs nothing, and on
                your own computer all of it is free.
              </p>
              <p className="small soft">Someone who tries hard could look into a computer that is his own. Give it no secret that matters elsewhere.</p>
              <p>
                <ButtonLink look="word" href={link(PLACES.programs)}>
                  All my programs
                </ButtonLink>
              </p>
            </div>
          </form>
        </div>
      </section>
    </Place>
  );
}
