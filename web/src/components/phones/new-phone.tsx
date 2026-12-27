"use client";

import * as React from "react";
import type { Route } from "next";
import { useRouter } from "next/navigation";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { atMost, Button, Choice, Choices, Decide, Details, Input, Phone as Drawn, short } from "@/design";
import { phoneWindow } from "@/lib/demo/own-window";
import {
  costOfDay,
  firstMinutes,
  goToPhone,
  keepingOne,
  KIND,
  lasts,
  makePhone,
  mostOfDay,
  phonesOf,
  why,
  type Phone,
  type PhoneCost,
  type Phones,
  type Sent,
} from "@/lib/phones";
import { inCents, payAndOpen, useCameBack, useOffer, type Offer } from "@/lib/pay-and-open";
import type { PhoneSize } from "@/lib/phone-size";
import type { Platform } from "@/lib/platform";
import { useWorkspace } from "@/lib/use-workspace";
import { useWallet } from "@/lib/wallet";

import { ChooseApp, noBefore, OnItsWay, useSend, type App } from "./app-form";
import { Place, Whose } from "./place";
import { Sizes } from "./sizes";
import { usePhones } from "./use-phones";

/** As measured on 25 December 2026, from the press to the picture (lib/demo/progress.ts). */
const OPENS: Record<Platform, string> = { android: "Opens in about 30 seconds", ios: "Opens in 2 to 3 minutes" };
const BOTH: Platform[] = ["android", "ios"];
/** What our service calls a phone that nobody has given a name. */
const OWN_NAME: Record<Platform, string> = { android: "My Android phone", ios: "My iPhone" };

/** `from`: he comes from this build, whose app he wants on it. */
export function NewPhone({ from }: { from?: Partial<Sent> }) {
  const { id, error } = useWorkspace();
  if (id) return <New key={id} workspace={id} from={from} />;
  return <Place>{error ? <div className="head"><h1>A new phone</h1><WorkspaceNotice error={error} /></div> : <Wait />}</Place>;
}

const Wait = ({ failed, again }: { failed?: string; again?(): void }) => (
  <section className="head field night">
    <div className="in1">
      <h1>A new phone</h1>
      <p role={failed ? "alert" : "status"} className="lead">
        {failed ?? "One moment."}
      </p>
      {failed ? (
        <div className="row" style={{ marginTop: 22 }}>
          <Button onClick={again}>Try again</Button>
        </div>
      ) : null}
    </div>
  </section>
);

function New({ workspace, from }: { workspace: string; from?: Partial<Sent> }) {
  const { all, failed, again } = usePhones(workspace);
  // A phone that is made here is in the next answer. This page still belongs to the one that he makes.
  const first = React.useRef<Phones>();
  first.current ??= all;
  if (!all || !first.current)
    return (
      <Place>
        <Wait failed={failed} again={again} />
      </Place>
    );
  return <Form workspace={workspace} all={all} from={from} has={first.current.phones.some((p) => p.state !== "deleted")} />;
}

/** What he can do about the money, before he opens it. */
type Pays = { can: "open" } | { can: "buy"; offer: Offer } | { can: "nothing"; why: string };

function paysOf(all: Phones, kind: Platform, cost: PhoneCost | undefined, offer?: Offer): Pays {
  const has = lasts(all.credit, kind, cost);
  if (all.credit?.frozen) return { can: "nothing", why: "Your GRID cannot be used right now. Write to us, and we tell you why." };
  if (!has?.none) return { can: "open" };
  if (offer) return { can: "buy", offer };
  if (has.held) return { can: "nothing", why: "Your GRID are held for what is open now. It opens as soon as they are free." };
  return { can: "nothing", why: "You have no GRID to open it. It is made, and you open it when you have some." };
}

