"use client";

import * as React from "react";
import { isPhone } from "@/components/wallet/get-wallet";
import { WalletProblem, type Problem } from "@/components/wallet/problem";
import { Button, ButtonLink, Sheet } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { formatWhen } from "@/lib/format";
import { goes } from "@/lib/home/keep";
import { SIZE, qrPath } from "@/lib/install/qr";
import type { OwnerWallet, PingAsk } from "@/lib/types";
import { useSettled } from "@/lib/use-settled";

export const WALLET = "/api/v1/provide/earnings/wallet";
const CONNECT = `${WALLET}/connect`;
/** Where this tab keeps its ask, for a reload and for the way back from Ping. */
const ASKED = "iogrid.connects-ping";
/** How often the page looks whether Ping has answered. */
const AGAIN = 2_000;

export const lastFour = (address: string) => address.slice(-4);

/**
 * Connects a Ping wallet, and disconnects any wallet (ADR 0009, section 5.1). Ping answers a code, and
 * whoever sees the code can answer it with a wallet of his own. So the wallet is his only when
 * he says yes here, in the browser that made the code.
 */
export function PingWallet({
  mine,
  onChange,
  here,
  first = false,
  heading = "h3",
}: {
  mine: OwnerWallet;
  /** `words`: what became of it, for a page that puts something else where this part stood. */
  onChange: (mine: OwnerWallet, words?: string) => void;
  /** This page, for a new sign-in. */
  here: string;
  /** Connecting is the first thing to do here. */
  first?: boolean;
  /** Its place among the headings of the page. */
  heading?: "h2" | "h3";
}) {
  const [asked, setAsked] = React.useState<PingAsk | null>(null);
  const [silent, setSilent] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [asks, setAsks] = React.useState(false);
  const [problem, setProblem] = React.useState<Problem | null>(null);
  const [done, setDone] = React.useState("");
  const news = React.useRef<HTMLParagraphElement>(null);
  // The ask to which he has said yes. While he has no answer to that, nobody knows whether it is connected.
  const said = React.useRef("");
  const change = React.useRef(onChange);
  change.current = onChange;

  // The button that he pressed is gone.
  React.useEffect(() => {
    if (done) news.current?.focus();
  }, [done]);

  const show = React.useCallback((next: PingAsk | null) => {
    remember(next?.id);
    setAsked(next);
    setSilent(false);
  }, []);
  const connected = React.useCallback(
    (now: OwnerWallet) => {
      show(null);
      change.current(now);
      if (now.wallet) setDone(`The wallet that ends in ${lastFour(now.wallet.address)} is connected.`);
    },
    [show],
  );

  // After a reload the ask of this tab goes on.
  React.useEffect(() => {
    const id = remembered();
    if (!id) return;
    let gone = false;
    browserApi()
      .get<PingAsk>(`${CONNECT}/${id}`)
      .then(
        (now) => {
          if (!gone) show(now.state === "waiting" || now.state === "proven" ? now : null);
        },
        () => {}, // he can press the button again
      );
    return () => {
      gone = true;
    };
  }, [show]);

  const waits = asked?.state === "waiting" ? asked.id : undefined;
  React.useEffect(() => {
    if (!waits) return;
    let gone = false;
    let asking = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      if (asking || document.hidden) return;
      clearTimeout(timer);
      asking = true;
      try {
        const now = await browserApi().get<PingAsk>(`${CONNECT}/${waits}`);
        // He has said yes in another tab.
        const wallet = now.state === "connected" ? await browserApi().get<OwnerWallet>(WALLET) : null;
        if (gone) return;
        if (wallet) connected(wallet);
        else {
          setAsked(now);
          setSilent(false);
        }
      } catch {
        if (!gone) setSilent(true);
      }
      asking = false;
      if (!gone) timer = setTimeout(look, AGAIN);
    };
    timer = setTimeout(look, AGAIN);
    document.addEventListener("visibilitychange", look);
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", look);
    };
  }, [waits, connected]);

  async function step(what: () => Promise<void>) {
    setBusy(true);
    setProblem(null);
    setDone("");
    try {
      await what();
    } catch (err) {
      const code = err instanceof ApiError ? err.code : "";
      if (code === "ask_expired" && asked) show({ id: asked.id, state: "too_old" });
      else if (code === "wallet_taken" || code === "bad_wallet") show(null);
      if (code !== "ask_expired") setProblem({ text: inPlainWords(err), signIn: code === "sign_in_again" });
    } finally {
      setBusy(false);
      setAsks(false);
    }
  }
  const ask = () => step(async () => show(await browserApi().post<PingAsk>(CONNECT, {})));
  const yes = (id: string) =>
    step(async () => {
      said.current = id;
      connected(await browserApi().post<OwnerWallet>(`${CONNECT}/${id}`, {}));
    });
  const no = (id: string, words: string) =>
    step(async () => {
      let now: OwnerWallet | undefined;
      try {
        now = await browserApi().del<OwnerWallet>(`${CONNECT}/${id}`);
      } catch (err) {
        // Without his yes it is worth nothing, also when this does not arrive.
        if (said.current === id) throw err;
      }
      // A yes may have arrived before, from here or from another tab: then the wallet is his.
      if (now?.wallet && now.wallet.id !== mine.wallet?.id) return connected(now);
      show(null);
      setDone(words);
    });
  const disconnect = (id: string) =>
    step(async () => {
      const now = await browserApi().post<OwnerWallet>(`${WALLET}/disconnect`, { id });
      // To a wallet that he connects one day, nothing goes by itself before he says so.
      const back = await goes("balance").then(
        () => "",
        () => " If what your Macs earn went to it by itself, that now waits for your next wallet.",
      );
      const words = `Your wallet is disconnected. Nothing more is sent to it.${back}`;
      change.current(now, words);
      setDone(words);
    });

  const { wallet } = mine;
  // The question comes by itself, where other buttons stood, and so does "Disconnect" after his answer.
  const ready = useSettled(`${asked?.state} ${wallet?.id}`);
  const waiting = busy || !ready;
  return (
    <div style={{ marginTop: 14 }}>
      <p ref={news} tabIndex={-1} role="status" className={done ? "outline-none" : "vh"} style={done ? { marginBottom: 14 } : undefined}>
        {done}
      </p>
      {asked ? (
        <Asked
          heading={heading}
          asked={asked}
          silent={silent}
          busy={waiting}
          replaces={wallet?.address}
          onYes={() => yes(asked.id)}
          onNo={(words) => no(asked.id, words)}
          onAgain={ask}
        />
      ) : (
        <div className="row">
          {mine.connects_ping && !wallet?.ping ? (
            <Button look={first ? "full" : "line"} disabled={waiting} onClick={ask}>
              Connect my Ping wallet
            </Button>
          ) : null}
          {wallet ? (
            <Button look="line" disabled={waiting} onClick={() => setAsks(true)} about={`the wallet that ends in ${lastFour(wallet.address)}`}>
              Disconnect
            </Button>
          ) : null}
        </div>
      )}
      {wallet ? (
        <Sheet open={asks} title={`Disconnect the wallet that ends in ${lastFour(wallet.address)}?`} onClose={() => setAsks(false)}>
          <p className="soft">Then nothing more is sent to it. What is in it stays yours.</p>
          <div className="row" style={{ marginTop: 20 }}>
            <Button onClick={() => setAsks(false)}>Keep it</Button>
            <Button look="line" busy={busy} onClick={() => disconnect(wallet.id)}>
              Disconnect
            </Button>
          </div>
        </Sheet>
      ) : null}
      <WalletProblem problem={problem} here={here} />
    </div>
  );
}

