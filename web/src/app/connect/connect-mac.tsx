"use client";

import * as React from "react";
import type { Route } from "next";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { signOut } from "next-auth/react";

import { OwnDevicesSwitch } from "@/components/vpn/at-computer";
import { ShareSwitch, ShareYes } from "@/components/vpn/share";
import { ANDROID_TAKES, iphoneTakes, NO_VALUE_TODAY, OWNER_YES, OWNER_YES_PHONES, STAY_AWAKE, STAYS_AWAKE } from "@/content/owner-yes";
import {
  CONNECTION_OF_A_MAC,
  MAC_NEEDS,
  onlyPhones,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  tooSmall,
} from "@/content/products";
import { Button, ButtonLink, Details, Head, Device, PLACES, Row, Rows, Steps, Switch, Tag } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { door, MY } from "@/lib/door";
import { limitWords } from "@/lib/home/macs";
import { leaves, onlyOf } from "@/lib/machine";
import { stillOn } from "@/lib/running";
import { COUNTS_DOWN, makeRoom, tooLittle } from "@/lib/space";
import {
  type Choice,
  doorOf,
  isSmall,
  keep,
  kept,
  onAMac,
  readThisMac,
  type ThisMac,
  type Visit,
  VISIT_MS,
  whatItLacks,
} from "@/lib/this-mac";
import type { PairingToken, ProviderDashboard } from "@/lib/types";
import { useAfter } from "@/lib/use-after";
import { type MachineWatch, PAIRING_PATH, useMachineWatch } from "@/lib/use-machine-watch";
import { LIVE_MS, useFresh } from "@/lib/use-while-seen";
import { isWhereNotOffered, VPN_HOME, VPN_PAGE, VPN_SHARES, type VpnHome, type VpnShares } from "@/lib/vpn";

const DASHBOARD = "/api/v1/provide/dashboard";

/** Why a kind of work has no switch on a Mac that is held to others. The sentence above the switches says the rest. */
const NOT_ADDED_FOR = "it was not added for that";

/** The sign-in page, which leads back here. */
const SIGN_IN = door("/connect") as Route;
/** A browser that has not left the page by then does not leave it any more. */
const LEAVES_MS = 10_000;

/** Who is signed in. `email` may be "". */
interface Account {
  id: string;
  email: string;
}

/** Of a small Mac whose program is from before it could run anything there. */
const NEWER_FIRST = `the program on it has to be version ${MAC_NEEDS.phones.since} or newer`;
/** Whether that is all that is in the way of the phones. One that builds for its owner without a virtual machine runs none. */
const needsNewer = (mac: ThisMac) => isSmall(mac) && !mac.onlyPhones && mac.iphone !== "own";

const isIn = (email: string) => `It is in your account${email ? ` ${email}` : ""}.`;

/**
 * Connects the Mac at which somebody sits with his account, and asks what it may do for
 * others. The answer goes to the Mac itself, over his browser (lib/this-mac.ts): a link that
 * somebody else has made leads to no Mac.
 */
export function ConnectMac({
  account,
  leave = (address) => window.location.assign(address),
}: {
  /** Whose session this is, or null. */
  account: Account | null;
  leave?: (address: string) => void;
}) {
  /** undefined: not looked yet, for the server sees nothing of it. */
  const [visit, setVisit] = React.useState<Visit | "elsewhere" | null | undefined>();

  React.useEffect(() => {
    const look = () => {
      const { hash, pathname } = window.location;
      const mac = readThisMac(hash);
      if (mac && !onAMac()) {
        window.history.replaceState(null, "", pathname);
        setVisit("elsewhere");
        return;
      }
      let now = kept();
      if (mac) now = { mac, until: Date.now() + VISIT_MS };
      if (hash === "#connected" && now?.sent) {
        now = { ...now, mac: { ...now.mac, secret: "" }, done: true };
      }
      // Neither the address nor the history keeps the secret.
      if (hash) window.history.replaceState(null, "", pathname);
      keep(now);
      // The Mac has said yes to a browser that keeps nothing. Its page shows the rest.
      if (hash === "#connected" && !now) leave("/macs");
      else setVisit(now);
    };
    look();
    // The same tab, and the icon was clicked again.
    window.addEventListener("hashchange", look);
    return () => window.removeEventListener("hashchange", look);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `leave` is for the tests
  }, []);

  if (visit === undefined) return <OneMoment />;
  if (!visit) return <NoMac />;
  if (visit === "elsewhere") return <Elsewhere />;
  if (visit.done) return <Done visit={visit} />;
  if (!account) return <SignInFirst mac={visit.mac} />;
  return (
    <WhoseMac
      // A Mac that has looked at itself again starts with what it is now.
      key={visit.until}
      visit={visit}
      account={account}
      onSent={(sent, mac) => {
        const next = { ...visit, mac, sent };
        keep(next);
        setVisit(next);
      }}
      leave={leave}
    />
  );
}