function Form({ workspace, all, has, from }: { workspace: string; all: Phones; has: boolean; from?: Partial<Sent> }) {
  const { platforms } = all;
  const [kind, setKind] = React.useState<Platform>(platforms.includes("android") ? "android" : (platforms[0] ?? "android"));
  const [app, setApp] = React.useState<App>();
  const [name, setName] = React.useState("");
  const [size, setSize] = React.useState<PhoneSize>("normal");
  const [temporary, setTemporary] = React.useState(false);
  const [asked, setAsked] = React.useState(false);
  const [paying, setPaying] = React.useState(false);
  const [mistake, setMistake] = React.useState<string>();
  /** It is made, and only what comes after that has failed: it is not made a second time. */
  const made = React.useRef<Phone>();
  const purchase = React.useRef(crypto.randomUUID());
  const send = useSend(workspace, kind);
  const offer = useOffer(workspace);
  const wallet = useWallet();
  const router = useRouter();
  const names = React.useId();
  useCameBack(() => setPaying(false));
  const { all: apps } = send;
  React.useEffect(() => {
    const its = from?.build_id && apps.find((a) => a.build_id === from.build_id && (!from.artifact || a.artifact === from.artifact));
    if (!its) return;
    setKind(its.platform);
    setApp((chosen) => chosen ?? its);
  }, [apps, from?.build_id, from?.artifact]);

  const cost = all.new_phone?.[kind];
  const pays = paysOf(all, kind, cost, offer);
  const busy = send.busy || paying;
  // Those of the other kind stay out of sight. What he has chosen himself gets a sentence.
  const here = send.all.filter((a) => a.platform === kind);
  const no = send.no ?? (app && noBefore(app, kind, send.most));
  const keeps = !!all.keeps_data?.includes(kind);
  const whole = !!all.whole?.includes(kind);
  /** The phone opens without an app of his, too. */
  const bare = !!all.without_app?.includes(kind);
  const sizes = all.sizes?.[kind];
  const mac = wallet.macs?.find((m) => m.mac && (m.state === "waits" || m.state === "works"));

  const choose = (next?: App) => {
    send.setNo(undefined);
    setAsked(false);
    setMistake(undefined);
    setApp(next);
  };
  const enter = async (phone: Phone) => {
    if (pays.can === "buy") {
      setPaying(true);
      try {
        await payAndOpen(pays.offer, workspace, phone.id, purchase.current);
        return; // the page of Ping comes
      } catch (e) {
        setPaying(false);
        return setMistake(`${phone.name} is made. You could not pay yet: ${why(e)}`);
      }
    }
    if (pays.can === "open" && !goToPhone(workspace, phone.id, false, (own) => phoneWindow("", own))) return;
    wallet.again();
    router.push(phonesOf(workspace) as Route);
  };
  const go = async () => {
    setMistake(undefined);
    if (made.current) return enter(made.current);
    if (no?.file || (!app && !bare)) return setAsked(true);
    await send.send(app, async (sent) => {
      made.current = await makePhone(workspace, { ...(sent ?? { platform: kind }), name: name.trim(), temporary, ...(sizes && { size }) });
    });
    if (made.current) await enter(made.current);
  };

  if (platforms.length === 0)
    return (
      <Place>
        <section className="head field night">
          <div className="in1">
            <h1 tabIndex={-1}>New phones are closed for a moment.</h1>
            <p className="lead" style={{ marginTop: 14 }}>
              {has ? "The ones that you have stay." : "Try again later."}
            </p>
          </div>
        </section>
      </Place>
    );

  const cents = offer && cost && inCents(offer, BigInt(cost.price_per_minute));
  const hours = offer && cost && Number((BigInt(offer.units) * BigInt(offer.shop.unit)) / (costOfDay(cost, 60) || 1n));
  const other = no?.other;
  return (
    <Place decides>
      <section className="head field night">
        <div className="in1">
          <Whose workspace={workspace} />
          <h1 tabIndex={-1}>{has ? "A new phone" : "Which phone?"}</h1>
          <form
            className="two npg"
            onSubmit={(e) => {
              e.preventDefault();
              if (!busy) void go();
            }}
          >
            <div className="npl">
              <fieldset className="kinds" disabled={busy || !!made.current}>
                <legend className="vh">Which phone?</legend>
                {BOTH.map((k) => {
                  const open = platforms.includes(k);
                  return (
                    <label key={k} className="kind">
                      <input
                        type="radio"
                        name="kind"
                        value={k}
                        checked={kind === k}
                        disabled={!open}
                        onChange={() => {
                          setKind(k);
                          send.setNo(undefined);
                        }}
                      />
                      <span>
                        <span className="kp">
                          <Drawn kind={k} state={open ? "open" : "paused"} apps={app && kind === k && !no ? [name.trim() || nameOf(app)] : []} />
                        </span>
                        <b>{KIND[k]}</b>
                        <small>{open ? OPENS[k] : k === "ios" ? "Not open for you yet" : "Closed for a moment"}</small>
                      </span>
                    </label>
                  );
                })}
              </fieldset>
              {sizes ? <Sizes all={sizes} now={size} disabled={busy || !!made.current} onPick={setSize} /> : null}
            </div>
            <div className="npr">
              {platforms.includes("ios") ? null : (
                <div className="refuse" style={{ boxShadow: "none" }}>
                  <p style={{ margin: 0 }}>
                    <b>iPhones are not open for your account yet.</b> <span className="soft">We open them for a few people at a time, because few Macs have the room. Android works today.</span>
                  </p>
                </div>
              )}
              <ChooseApp
                word="Put my app on it"
                hint={!bare ? "A phone needs one app for now." : temporary ? "" : "Or later."}
                kind={kind}
                app={app}
                then={whole ? "goes on it first" : "goes on it"}
                here={here}
                busy={busy || !!made.current}
                no={no}
                instead={
                  <>
                    {other && platforms.includes(other) ? (
                      <Button
                        small
                        look="line"
                        onClick={() => {
                          setKind(other);
                          send.setNo(undefined);
                        }}
                      >
                        Take an {KIND[other]}
                      </Button>
                    ) : null}
                    {bare || !(other && platforms.includes(other)) ? (
                      <Button look="word" onClick={() => choose(undefined)}>
                        {bare ? "Without an app" : "Not this one"}
                      </Button>
                    ) : null}
                  </>
                }
                onApp={choose}
              />
              {asked && !app && !bare ? (
                <p role="alert" className="mistake" style={{ margin: 0 }}>
                  Put your app on it first.
                </p>
              ) : null}
              <Details title="Its name, and how long it stays">
                <div className="plainf">
                  <Input label="Its name" hint="You can change it later." value={name} maxLength={60} autoComplete="off" disabled={busy} placeholder={whole ? OWN_NAME[kind] : "As the app"} onChange={(e) => setName(e.target.value)} />
                  <Choices label="How long shall it be there?">
                    <Choice
                      name={names}
                      value="stays"
                      title="It stays"
                      more={keeps ? "Until you delete it, with all that you do on it." : "Until you delete it. What you do on it is not kept yet."}
                      checked={!temporary}
                      disabled={busy}
                      onChange={() => setTemporary(false)}
                    />
                    <Choice name={names} value="once" title="For one time" more={`It is gone when you pause it${keeps ? ", with all that is on it" : ""}.`} checked={temporary} disabled={busy} onChange={() => setTemporary(true)} />
                  </Choices>
                </div>
              </Details>
              {mac ? (
                <p className="small ownl">
                  <i className="i" aria-hidden="true" />
                  <b>If it opens on {mac.name}, your own Mac, it costs nothing.</b>
                </p>
              ) : null}
              <Decide
                has={
                  !busy && all.credit ? (
                    <>
                      You have <b>{atMost(BigInt(all.credit.balance))} GRID</b>
                    </>
                  ) : null
                }
                then={!busy && cost ? `${short(BigInt(cost.price_per_minute))} a minute, at most ${mostOfDay(cost)} a day` : null}
              >
                {send.busy ? (
                  <OnItsWay share={send.share!} app={app} doing="We make your phone" ready={send.ready} onStop={send.stop} />
                ) : (
                  <Button type="submit" wide busy={paying} aria-describedby={cost ? "price" : undefined}>
                    {pays.can === "buy" ? `Buy for ${pays.offer.price} and open it` : pays.can === "open" ? "Open it" : "Make it"}
                  </Button>
                )}
                {mistake ? (
                  <p role="alert" className="mistake">
                    {mistake}
                  </p>
                ) : null}
              </Decide>
              <div className="gob">
                {pays.can === "nothing" ? <p className="small">{pays.why}</p> : null}
                {cost ? (
                  <p id="price" className="small soft">
                    {pays.can === "buy" ? (
                      <b style={{ color: "var(--fg)" }}>
                        {pays.offer.price} are {pays.offer.grid} GRID{hours && hours > 1 ? `: ${words(hours)} days with an hour each` : ""}.{" "}
                      </b>
                    ) : null}
                    {firstMinutes(cost, cents)} <b>Never more than {mostOfDay(cost)} a day.</b> {keeps ? keepingOne(cost) : null}
                  </p>
                ) : null}
                <p className="small soft">
                  It is {whole ? "a whole phone and stays" : "a phone with this one app, and it stays"} yours until you delete it. It runs on somebody’s Mac: use no passwords there that matter elsewhere.
                </p>
              </div>
            </div>
          </form>
        </div>
      </section>
    </Place>
  );
}

const words = (n: number) => ["", "one", "two", "three", "four", "five", "six"][n] ?? String(n);
const nameOf = (app: App) => (app instanceof File ? app.name : app.artifact).replace(/\.(apk|zip)$/i, "");
