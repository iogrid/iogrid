"use client";

import * as React from "react";
import type { Route } from "next";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Check, Loader2 } from "lucide-react";
import { signOut } from "next-auth/react";

import { Button } from "@/components/ui/button";
import { ANDROID_TAKES, iphoneTakes, NO_VALUE_TODAY, OWNER_YES } from "@/content/owner-yes";
import {
  CONNECTION_OF_A_MAC,
  MAC_NEEDS,
  OWNER_MINUTE,
  OWNER_PHONE,
  OWNER_SHARE,
  tooSmall,
} from "@/content/products";
import { ApiError, browserApi } from "@/lib/api";
import { COUNTS_DOWN, makeRoom, tooLittle } from "@/lib/space";
import {
  type Choice,
  doorOf,
  keep,
  kept,
  onAMac,
  readThisMac,
  type ThisMac,
  type Visit,
  VISIT_MS,
  whatItLacks,
} from "@/lib/this-mac";
import { stillOn } from "@/lib/running";
import type { PairingToken, ProviderDashboard } from "@/lib/types";
import { type MachineWatch, PAIRING_PATH, useMachineWatch } from "@/lib/use-machine-watch";
import { LIVE_MS, useFresh } from "@/lib/use-while-seen";

const DASHBOARD = "/api/v1/provide/dashboard";

/** The sign-in page, which leads back here. */
const SIGN_IN = "/account?callbackUrl=%2Fconnect" as Route;
/** A browser that has not left the page by then does not leave it any more. */
const LEAVES_MS = 10_000;

const title = "mt-6 break-words text-3xl font-bold focus:outline-none";
const box = "rounded-md border border-border bg-card p-4 text-sm";

/** Who is signed in. `email` may be "". */
interface Account {
  id: string;
  email: string;
}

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
      // The Mac has said yes to a browser that keeps nothing. The list shows the rest.
      if (hash === "#connected" && !now) leave("/provider");
      else setVisit(now);
    };
    look();
    // The same tab, and the icon was clicked again.
    window.addEventListener("hashchange", look);
    return () => window.removeEventListener("hashchange", look);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `leave` is for the tests
  }, []);

  if (visit === undefined) return <h1 className={title}>One moment</h1>;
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

function NoMac() {
  return (
    <>
      <h1 className={title}>Connect a Mac</h1>
      <p className="mt-4">
        <TheIcon /> That opens this page again, today or any other day.
      </p>
      <p className="mt-4 text-sm text-muted-foreground">
        Is ioGrid not on it yet?{" "}
        <Link href="/onboard" className="underline">
          Add a machine
        </Link>
      </p>
    </>
  );
}

/** How an owner gets to this page at any time. A Mac that was added with the command has no icon. */
function TheIcon() {
  return (
    <>
      On the Mac, click the ioGrid icon at the top of the screen. If there is none, run this in its
      Terminal: <code className="font-mono text-sm">iogridd connect</code>.
    </>
  );
}

/** Somebody has sent him the address, or he has copied it. */
function Elsewhere() {
  return (
    <>
      <h1 className={title}>Open this on the Mac itself</h1>
      <p className="mt-4">
        A Mac is connected only in a browser on that Mac, and this is another device. Nothing was
        connected.
      </p>
      <p className="mt-4">
        <TheIcon />
      </p>
    </>
  );
}