const OneMoment = () => <Head tone="sun" title="One moment" />;

function NoMac() {
  return (
    <Head
      tone="sun"
      title="Connect a Mac"
      lead={
        <>
          <TheIcon /> That opens this page again, today or any other day.
        </>
      }
    >
      <p className="mt-6">
        Is ioGrid not on it yet? <Link href="/macs/new/mac">Connect a Mac</Link>
      </p>
    </Head>
  );
}

/** How an owner gets to this page at any time. A Mac that was added with the command has no icon. */
function TheIcon() {
  return (
    <>
      On the Mac, click the ioGrid icon at the top of the screen. If there is none, run this in its Terminal: <code>iogridd connect</code>.
    </>
  );
}

/** Somebody has sent him the address, or he has copied it. */
function Elsewhere() {
  return (
    <Head
      tone="sun"
      title="Open this on the Mac itself"
      lead="A Mac is connected only in a browser on that Mac, and this is another device. Nothing was connected."
    >
      <p className="mt-6 max-w-[40rem]">
        <TheIcon />
      </p>
    </Head>
  );
}

function SignInFirst({ mac }: { mac: ThisMac }) {
  return (
    <Head
      tone="sun"
      picture={<Device os="mac" />}
      title={mac.machine ? `Sign in to change ${mac.name}` : `Sign in to connect ${mac.name}`}
      lead="Then you come back to this page."
    >
      <div className="row acts1">
        <ButtonLink href={SIGN_IN}>Sign in</ButtonLink>
      </div>
      <p className="small soft mt-5">
        ioGrid is open to people whom we have invited. <Link href="/ask?for=mac">Ask for an invitation</Link>
      </p>
    </Head>
  );
}

interface Choosing {
  visit: Visit;
  account: Account;
  onSent: (sent: NonNullable<Visit["sent"]>, mac: ThisMac) => void;
  leave: (address: string) => void;
}

/**
 * The Mac says only that it was in an account at some time. Its owner may have removed it since,
 * or it is somebody else's. Then it goes the way of a new one, and the server decides.
 */
function WhoseMac(props: Choosing) {
  const { machine } = props.visit.mac;
  const [has, setHas] = React.useState<"looking" | "yes" | "no" | "unknown">(machine ? "looking" : "no");
  const [only, setOnly] = React.useState<string[]>();
  React.useEffect(() => {
    if (!machine) return;
    let here = true;
    browserApi()
      .get<ProviderDashboard>(DASHBOARD)
      .then(
        ({ providers }) => {
          const it = providers?.find((p) => p.id?.value === machine);
          return { has: it ? ("yes" as const) : ("no" as const), only: it && onlyOf(it) };
        },
        () => ({ has: "unknown" as const, only: undefined }),
      )
      .then((answer) => {
        if (!here) return;
        setOnly(answer.only);
        setHas(answer.has);
      });
    return () => {
      here = false;
    };
  }, [machine, props.account.id]);

  if (has === "looking") return <OneMoment />;
  const mac = has === "no" ? { ...props.visit.mac, machine: null } : props.visit.mac;
  return <Choose {...props} mac={mac} before={!!machine && has === "no"} known={has !== "unknown"} only={only} />;
}

