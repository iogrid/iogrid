"use client";

import * as React from "react";

import { Place } from "@/components/phones/place";
import { Button, ButtonLink, Choice, Choices, CodeLine, Details, Head, HomeDrawing, Input, PLACES, Row, Rows, Section, Sheet, Steps, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { formatWhen } from "@/lib/format";
import { why } from "@/lib/phones";
import { useFresh } from "@/lib/use-while-seen";
import { amountOf, isWhereNotOffered, thisDevice, VPN_HOME, whyNoFile, type Kind, type VpnComputer, type VpnDevice, type VpnHome } from "@/lib/vpn";

const DEVICES = `${VPN_HOME}/devices`;
/** Longer than a phone is silent while somebody reads on it. */
const USED_NOW_MS = 5 * 60_000;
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

function pageOf(vpn: VpnHome, { kind, abroad }: { kind: Kind | null; abroad: boolean }, ask: () => void) {
  const devices = vpn.devices ?? [];
  const mine = devices.length > 0 ? <Mine devices={devices} most={vpn.gb_a_day ?? 0} again={ask} /> : null;
  if (!vpn.on) {
    return (
      <Head tone="night" back={BACK} title="This is not open yet." lead="Your iPhone will go into the internet through your own computer at home, wherever you are." picture={<HomeDrawing />}>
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
        />
        {mine}
      </>
    );
  }
  if (computers.length === 0) {
    return (
      <Head tone="night" back={BACK} title="First connect a computer at home." lead="Windows, Linux or Mac. Your iPhone then goes into the internet through it, wherever you are, and it costs nothing." picture={<HomeDrawing />}>
        <div className="row acts1">
          <ButtonLink href="/macs/new">Connect a computer</ButtonLink>
        </div>
      </Head>
    );
  }
  const ready = may.filter((c) => c.yes);
  const now = devices.find((d) => d.used_at && Date.now() - Date.parse(d.used_at) < USED_NOW_MS);
  return (
    <>
      <Head
        tone="night"
        back={BACK}
        on={!!now}
        title={now ? `${now.name} goes through ${now.computer_name}.` : ready.length === 0 ? "Say yes at your computer." : devices.length > 0 ? `${devices[0]!.name} can go through ${devices[0]!.computer_name}.` : `${ready[0]!.name} is ready.`}
        lead={ready.length === 0 && !now ? "Only the computer itself can say it, so nobody else can do it for you." : "Websites see your home, wherever you are. Through your own computer it costs nothing."}
        picture={<HomeDrawing />}
      />
      {ready.length === 0 ? <SayYes computers={may} /> : <Add computers={ready} kind={kind} again={ask} />}
      {mine}
      <GoodToKnow />
    </>
  );
}

/** At which computer, and what to press there. */
function SayYes({ computers }: { computers: VpnComputer[] }) {
  return (
    <Section title="At one of your computers">
      <Rows label="Computers">
        {computers.map((c) => (
          <Row key={c.id} title={c.name} more={!c.there ? "It is silent. Is it on, and awake?" : c.system === "mac" ? "Press the ioGrid sign at the top of its screen, then “Choose what this Mac does”." : "Run this line on it:"}>
            {c.there && c.system !== "mac" ? <CodeLine>{c.system === "windows" ? "iogridd configure --own-devices yes" : "sudo iogridd configure --own-devices yes"}</CodeLine> : null}
          </Row>
        ))}
      </Rows>
      <p className="small soft" style={{ marginTop: 14 }}>
        This page goes on by itself when it is done.
      </p>
    </Section>
  );
}

const ON_IT = ["Get the file", "Install it in Settings", "Open any website"];

/** The settings file for the device that somebody holds in the hand. */
function Add({ computers, kind, again }: { computers: VpnComputer[]; kind: Kind | null; again: () => void }) {
  const [name, setName] = React.useState(kind ? `My ${kind}` : "");
  const [computer, setComputer] = React.useState(computers[0]!.id);
  const [mistake, setMistake] = React.useState<string>();
  const [got, setGot] = React.useState(false);
  const taken = computers.some((c) => c.id === computer) ? computer : computers[0]!.id;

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
          setTimeout(again, ASK_AGAIN_MS);
        }}
      >
        <Input label="What is it called?" name="name" value={name} maxLength={60} autoComplete="off" mistake={mistake} onChange={(e) => setName(e.target.value)} />
        {computers.length > 1 ? (
          <Choices label="Through which computer?">
            {computers.map((c) => (
              <Choice key={c.id} name="computer" value={c.id} title={c.name} checked={c.id === taken} onChange={() => setComputer(c.id)} />
            ))}
          </Choices>
        ) : (
          <input type="hidden" name="computer" value={taken} />
        )}
        <p style={{ marginTop: 16 }}>
          <Button type="submit" look={got ? "line" : "full"}>
            {got ? "Get another file" : "Get the settings file"}
          </Button>
        </p>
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
          The file has a key for this one {kind}, and you get it once. Give it to nobody: whoever has it uses your internet.
        </p>
      )}
    </Section>
  );
}

const usedOf = (d: VpnDevice, most: number) =>
  `Through ${d.computer_name}. ${d.used_at ? `Last used ${formatWhen(d.used_at)}. ` : "Not used yet. "}${amountOf(d.today)} of ${most} GB today.`;

function Mine({ devices, most, again }: { devices: VpnDevice[]; most: number; again: () => void }) {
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
          <Row key={d.id} title={d.name} more={usedOf(d, most)}>
            <Button small look="line" about={d.name} busy={busy === d.id} onClick={() => setAsks(d)}>
              End it
            </Button>
          </Row>
        ))}
      </Rows>
      <Sheet open={!!asks} title={`End ${last.current?.name ?? ""}?`} onClose={() => setAsks(undefined)}>
        <p>
          Its key stops at once. The device then has no internet until you take the settings away on it: Settings, General, “VPN &amp; Device Management”.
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

const GoodToKnow = () => (
  <Section title="Good to know">
    <div className="mt-6">
      <Details title="What if my computer sleeps?">
        <p>Then the device has no internet. Wake the computer, or take the settings away on the device: Settings, General, “VPN &amp; Device Management”.</p>
      </Details>
      <Details title="What goes through it?">
        <p>Websites and most apps. Some calls and games need a way that it does not have yet, and may not work.</p>
      </Details>
      <Details title="Can it reach what else is in my home?">
        <p>No. The program on your computer lets nothing through to your router, your other devices or a mail server.</p>
      </Details>
      <Details title="What does ioGrid see?">
        <p>It passes our server on its way. We count how much it is, and write down nowhere where it goes to. What a website locks with https stays locked for us as well.</p>
      </Details>
      <Details title="Who else can use it?">
        <p>Nobody. Only devices that you add here, and only through your own computers.</p>
      </Details>
    </div>
  </Section>
);