function SignInFirst({ mac }: { mac: ThisMac }) {
  return (
    <>
      <h1 className={title}>
        {mac.machine ? `Sign in to change ${mac.name}` : `Sign in to connect ${mac.name}`}
      </h1>
      <p className="mt-4">Then you come back to this page.</p>
      <Button asChild size="lg" className="mt-6">
        <Link href={SIGN_IN}>Sign in</Link>
      </Button>
      <p className="mt-6 text-sm text-muted-foreground">
        ioGrid is open to people whom we have invited.{" "}
        <Link href="/ask?for=mac" className="underline">
          Ask for an invitation
        </Link>
      </p>
    </>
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
  React.useEffect(() => {
    if (!machine) return;
    let here = true;
    browserApi()
      .get<ProviderDashboard>(DASHBOARD)
      .then(
        ({ providers }) => (providers?.some((p) => p.id?.value === machine) ? "yes" : "no") as "yes" | "no",
        () => "unknown" as const,
      )
      .then((answer) => here && setHas(answer));
    return () => {
      here = false;
    };
  }, [machine, props.account.id]);

  if (has === "looking") return <h1 className={title}>One moment</h1>;
  const mac = has === "no" ? { ...props.visit.mac, machine: null } : props.visit.mac;
  return <Choose {...props} mac={mac} before={!!machine && has === "no"} known={has !== "unknown"} />;
}

function Choose({
  visit: { sent },
  mac,
  before,
  known,
  account,
  onSent,
  leave,
}: Choosing & {
  mac: ThisMac;
  /** It was in an account, and it is not in this one. */
  before: boolean;
  /** Whether it is known in which account it is. */
  known: boolean;
}) {
  const router = useRouter();
  const named = account.email || "your account";
  const [choice, setChoice] = React.useState<Choice>(
    sent?.choice ?? { iphone: mac.iphone === "on", android: mac.android === "on" },
  );
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<React.ReactNode>(null);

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
      setTimeout(() => setBusy(false), LEAVES_MS);
    } catch (err) {
      const another = err instanceof ApiError && err.code === "another_account";
      if (another) router.refresh();
      setError(another ? "another" : errorText(err));
      setBusy(false);
    }
  };

  const lacks = whatItLacks(mac);
  const never = lacks && `it needs ${lacks}`;
  const androidNever =
    never ??
    (mac.iphone === "own"
      ? "this Mac builds your own iPhone apps without a virtual machine, and Android needs the other way"
      : null);
  const some = (choice.iphone && mac.iphone !== "own") || choice.android;
  const androidFits =
    !androidNever && mac.android !== "on" && mac.free !== null && mac.free >= MAC_NEEDS.android.free;

  return (
    <>
      <h1 className={title}>
        {mac.machine ? `What may ${mac.name} do for others?` : `Connect this Mac to ${named}?`}
      </h1>
      {mac.machine ? (
        known ? (
          <p className="mt-2 break-words text-sm text-muted-foreground">{isIn(account.email)}</p>
        ) : null
      ) : (
        <p className="mt-2 text-sm text-muted-foreground">
          It is the Mac at which you sit now:{" "}
          <span className="break-words font-medium text-foreground">{mac.name}</span>.{" "}
          <button
            type="button"
            className="underline"
            onClick={() => signOut({ callbackUrl: SIGN_IN })}
          >
            Use another account
          </button>
          {before ? " It was connected before, but it is not among your machines now." : null}
        </p>
      )}

      <section aria-labelledby="services" className="mt-8 space-y-4">
        {mac.machine ? (
          <h2 id="services" className="sr-only">
            Services
          </h2>
        ) : (
          <h2 id="services" className="text-lg font-semibold">
            What may it do for others?
          </h2>
        )}
        {lacks ? <p className="text-sm">{tooSmall(lacks)}</p> : null}
        <p className="text-sm text-muted-foreground">
          {mac.machine ? "" : "Nothing of this runs until you switch it on. "}You can change it at any
          time. <TheIcon /> Off also works under “Your machines”, from any device.
        </p>
        {androidNever ? null : (
          <p className="text-sm text-muted-foreground">
            A build brings you {OWNER_MINUTE} a minute. A phone brings you {OWNER_PHONE}.{" "}
            {NO_VALUE_TODAY}
          </p>
        )}
        {mac.iphone === "own" ? (
          <div className={box}>
            <p className="font-medium">iPhone</p>
            <p className="mt-1 text-muted-foreground">
              This Mac builds your own iPhone apps without a virtual machine. You have set that
              yourself, and this page does not change it.
            </p>
          </div>
        ) : (
          <Service
            name="iPhone"
            what="Builds iPhone apps for other people, and runs iPhones that they use in their browser."
            takes={iphoneTakes(mac.xcode)}
            needs={(mac.xcode ? MAC_NEEDS.withXcode : MAC_NEEDS.withoutXcode).free}
            mac={mac}
            never={never}
            other={androidFits ? `Android fits already: it needs only ${MAC_NEEDS.android.free} GB.` : undefined}
            was={mac.iphone === "on"}
            on={choice.iphone}
            set={(iphone) => setChoice((c) => ({ ...c, iphone }))}
          />
        )}
        <Service
          name="Android"
          what="Builds Android apps for other people, and runs Android phones that they use in their browser."
          takes={ANDROID_TAKES}
          needs={MAC_NEEDS.android.free}
          mac={mac}
          never={androidNever}
          was={mac.android === "on"}
          on={choice.android}
          set={(android) => setChoice((c) => ({ ...c, android }))}
        />
        <div className={box}>
          <label className="flex items-center justify-between gap-4 text-muted-foreground">
            <span className="text-base font-medium">Your internet connection</span>
            <input
              type="checkbox"
              role="switch"
              className="h-5 w-5 shrink-0"
              checked={false}
              disabled
              readOnly
              aria-describedby="connection"
            />
          </label>
          <div id="connection" className="mt-1 space-y-1 text-muted-foreground">
            <p>Customers use the internet through it.</p>
            <p className="font-medium text-foreground">Not open yet.</p>
            <p>{CONNECTION_OF_A_MAC}</p>
          </div>
        </div>
      </section>

      {some ? (
        <section aria-labelledby="yes" className={`${box} mt-6`}>
          <h2 id="yes" className="text-base font-semibold">
            Before you say yes
          </h2>
          <p className="mt-2 text-muted-foreground">
            You get {OWNER_SHARE} of what a customer pays for the minutes. {NO_VALUE_TODAY}
          </p>
          <ul className="mt-2 list-disc space-y-1 pl-5 text-muted-foreground">
            {OWNER_YES.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        </section>
      ) : null}

      <div role="alert" className="mt-6">
        {error ? (
          <p className="rounded-md border border-destructive/50 bg-destructive/10 p-4 text-sm text-foreground">
            {error === "another" ? (
              <>
                You are signed in as <span className="break-words font-medium">{named}</span> now,
                and this page was made for another account. Nothing was connected. Press “Connect”
                only if this Mac is to go to {named}.
              </>
            ) : (
              error
            )}
          </p>
        ) : sent && !busy ? (
          <p className="rounded-md border border-destructive/50 bg-destructive/10 p-4 text-sm text-foreground">
            If this browser did not reach the Mac: open the page again. <TheIcon />
            {mac.machine ? null : (
              <>
                {" "}
                If that does not help, connect it with{" "}
                <Link href={"/onboard#command" as Route} className="underline">
                  the command
                </Link>
                .
              </>
            )}
          </p>
        ) : null}
      </div>

      <p className="mt-6 text-sm text-muted-foreground">
        With “{mac.machine ? "Save" : "Connect"}” you accept the{" "}
        <Link href="/terms#owners" className="underline">
          terms for owners
        </Link>
        .
      </p>
      <Button size="lg" className="mt-4" onClick={go} disabled={busy}>
        {busy ? "One moment" : mac.machine ? "Save" : "Connect"}
      </Button>
    </>
  );
}