function Choose({
  visit: { sent },
  mac,
  before,
  known,
  only,
  account,
  onSent,
  leave,
}: Choosing & {
  mac: ThisMac;
  /** It was in an account, and it is not in this one. */
  before: boolean;
  /** Whether it is known in which account it is. */
  known: boolean;
  /** What ioGrid holds it to, see onlyOf(). */
  only: string[] | undefined;
}) {
  const router = useRouter();
  const named = account.email || "your account";
  const lacks = whatItLacks(mac);
  const small = isSmall(mac);
  const [choice, setChoice] = React.useState<Choice>(
    // No iPhone ever ran on a small one, whatever its settings say.
    sent?.choice ?? { iphone: mac.iphone === "on" && !small, android: mac.android === "on" },
  );
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);
  const after = useAfter();

  // The browser has left for the Mac, and somebody has gone back.
  React.useEffect(() => {
    const back = () => setBusy(false);
    window.addEventListener("pageshow", back);
    return () => window.removeEventListener("pageshow", back);
  }, []);

  const go = async () => {
    setBusy(true);
    setError(null);
    try {
      let token = "";
      let id = "";
      let deadline = Date.now();
      if (!mac.machine) {
        // Somebody may have signed in with another account in the meantime.
        const issued = await browserApi().post<PairingToken>(PAIRING_PATH, { account_id: account.id });
        ({ token, id } = issued);
        deadline += issued.expires_in * 1000;
      }
      onSent({ id, deadline, choice, account: known ? account.email : undefined }, mac);
      leave(doorOf(mac, choice, token));
      after(LEAVES_MS, () => setBusy(false));
    } catch (err) {
      const another = err instanceof ApiError && err.code === "another_account";
      if (another) router.refresh();
      setError(another ? "another" : errorText(err));
      setBusy(false);
    }
  };

  // His own iPhone through this Mac: only while that is open, and with a program that knows of it. In another
  // account the yes of before does not count. What is on can be switched off everywhere.
  const { value: vpn } = useFresh<VpnHome>(VPN_HOME);
  const wasOwn = !!mac.machine && mac.own === "on";
  const own = choice.own ?? wasOwn;
  const offered = () => !isWhereNotOffered(vpn?.not_offered_in ?? []) && vpn?.computers?.find((c) => c.id === mac.machine)?.offered !== false;
  const asksOwn = !!mac.own && !!vpn?.on && (wasOwn || (leaves(only, "BANDWIDTH") && offered()));

  // The same for people at our VPN.
  const { value: shares } = useFresh<VpnShares>(VPN_SHARES);
  const wasShare = !!mac.machine && mac.share === "on";
  const share = choice.share ?? wasShare;

  const never = leaves(only, "IOS_BUILD") ? lacks && `it needs ${lacks}` : NOT_ADDED_FOR;
  const newerFirst = needsNewer(mac);
  const androidNever =
    (leaves(only, "ANDROID_BUILD") ? lacks && `it needs ${lacks}` : NOT_ADDED_FOR) ??
    (newerFirst ? NEWER_FIRST : null) ??
    (mac.iphone === "own"
      ? "this Mac builds your own iPhone apps without a virtual machine, and Android needs the other way"
      : null);
  const some = (choice.iphone && mac.iphone !== "own") || choice.android;
  const awake = choice.awake ?? mac.awake !== "off";
  const androidFits =
    !androidNever && mac.android !== "on" && mac.free !== null && mac.free >= MAC_NEEDS.android.free;
  // Too small for both, and neither is on: one line says it, and no switch.
  const tooLittleMac = !!lacks && !choice.iphone && !choice.android && mac.iphone === "off" && mac.android === "off";
  const image = mac.xcode ? MAC_NEEDS.withXcode : MAC_NEEDS.withoutXcode;
  const press = mac.machine ? "Save" : some || own || androidNever ? "Connect it" : "Connect it, and choose later";

  return (
    <Head tone="sun" title={mac.machine ? `What may ${mac.name} do for others?` : "Connect this Mac?"}>
      <div className="two mt-3">
        <div>
          {mac.machine ? (
            known ? <p className="lead break-words">{isIn(account.email)}</p> : null
          ) : (
            <>
              <p className="lead break-words">
                “{mac.name}”, at which you sit now, to {account.email ? `the account ${account.email}` : "your account"}.
              </p>
              {before ? <p className="mt-2">It was connected before, but it is not among your computers now.</p> : null}
              <p className="mt-1">
                <Button look="word" onClick={() => signOut({ callbackUrl: SIGN_IN })}>
                  Use another account
                </Button>
              </p>
            </>
          )}
          <div className="hide-m mt-8 text-[9rem] leading-none">
            <Device os="mac" />
          </div>
        </div>

        <div>
          <section aria-labelledby="services">
            <h2 id="services" className={mac.machine ? "vh" : undefined}>
              What may it do for others?
            </h2>
            {lacks ? <p className="mt-2">{tooSmall(lacks)}</p> : null}
            {small ? <p className="mt-2">{onlyPhones(mac.memory)}</p> : null}
            {only ? <p className="mt-2">{limitWords(only, "Mac")}</p> : null}
            <Rows>
              {tooLittleMac ? (
                <Row title="Phones and app builds" more={`They need ${lacks}.`}>
                  <Tag>Not on this one</Tag>
                </Row>
              ) : (
                <>
                  <Service
                    name={small ? "Android phones" : only ? "Android builds" : "Android phones and builds"}
                    uses={
                      small
                        ? `Uses ${MAC_NEEDS.android.taken} GB of the disk, and ${MAC_NEEDS.phones.memoryInUse} of its ${mac.memory} GB of memory while a phone runs.`
                        : `Uses ${MAC_NEEDS.android.taken} GB of the disk.`
                    }
                    needs={MAC_NEEDS.android.free}
                    mac={mac}
                    never={androidNever}
                    yet={newerFirst && androidNever !== NOT_ADDED_FOR ? `${mac.machine ? "Its page says" : "Connect it, and its page says"} when that is there for it. Then open this page again.` : undefined}
                    was={mac.android === "on"}
                    on={choice.android}
                    set={(android) => setChoice((c) => ({ ...c, android }))}
                  />
                  {mac.iphone === "own" ? (
                    <Row
                      title="iPhones and builds"
                      more="This Mac builds your own iPhone apps without a virtual machine. You have set that yourself, and this page does not change it."
                    />
                  ) : small ? null : (
                    <Service
                      name={only ? "iPhone builds" : "iPhones and builds"}
                      uses={`Uses ${mac.xcode ? "" : "up to "}${image.taken} GB of the disk${mac.free === null || mac.iphone === "on" ? "" : `, ${mac.free} are free`}.`}
                      needs={image.free}
                      mac={mac}
                      never={never}
                      other={androidFits ? `Android fits already: it needs only ${MAC_NEEDS.android.free} GB.` : undefined}
                      was={mac.iphone === "on"}
                      on={choice.iphone}
                      set={(iphone) => setChoice((c) => ({ ...c, iphone }))}
                    />
                  )}
                </>
              )}
              {some && mac.awake ? (
                <Row title={STAY_AWAKE} more={awake ? `A Mac that sleeps hears of no order. ${STAYS_AWAKE}` : "This Mac may sleep, and hears of no order then."}>
                  <Switch on={awake} label={STAY_AWAKE} onSwitch={(awake) => setChoice((c) => ({ ...c, awake }))} />
                </Row>
              ) : null}
              <ShareSwitch mac={mac} shares={shares} may={leaves(only, "BANDWIDTH")} on={share} onSwitch={(share) => setChoice((c) => ({ ...c, share }))} />
              {asksOwn ? <OwnDevicesSwitch on={own} onSwitch={(own) => setChoice((c) => ({ ...c, own }))} /> : null}
            </Rows>
          </section>

          {some ? (
            <section aria-labelledby="yes" className="card mt-5">
              <h2 id="yes" className="h3">
                Before you say yes
              </h2>
              <p>
                You get {OWNER_SHARE} of what is paid for the minutes. {NO_VALUE_TODAY}
              </p>
              <ul className="dots">
                {choice.android && mac.android !== "on" ? <li>Android: {ANDROID_TAKES}</li> : null}
                {choice.iphone && mac.iphone === "off" ? <li>iPhones: {iphoneTakes(mac.xcode)}</li> : null}
                {(small ? OWNER_YES_PHONES : OWNER_YES).map((line) => (
                  <li key={line}>{line}</li>
                ))}
                {mac.awake ? null : (
                  <li>
                    {STAYS_AWAKE} To let it sleep, run this in its Terminal: <code>iogridd services</code>
                  </li>
                )}
              </ul>
            </section>
          ) : null}

          {share ? <ShareYes mac={mac} was={wasShare} now={choice} onChange={(now) => setChoice((c) => ({ ...c, ...now }))} /> : null}

          <div className="mt-4">
            <Details title="What they are, and how it is counted">
              <div className="grid gap-3">
                <p>
                  {small
                    ? "Your Mac runs Android phones that other people use in their browser."
                    : "Your Mac builds apps for other people, and runs phones that they use in their browser."}
                  {androidNever ? null : `${small ? "" : ` A build brings you ${OWNER_MINUTE} a minute.`} A phone brings you ${OWNER_PHONE}. ${NO_VALUE_TODAY}`}
                </p>
                <p>{CONNECTION_OF_A_MAC}</p>
              </div>
            </Details>
          </div>

          <div role="alert">
            {error ? (
              <p className="mistake">
                {error === "another" ? (
                  <>
                    You are signed in as <b className="break-words">{named}</b> now, and this page was made for another account. Nothing was connected. Press “
                    {press}” only if this Mac is to go to {named}.
                  </>
                ) : (
                  error
                )}
              </p>
            ) : sent && !busy ? (
              <p className="mistake">
                If this browser did not reach the Mac: open the page again. <TheIcon />
                {mac.machine ? null : (
                  <>
                    {" "}
                    If that does not help, connect it with <Link href="/macs/new/get?system=mac#command">the line for the Terminal</Link>.
                  </>
                )}
              </p>
            ) : null}
          </div>

          <div className="mt-6">
            <Button wide busy={busy} onClick={go}>
              {press}
            </Button>
          </div>
          <p className="small soft mt-3">
            With this you accept the <Link href="/terms#owners">terms for owners</Link>. You can change it at any time: switching on works only here at the Mac,
            switching off from anywhere, on its page. <TheIcon />
          </p>
        </div>
      </div>
    </Head>
  );
}