/** One ask, from the code to his yes. */
function Asked({
  asked: { state, link, starts_with, ends_in, good_until },
  silent,
  busy,
  replaces,
  onYes,
  onNo,
  onAgain,
  heading: Heading,
}: {
  asked: PingAsk;
  heading: "h2" | "h3";
  silent: boolean;
  busy: boolean;
  replaces?: string;
  onYes: () => void;
  onNo: (words: string) => void;
  onAgain: () => void;
}) {
  const id = React.useId();
  const box = React.useRef<HTMLDivElement>(null);
  const head = React.useRef<HTMLHeadingElement>(null);
  // The next step begins at its question, but not while he does something else on this page.
  React.useEffect(() => {
    const on = document.activeElement;
    if (!on || on === document.body || box.current?.contains(on)) head.current?.focus();
  }, [state]);

  const code = link && qrPath(link);
  const title =
    state === "proven" ? `Connect the wallet that starts with ${starts_with} and ends in ${ends_in}?` : state === "too_old" ? "This code is no longer good." : "Connect your Ping wallet";
  const cancel = (word: string) => (
    <Button look="line" disabled={busy} onClick={() => onNo("Nothing was connected.")}>
      {word}
    </Button>
  );
  return (
    <div ref={box} role="group" aria-labelledby={id} className="card" style={{ maxWidth: "36rem" }}>
      <Heading id={id} ref={head} tabIndex={-1} className="h3 outline-none">
        {title}
      </Heading>
      <p role="status" className="vh">
        {state === "waiting" ? "" : title}
      </p>

      {state === "proven" ? (
        <>
          <p className="soft" style={{ marginTop: 6 }}>
            Ping shows you the same eight characters. GRID can be sent to this wallet, nothing can be taken from it.
            {replaces && !(replaces.startsWith(starts_with ?? "") && lastFour(replaces) === ends_in)
              ? ` It takes the place of the one that starts with ${replaces.slice(0, 4)} and ends in ${lastFour(replaces)}.`
              : ""}
          </p>
          <div className="row" style={{ marginTop: 16 }}>
            <Button disabled={busy} onClick={onYes}>
              Yes
            </Button>
            {cancel("No, this is not my wallet")}
          </div>
        </>
      ) : state === "too_old" ? (
        <div className="row" style={{ marginTop: 16 }}>
          <Button disabled={busy} onClick={onAgain}>
            Get a new one
          </Button>
          {cancel("Cancel")}
        </div>
      ) : (
        <>
          {/* This part comes after a press, so there is a navigator. */}
          {isPhone() ? (
            <>
              <p className="soft" style={{ margin: "6px 0 14px" }}>
                Ping asks you once. Then come back to this page.
              </p>
              <ButtonLink plain href={link ?? ""}>
                Open Ping
              </ButtonLink>
            </>
          ) : (
            <>
              <p className="soft" style={{ marginTop: 6 }}>
                {code ? "Point the camera of your phone at this code. Ping asks you once." : "Open this page on your phone."}
              </p>
              {code ? (
                // Black on white in the dark too: not every camera reads it the other way round.
                <svg viewBox={`-4 -4 ${SIZE + 8} ${SIZE + 8}`} className="mt-3 size-56 max-w-full rounded" role="img" aria-label="QR code that opens Ping">
                  <path d={`M-4-4h${SIZE + 8}v${SIZE + 8}h-${SIZE + 8}z`} fill="#fff" />
                  <path d={code} fill="#000" shapeRendering="crispEdges" />
                </svg>
              ) : null}
              <p style={{ marginTop: 14 }}>
                <a href={link}>Ping is on this device</a>
              </p>
            </>
          )}
          {link ? <CopyLink link={link} /> : null}
          <p className="soft" style={{ marginTop: 14 }}>
            This page goes on by itself.{good_until ? ` The code is good until ${formatWhen(good_until)}.` : ""}
          </p>
          <p role="status" className={silent ? "soft" : "vh"}>
            {silent ? "There is no answer right now. This page keeps trying." : ""}
          </p>
          <div className="row" style={{ marginTop: 14 }}>
            {cancel("Cancel")}
          </div>
        </>
      )}
    </div>
  );
}