/** One switch, with what it needs, what it takes and what it pays. */
function Service({
  name,
  what,
  takes,
  needs,
  mac,
  never,
  other,
  was,
  on,
  set,
}: {
  name: string;
  what: string;
  takes: string;
  /** Free space in GB. */
  needs: number;
  mac: ThisMac;
  never: string | null;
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
    <div className={box}>
      <label className="flex cursor-pointer items-center justify-between gap-4 has-[:disabled]:cursor-default">
        <span className="text-base font-medium">{name}</span>
        <input
          type="checkbox"
          role="switch"
          className="h-5 w-5 shrink-0 accent-primary-500"
          checked={on}
          // What is on and cannot run can be switched off.
          disabled={never !== null && !on}
          aria-describedby={id}
          onChange={(e) => set(e.target.checked)}
        />
      </label>
      <div id={id} className="mt-1 space-y-1 text-muted-foreground">
        <p>{what}</p>
        {never ? (
          <p className="font-medium text-foreground">Not on this Mac: {never}.</p>
        ) : (
          <p>{takes}</p>
        )}
        {small ? (
          <>
            <p className="font-medium text-foreground">
              {makeRoom({ free: mac.free!, needed: needs })} {other}
            </p>
            <p>
              You need not wait for that: press “{mac.machine ? "Save" : "Connect"}”, and the next page
              counts down while you delete. Until there is room the Mac does nothing and earns nothing.
            </p>
          </>
        ) : null}
      </div>
    </div>
  );
}

