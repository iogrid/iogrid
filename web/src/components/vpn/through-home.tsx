"use client";

import * as React from "react";

import { Place } from "@/components/phones/place";
import { Button, ButtonLink, Choice, Choices, CodeLine, Details, Head, HomeDrawing, Input, PLACES, Row, Rows, Section, Sheet, Steps, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { formatWhen } from "@/lib/format";
import { why } from "@/lib/phones";
import { useAfter } from "@/lib/use-after";
import { useFresh } from "@/lib/use-while-seen";
import { amountOf, isWhereNotOffered, thisDevice, VPN_HOME, whyNoFile, type Kind, type VpnComputer, type VpnDevice, type VpnHome } from "@/lib/vpn";
import { mainDevice, newDay, TAKE_AWAY, wayOf, wordsOf } from "@/lib/vpn-ways";

const DEVICES = `${VPN_HOME}/devices`;
/** The file has reached the browser by then, and the new device stands in the list. */
const ASK_AGAIN_MS = 2_500;

const BACK = { href: PLACES.home, word: "Home" };

/** /use/vpn. Websites see the home of whoever uses it, and it costs nothing. */
export function ThroughHome() {
  const { value, failed, ask } = useFresh<VpnHome>(VPN_HOME);
  // Both only the browser knows, so the first picture is without them.
  const [here, setHere] = React.useState<{ kind: Kind | null; abroad: boolean }>();
  const countries = value?.not_offered_in;
  React.useEffect(() => {
    if (value) setHere({ kind: thisDevice(), abroad: isWhereNotOffered(countries ?? []) });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the list changes with a new version only
  }, [!value]);

  if (!value || !here) {
    return (
      <Place>
        <Head tone="night" back={BACK} title="My iPhone, through my own home" lead={failed ? undefined : "One moment."} picture={<HomeDrawing />}>
          {failed ? (
            <div role="alert" style={{ marginTop: 14 }}>
              <p>We cannot reach ioGrid. We try again by ourselves.</p>
            </div>
          ) : null}
        </Head>
      </Place>
    );
  }
  return <Place>{pageOf(value, here, ask)}</Place>;
}

/** Why the VPN over the computers of others is stopped. What this page is about goes on: it is their own computer. */
const Stopped = ({ reason, stopped_at }: { reason: string; stopped_at: string }) => (
  <div role="status" style={{ marginTop: 14 }}>
    <p>
      <b>We have stopped your VPN over the computers of others</b> ({formatWhen(stopped_at)}). The reason: {/[.!?]$/.test(reason) ? reason : `${reason}.`}
    </p>
    <p>Through your own computer at home you can still go. Questions? Write to support@iogrid.org.</p>
  </div>
);

function pageOf(vpn: VpnHome, { kind, abroad }: { kind: Kind | null; abroad: boolean }, ask: () => void) {
  const devices = vpn.devices ?? [];
  const mine = devices.length > 0 ? <Mine vpn={vpn} devices={devices} again={ask} /> : null;
  const stopped = vpn.stopped ? <Stopped {...vpn.stopped} /> : null;
  if (!vpn.on) {
    return (
      <Head tone="night" back={BACK} title="This is not open yet." lead="Your iPhone will go into the internet through your own computer at home, wherever you are." picture={<HomeDrawing />}>
        {stopped}
        <div className="row acts1">
          <ButtonLink look="line" href="/soon/vpn">
            Tell me when
          </ButtonLink>
        </div>
      </Head>
    );
  }
  const computers = vpn.computers ?? [];
  const may = computers.filter((c) => c.offered);
  if (abroad || (computers.length > 0 && may.length === 0)) {
    return (
      <>
        <Head
          tone="night"
          back={BACK}
          title={abroad ? "We do not offer the VPN where you are." : "We do not offer the VPN where your computer is."}
          lead="In some countries the law forbids it or asks for a permit, and we do not know enough to say that it is fine there."
          picture={<HomeDrawing />}
        >
          {stopped}
        </Head>
        {mine}
      </>
    );
  }
  const main = mainDevice(devices, vpn);
  if (computers.length === 0) {
    const says = main && wordsOf(main, vpn);
    return (
      <>
        <Head
          tone="night"
          back={BACK}
          title={says?.title ?? "First connect a computer at home."}
          lead={says?.lead ?? "Windows, Linux or Mac. Your iPhone then goes into the internet through it, wherever you are, and it costs nothing."}
          picture={<HomeDrawing />}
        >
          {stopped}
          <div className="row acts1">
            <ButtonLink href="/macs/new">Connect a computer</ButtonLink>
          </div>
        </Head>
        {mine}
      </>
    );
  }
  const ready = may.filter((c) => c.yes);
  const way = main && wayOf(main, vpn);
  const says = main ? wordsOf(main, vpn) : first(may);
  // Whoever has a device has said yes before: they are asked only where a computer is awake without it.
  const asks = may.filter((c) => !c.yes && (main ? c.there && (ready.length === 0 || (way === "shut" && c.id === main.computer)) : ready.length === 0));
  return (
    <>
      <Head
        tone="night"
        back={BACK}
        on={way === "now"}
        title={says.title}
        lead={says.lead ?? "Websites see your home, wherever you are. Through your own computer it costs nothing."}
        picture={<HomeDrawing />}
      >
        {stopped}
      </Head>
      {asks.length > 0 ? <SayYes computers={asks} /> : null}
      {ready.length > 0 ? <Add computers={ready} kind={kind} most={vpn.gb_a_day ?? 0} again={ask} /> : null}
      {mine}
      <GoodToKnow most={vpn.gb_a_day ?? 0} />
    </>
  );
}

/** What the page says before there is a device. */
function first(computers: VpnComputer[]): { title: string; lead?: string } {
  const ready = computers.find((c) => c.yes);
  if (ready) return { title: `${ready.name} is ready.` };
  const only = "only the computer itself can say it, so nobody else can do it for you.";
  if (computers.some((c) => c.there)) return { title: "Say yes at your computer.", lead: `O${only.slice(1)}` };
  return { title: computers.length > 1 ? "Your computers are asleep." : `${computers[0]!.name} is asleep.`, lead: `Wake it first. Then say yes at it: ${only}` };
}

/** What to do at a computer that is awake. */
const AT_IT: Record<VpnComputer["system"], { do: string; line?: string }> = {
  mac: { do: "Press the ioGrid sign at the top of its screen, then “Choose what this Mac does for others”." },
  // The program is not on the search path there, and only an administrator reaches its folder.
  windows: { do: "On it, open PowerShell as administrator and run this line:", line: '& "$env:ProgramFiles\\iogrid\\iogridd.exe" configure --own-devices yes' },
  linux: { do: "Run this line on it:", line: "iogridd configure --own-devices yes" },
  "": { do: "Run this line on it:", line: "iogridd configure --own-devices yes" },
};

/** At which computer, and what to press there. */
function SayYes({ computers }: { computers: VpnComputer[] }) {
  return (
    <Section title="At one of your computers">
      <Rows label="Computers">
        {computers.map((c) => {
          const { do: what, line } = AT_IT[c.system] ?? AT_IT[""];
          return (
            <Row key={c.id} title={c.name} more={c.there ? what : "It is silent. Is it on, and awake?"}>
              {c.there && line ? <CodeLine>{line}</CodeLine> : null}
            </Row>
          );
        })}
      </Rows>
      <p className="small soft" style={{ marginTop: 14 }}>
        This page goes on by itself when it is done.
      </p>
    </Section>
  );
}

const ON_IT = ["Get the file", "Install it in Settings", "Open any website"];

/**
 * The settings file for the device that somebody holds in the hand. A computer never goes out through itself: all
 * would go to us and back for nothing, and the way of its own program with it. A browser cannot tell whether the
 * Mac under it is the one at home, so there it is asked first.
 */
function Add({ computers: ready, kind, most, again }: { computers: VpnComputer[]; kind: Kind | null; most: number; again: () => void }) {
  const [name, setName] = React.useState(kind ? `My ${kind}` : "");
  const [computer, setComputer] = React.useState<string>();
  const [mistake, setMistake] = React.useState<string>();
  const [got, setGot] = React.useState(false);
  const [another, setAnother] = React.useState(false);
  const after = useAfter();
  const maybeThis = kind === "Mac" ? ready.filter((c) => c.system === "mac" || c.system === "") : [];
  const itself = maybeThis.map((c) => c.name).join(" or ");
  const computers = another ? ready : ready.filter((c) => !maybeThis.includes(c));
  const taken = computers.find((c) => c.id === computer) ?? computers[0];

  React.useEffect(() => {
    const look = () => {
      setMistake(whyNoFile(window.location.hash));
      if (window.location.hash) window.history.replaceState(null, "", window.location.pathname);
    };
    look();
    window.addEventListener("hashchange", look);
    return () => window.removeEventListener("hashchange", look);
  }, []);

  if (!kind) {
    return (
      <Section title="Add an iPhone, iPad or Mac">
        <p style={{ marginTop: 6, maxWidth: "42rem" }}>Open this page on the iPhone, iPad or Mac itself, and sign in there. It gets its own settings file. Windows and Android do not know such a file.</p>
      </Section>
    );
  }
  if (!taken) {
    return (
      <Section title="Now add your iPhone or iPad">
        <p style={{ marginTop: 6, maxWidth: "42rem" }}>
          Open this page on it, and sign in there. It gets its own settings file. {itself} is the computer at home, and never goes out through itself.
        </p>
        {mistake ? <p role="alert" className="mistake">{mistake}</p> : null}
        <p style={{ marginTop: 16 }}>
          <Button look="line" onClick={() => setAnother(true)}>
            This is another Mac
          </Button>
        </p>
      </Section>
    );
  }
  return (
    <Section title={`Add this ${kind}`}>
      <Steps steps={ON_IT} now={got ? 1 : 0} />
      {/* A form and a change of page: an iPhone takes such a file in no other way. */}
      <form
        method="post"
        action={DEVICES}
        style={{ margin: "18px 0 0", maxWidth: "28rem" }}
        onSubmit={(e) => {
          if (!name.trim()) {
            e.preventDefault();
            return setMistake("Give it a name first.");
          }
          setMistake(undefined);
          setGot(true);
          after(ASK_AGAIN_MS, again);
        }}
      >
        <Input label="What is it called?" name="name" value={name} maxLength={60} autoComplete="off" mistake={mistake} onChange={(e) => setName(e.target.value)} />
        {computers.length > 1 ? (
          <Choices label="Through which computer?">
            {computers.map((c) => (
              <Choice key={c.id} name="computer" value={c.id} title={c.name} checked={c === taken} onChange={() => setComputer(c.id)} />
            ))}
          </Choices>
        ) : (
          <input type="hidden" name="computer" value={taken.id} />
        )}
        {itself ? (
          <p className="small soft" style={{ marginTop: 14 }}>
            {another ? `Not on ${itself}: ` : `${itself} is not offered here: `}a computer never goes out through itself.{" "}
            {another ? null : (
              <Button look="word" onClick={() => setAnother(true)}>
                This is another Mac
              </Button>
            )}
          </p>
        ) : null}
        <p style={{ marginTop: 16 }}>
          <Button type="submit" look={got ? "line" : "full"}>
            {got ? "Get another file" : "Get the settings file"}
          </Button>
        </p>
        <p style={{ marginTop: 12 }}>Everything passes our server. It sees the names of the websites, and writes none of them down.</p>
      </form>
      {got ? (
        <div role="status" style={{ marginTop: 18, maxWidth: "42rem" }}>
          <p>
            <b>Now install it.</b>{" "}
            {kind === "Mac"
              ? "Open the file. Then open System Settings: it shows the profile that you have loaded. Press Install."
              : "Press “Allow”. Then open Settings: at the top it says “Profile Downloaded”. Press it, then “Install”."}{" "}
            It says “Not signed”: that means only that Apple has not looked at it.
          </p>
        </div>
      ) : (
        <p className="small soft" style={{ marginTop: 14, maxWidth: "42rem" }}>
          {spent(most)} The file has a key for this one {kind}, and you get it once. Give it to nobody: whoever has it uses your internet.
        </p>
      )}
    </Section>
  );
}

/** Somebody has to know it before they put the file on their phone. */
const spent = (most: number) => `Each device has ${most} GB a day. When they are used up, it has no internet until a new day begins at ${newDay()}.`;

function usedOf(d: VpnDevice, vpn: VpnHome) {
  const { none } = wordsOf(d, vpn);
  return (
    <>
      {none ? <b>No internet now: {none}. </b> : null}
      Through {d.computer_name}. {d.used_at ? `Last used ${formatWhen(d.used_at)}.` : "Not used yet."} {amountOf(d.today)} of {vpn.gb_a_day ?? 0} GB today.
    </>
  );
}

function Mine({ vpn, devices, again }: { vpn: VpnHome; devices: VpnDevice[]; again: () => void }) {
  const say = useSay();
  const [asks, setAsks] = React.useState<VpnDevice>();
  const [busy, setBusy] = React.useState<string>();
  // The words stay while the sheet closes.
  const last = React.useRef<VpnDevice>();
  if (asks) last.current = asks;
  const end = async (d: VpnDevice) => {
    setAsks(undefined);
    setBusy(d.id);
    try {
      await browserApi().del(`${DEVICES}/${d.id}`);
      say(`${d.name} does not go through your home any more.`);
    } catch (e) {
      say(`${d.name} is not ended. ${why(e)}`);
    }
    setBusy(undefined);
    again();
  };
  return (
    <Section title="My devices">
      <Rows label="Devices">
        {devices.map((d) => (
          <Row key={d.id} title={d.name} more={usedOf(d, vpn)}>
            <Button small look="line" about={d.name} busy={busy === d.id} onClick={() => setAsks(d)}>
              End it
            </Button>
          </Row>
        ))}
      </Rows>
      <Sheet open={!!asks} title={`End ${last.current?.name ?? ""}?`} onClose={() => setAsks(undefined)}>
        <p>
          Its key stops at once. The device then has no internet until you {TAKE_AWAY}.
        </p>
        <div className="row" style={{ marginTop: 22 }}>
          <Button onClick={() => setAsks(undefined)}>Keep it</Button>
          <Button look="line" onClick={() => void end(last.current!)}>
            End it
          </Button>
        </div>
      </Sheet>
    </Section>
  );
}

const GoodToKnow = ({ most }: { most: number }) => (
  <Section title="Good to know">
    <div className="mt-6">
      <Details title="What if my computer sleeps?">
        <p>Then the device has no internet. Wake the computer, or {TAKE_AWAY}.</p>
      </Details>
      <Details title={`What if the ${most} GB of a day are used up?`}>
        <p>Then the device has no internet until a new day begins, at {newDay()}. To have it before that, {TAKE_AWAY}. A device that you add after you have ended another one today goes on with what that one had left.</p>
      </Details>
      <Details title="What goes through it?">
        <p>Websites and most apps. Some calls and games need a way that it does not have yet, and may not work.</p>
      </Details>
      <Details title="Can it reach what else is in my home?">
        <p>No. The program on your computer lets nothing through to your router, your other devices or a mail server.</p>
      </Details>
      <Details title="What does ioGrid see?">
        <p>
          Everything passes our server. While it does, the server sees which websites and apps your device connects to. It writes none of them down. What a website locks with https stays locked for us as well.
        </p>
        <p>We keep the name that you gave the device, when it was last used, and how much went through it today. When you end the device, that is deleted, and the amount when the day is over.</p>
        <p>The internet provider at your home sees what it sees when you are at home. Our program on your computer writes it down nowhere either.</p>
      </Details>
      <Details title="Who else can use it?">
        <p>Nobody. Only devices that you add here, and only through your own computers.</p>
      </Details>
    </div>
  </Section>
);