/** For a Ping on one of his phones at ioGrid: a link comes into such a phone only by hand. */
function CopyLink({ link }: { link: string }) {
  const [said, setSaid] = React.useState("");
  const copy = async () => {
    setSaid("");
    try {
      await navigator.clipboard.writeText(link);
      setSaid("The link is copied.");
    } catch {
      setSaid("Your browser did not copy it. Hold the link above, or click it with the right button, and copy it there.");
    }
  };
  return (
    <div style={{ marginTop: 14 }}>
      <p className="soft">Is Ping on one of your phones at ioGrid? Copy the link, then paste it there: “Menu”, “Open a link”.</p>
      <Button look="line" small onClick={copy} style={{ marginTop: 8 }}>
        Copy the link
      </Button>
      <p role="status" className="soft">
        {said}
      </p>
    </div>
  );
}

/** What went wrong, and what he can do now. */
function inPlainWords(err: unknown): string {
  if (!(err instanceof ApiError)) return "No connection. Try again.";
  switch (err.code) {
    case "sign_in_again":
      return err.message;
    case "wallet_taken":
      return "This wallet belongs to another ioGrid account. Nothing was changed.";
    case "bad_wallet":
      return "Nothing can be sent to this wallet. Nothing was changed.";
    case "nothing_to_undo":
      return "This is not your wallet any more. Load this page again.";
    default:
      return "That did not work. Try again in a moment.";
  }
}

// A browser can refuse to store anything. Then a reload begins anew.
function remember(id?: string) {
  try {
    if (id) sessionStorage.setItem(ASKED, id);
    else sessionStorage.removeItem(ASKED);
  } catch {}
}

/** He was in the middle of it when this tab was loaded again. */
export const isConnecting = () => remembered() !== null;

function remembered(): string | null {
  try {
    return sessionStorage.getItem(ASKED);
  } catch {
    return null;
  }
}