function Done({ visit: { mac, sent } }: { visit: Visit }) {
  const watch = useMachineWatch(sent?.id ? sent : null);
  const heading = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => heading.current?.focus(), []);
  const some = (sent?.choice.iphone && mac.iphone !== "own") || sent?.choice.android;
  const ready = (mac.iphone === "on" || !sent?.choice.iphone) && (mac.android === "on" || !sent?.choice.android);
  const machine = mac.machine ?? (watch.end === "online" ? watch.machine?.id : undefined);
  const lacks = whatItLacks(mac);
  const stops =
    (mac.iphone === "on" && !sent?.choice.iphone) || (mac.android === "on" && !sent?.choice.android);

  return (
    <>
      <h1 ref={heading} tabIndex={-1} className={title}>
        {mac.machine ? "Saved" : `${watch.machine?.name ?? mac.name} is connected`}
      </h1>
      {sent?.account !== undefined ? (
        <p className="mt-2 break-words text-muted-foreground">{isIn(sent.account)}</p>
      ) : null}
      {stops && mac.machine ? <LastCustomers machine={mac.machine} /> : null}
      {sent?.id ? (
        <div
          role="status"
          data-testid="machine-status"
          data-state={watch.end ?? "waiting"}
          className={`${box} mt-6`}
        >
          <Status watch={watch} />
        </div>
      ) : null}
      {some && machine ? <Room machine={machine} /> : null}
      <section aria-labelledby="next" className={`${box} mt-4`}>
        <h2 id="next" className="text-base font-semibold">
          What comes next
        </h2>
        {some && !ready ? (
          <ol className="mt-2 list-decimal space-y-1 pl-5 text-muted-foreground">
            <li>
              The Mac gets ready by itself. That takes an hour or more. Leave it on, awake and on the
              internet.
            </li>
            <li>“Your machines” shows how far it is.</li>
            <li>
              Ask there for the check of your Mac. ioGrid answers within a day, and then the Mac also
              gets private apps and phones.
            </li>
          </ol>
        ) : (
          <p className="mt-2 text-muted-foreground">
            {some ? (
              "The Mac goes on with what you have chosen."
            ) : lacks ? (
              tooSmall(lacks)
            ) : (
              <>
                {stops ? "After that it" : "It"} does nothing for others, so it earns nothing. You can
                change your mind at any time. <TheIcon />
              </>
            )}
          </p>
        )}
      </section>
      <Button asChild className="mt-6">
        <Link href="/provider">See your machines</Link>
      </Button>
    </>
  );
}

/** What he has switched off goes off when nobody works with it any more. */
function LastCustomers({ machine }: { machine: string }) {
  const { value } = useFresh<ProviderDashboard>(DASHBOARD, LIVE_MS);
  const left = value?.running?.filter((r) => r.provider_id === machine).length;
  return (
    <div role="status" data-testid="last-customers" className={`${box} mt-4`}>
      <p className="text-base font-semibold">It stops when the last customer has ended.</p>
      {left === undefined ? null : (
        <p className="mt-1 text-muted-foreground">{stillOn(left)}</p>
      )}
    </div>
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
    <div role="status" data-testid="room" className={`${box} mt-4`}>
      {space ? (
        <>
          <p className="text-base font-semibold">{makeRoom(space)}</p>
          <p className="mt-1 text-muted-foreground">{COUNTS_DOWN}</p>
        </>
      ) : (
        <p className="text-base font-semibold">There is enough room now.</p>
      )}
    </div>
  );
}

function Status({ watch: { machine, end, failing } }: { watch: MachineWatch }) {
  if (end === "online") {
    return (
      <p className="flex items-center gap-2 text-base font-semibold">
        <Check className="h-5 w-5 shrink-0 text-accent-700 dark:text-accent-300" aria-hidden />
        <span className="min-w-0 break-words">{machine?.name ?? "It"} is online.</span>
      </p>
    );
  }
  if (end === "signed-out") {
    return (
      <p>
        You are signed out, so this page cannot look for the Mac.{" "}
        <Link href={"/account?callbackUrl=%2Fprovider" as Route} className="underline">
          Sign in again
        </Link>
        .
      </p>
    );
  }
  if (end === "expired") {
    return <p>The program on the Mac has not reported in yet. Look whether the Mac is awake and on the internet.</p>;
  }
  return (
    <div className="flex items-start gap-2">
      <Loader2 className="mt-0.5 h-4 w-4 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden />
      <p>
        {failing
          ? "The server does not answer at the moment. The page keeps trying."
          : "The program on the Mac starts again and reports in here in a moment."}
      </p>
    </div>
  );
}

function errorText(err: unknown): React.ReactNode {
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 401) {
    return (
      <>
        You are signed out.{" "}
        <Link href={SIGN_IN} className="underline">
          Sign in again
        </Link>
        .
      </>
    );
  }
  if (status === 429) return "You have tried too often. Try again in a few minutes.";
  return "ioGrid does not answer. Try again in a moment.";
}