/** One switch, with what it uses and brings. */
function Service({
  name,
  uses,
  needs,
  mac,
  never,
  yet,
  other,
  was,
  on,
  set,
}: {
  name: string;
  uses: string;
  /** Free space in GB. */
  needs: number;
  mac: ThisMac;
  never: string | null;
  /** `never` is so only today: what helps. */
  yet?: string;
  /** What he can do instead when there is too little space. */
  other?: string;
  /** On the Mac it is on now. */
  was: boolean;
  on: boolean;
  set: (on: boolean) => void;
}) {
  const id = React.useId();
  // What is on already has taken its space.
  const small = !never && !was && mac.free !== null && mac.free < needs;
  return (
    <Row
      title={name}
      more={
        <span id={id}>
          {never ? <>{yet ? "Not yet" : "Not on this Mac"}: {never}. {yet}</> : `${uses} Earns up to ${OWNER_MINUTE} a minute.`}
          {small ? (
            <>
              {" "}
              <b>
                {makeRoom({ free: mac.free!, needed: needs })} {other}
              </b>{" "}
              You need not wait for that: press “{mac.machine ? "Save" : "Connect it"}”, and the next page counts down while you delete. Until there is room it
              earns nothing with this.
            </>
          ) : null}
        </span>
      }
    >
      {/* What is on and cannot run can be switched off. */}
      <Switch on={on} label={name} disabled={never !== null && !on} aria-describedby={id} onSwitch={set} />
    </Row>
  );
}

const STEPS = ["Connected", "It gets ready", "ioGrid looks at it, a day at most", "It earns"];

function Done({ visit: { mac, sent } }: { visit: Visit }) {
  const watch = useMachineWatch(sent?.id ? sent : null);
  const top = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => top.current?.querySelector("h1")?.focus(), []);
  const some = (sent?.choice.iphone && mac.iphone !== "own") || sent?.choice.android;
  const ready = (mac.iphone === "on" || !sent?.choice.iphone) && (mac.android === "on" || !sent?.choice.android);
  const machine = mac.machine ?? (watch.end === "online" ? watch.machine?.id : undefined);
  const lacks = whatItLacks(mac);
  const small = isSmall(mac);
  const stops =
    (mac.iphone === "on" && !small && !sent?.choice.iphone) || (mac.android === "on" && !sent?.choice.android);

  return (
    <div ref={top}>
      <Head
        tone="sun"
        picture={<Device os="mac" />}
        title={mac.machine ? "Saved" : `${watch.machine?.name ?? mac.name} is connected`}
        lead={sent?.account !== undefined ? <span className="break-words">{isIn(sent.account)}</span> : undefined}
      >
        {stops && mac.machine ? <LastOnes machine={mac.machine} /> : null}
        {sent?.id ? (
          <div role="status" data-testid="machine-status" data-state={watch.end ?? "waiting"} className="mt-4">
            <Status watch={watch} />
          </div>
        ) : null}
        {some && machine ? <Room machine={machine} /> : null}
        <section aria-label="What comes next" className="mt-4">
          {some && !ready ? (
            <>
              <Steps steps={STEPS} now={1} />
              <p className="what">
                The Mac gets ready by itself. That takes an hour or more: leave it on, awake and with internet.{" "}
                {sent?.choice.awake === false ? "It may sleep now, as you have said, and hears of no order then. " : null}Its page shows how far it is. Ask there for our
                look at it, which phones and private apps wait for: the answer comes within a day.
              </p>
            </>
          ) : (
            <p className="what">
              {some ? (
                "The Mac goes on with what you have chosen."
              ) : lacks ? (
                tooSmall(lacks)
              ) : needsNewer(mac) ? (
                `${onlyPhones(mac.memory)} For that ${NEWER_FIRST}. Its page says when that is there for it; then open this page again at the Mac.`
              ) : (
                <>
                  {stops ? "After that it" : "It"} does nothing for others, so it earns nothing. You can change your mind at any time. <TheIcon />
                </>
              )}
            </p>
          )}
        </section>
        {sent?.choice.own ? (
          <p className="mt-4">
            Your own iPhone may go into the internet through it now. <Link href={VPN_PAGE as Route}>Add your iPhone</Link>
          </p>
        ) : null}
        <div className="row acts1">
          <ButtonLink href={machine ? `${PLACES.macs}/${machine}` : PLACES.macs}>See what it does</ButtonLink>
        </div>
      </Head>
    </div>
  );
}

/** What he has switched off goes off when nobody works with it any more. */
function LastOnes({ machine }: { machine: string }) {
  const { value } = useFresh<ProviderDashboard>(DASHBOARD, LIVE_MS);
  const left = value?.running?.filter((r) => r.provider_id === machine).length;
  return (
    <p role="status" data-testid="last-customers" className="mt-4">
      <b>It stops when the last one on it has ended.</b>
      {left === undefined ? null : ` ${stillOn(left)}`}
    </p>
  );
}

/** Counts down while he makes room. The Mac says it to the server: this page cannot ask it. */
function Room({ machine }: { machine: string }) {
  const { value } = useFresh<ProviderDashboard>(DASHBOARD, LIVE_MS);
  const [was, setWas] = React.useState(false);
  const says = value?.macs?.[machine];
  const space = tooLittle(says?.cannot_build) ?? tooLittle(says?.cannot_fetch);
  if (space && !was) setWas(true);
  if (!space && !(was && says)) return null;
  return (
    <p role="status" data-testid="room" className="mt-4">
      {space ? (
        <>
          <b>{makeRoom(space)}</b> {COUNTS_DOWN}
        </>
      ) : (
        <b>There is enough room now.</b>
      )}
    </p>
  );
}

function Status({ watch: { machine, end, failing } }: { watch: MachineWatch }) {
  if (end === "online") return <b className="break-words">{machine?.name ?? "It"} has given its first sign.</b>;
  if (end === "signed-out") {
    return (
      <p>
        You were signed out, so this page cannot look for the Mac. <Link href={door(MY.macs) as Route}>Sign in again</Link>
      </p>
    );
  }
  if (end === "expired") return <p>There was no sign of the program on the Mac yet. Look whether it is awake and has internet.</p>;
  return (
    <p>{failing ? "ioGrid does not answer right now. This page goes on asking." : "The program on the Mac starts again. We wait for its first sign, in a moment."}</p>
  );
}

function errorText(err: unknown): React.ReactNode {
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 401) {
    return (
      <>
        You were signed out. <Link href={SIGN_IN}>Sign in again</Link>
      </>
    );
  }
  if (status === 429) return "You have tried too often. Try again in a few minutes.";
  return "ioGrid does not answer. Try again in a moment.";
}
