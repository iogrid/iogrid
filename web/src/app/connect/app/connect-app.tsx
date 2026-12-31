"use client";

import * as React from "react";

import { Button, ButtonLink, Choice, Choices, Head, Input, Row, Rows } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { useWorkspace } from "@/lib/use-workspace";

const PLACE = "/api/v1/customer/connect";

/** What a program asks for, as build-gateway has it (docs/contracts/device-v1.md). */
interface Ask {
  /** What the program calls itself. Anybody can call a program anything. */
  name: string;
  scope: string;
  code: string;
  until: string;
  /** What all programs of a balance may cost in a day. Only with the scope programs. */
  grid_a_day?: string;
}

/** What a key of each kind is good for, in words. A kind that is not here is not given away with this page. */
const MAY: Record<string, { lead: string; what: string; after?: string; most?: (day?: string) => string }> = {
  ai: { lead: "use the AI of ioGrid", what: "Talk, listen and write with the AI of ioGrid. Nothing else." },
  programs: { lead: "run programs on ioGrid", what: "Start programs on computers of ioGrid, and use, see and stop all programs of this balance, also those that others have started. Nothing else.", after: "A program that runs goes on and costs until it is stopped, also when the key has ended. You see and stop them under “Computers”.", most: (day) => (day ? `At most ${day} GRID a day for all programs of this balance together, and never more than the balance.` : "Never more than the balance.") },
};

const GONE = "Nobody waits with this code. It is good for ten minutes and for one answer: start again in your program, and it shows a new one.";
const WRONG: Record<string, string> = {
  code_unknown: GONE,
  rate_limited: "Those were many tries. Wait ten minutes, then try again.",
  owner_or_admin_only: "Only its owner or an admin can say yes for this balance.",
  workspace_forbidden: "This balance is not one of yours any more.",
  programs_off: "ioGrid does not take programs for this balance yet, so nothing was given away.",
};
const wrong = (e: unknown) =>
  (e instanceof ApiError && WRONG[e.code]) || "That did not work, and nothing was given away. Try it again in a moment.";

/**
 * A program on somebody's own computer wants a key of a workspace, and the person says yes or no
 * (docs/adr/0023). The key goes to the program, never to this page.
 */
export function ConnectApp({ code, account }: { code: string; account: string }) {
  const [typed, setTyped] = React.useState(code);
  const [ask, setAsk] = React.useState<Ask>();
  const [busy, setBusy] = React.useState<"look" | "yes" | "no">();
  /** The browser has begun, and has looked for the code that came with the address. */
  const [ready, setReady] = React.useState(false);
  const [mistake, setMistake] = React.useState<{ text: string; times: number }>();
  const [said, setSaid] = React.useState<"yes" | "no">();
  const fail = (text: string) => setMistake((m) => ({ text, times: (m?.times ?? 0) + 1 }));

  const look = React.useCallback(async (it: string) => {
    setBusy("look");
    setMistake(undefined);
    try {
      const found = await browserApi().post<Ask>(`${PLACE}/look`, { code: it });
      if (MAY[found.scope]) setAsk(found);
      else fail("This page does not know what the program asks for. Load it again, then try once more.");
    } catch (e) {
      fail(wrong(e));
    }
    setBusy(undefined);
  }, []);
  // The program has opened this page with its code. React calls an effect twice in development, and one look is enough.
  const looked = React.useRef(false);
  React.useEffect(() => {
    if (looked.current) return;
    looked.current = true;
    void (code ? look(code) : Promise.resolve()).then(() => setReady(true));
  }, [code, look]);

  const answer = async (yes: boolean, workspace?: string) => {
    if (!ask) return;
    setBusy(yes ? "yes" : "no");
    setMistake(undefined);
    try {
      await browserApi().post(PLACE, { code: ask.code, yes, ...(yes && { workspace_id: workspace }) });
      setSaid(yes ? "yes" : "no");
    } catch (e) {
      fail(wrong(e));
      if (e instanceof ApiError && e.code === "code_unknown") {
        setAsk(undefined);
        setTyped("");
      }
    }
    setBusy(undefined);
  };

  // What the server sends has no style of its own: the policy of this page (src/middleware.ts) would leave it out.
  if (!ready) {
    return (
      <Head title="Connect a program">
        <p role="status" className="soft">
          One moment.
        </p>
      </Head>
    );
  }
  if (ask && said === "yes") {
    return (
      <Head live tone="sun" on title="Connected." lead={`Go back to ${ask.name}. It goes on by itself, and you can close this page.`}>
        <p style={{ marginTop: 22 }}>
          <ButtonLink look="word" href="/builds">
            See or end its key
          </ButtonLink>
        </p>
      </Head>
    );
  }
  if (ask && said === "no") {
    return <Head live title="Not connected." lead={`${ask.name} gets nothing. You can close this page.`} />;
  }
  if (ask) return <Question ask={ask} account={account} busy={busy} mistake={mistake} answer={answer} />;
  return (
    <Head title="Connect a program" lead="A program on your computer that wants to use ioGrid shows you a code. Type it here.">
      <form
        style={{ marginTop: 24, maxWidth: "22rem" }}
        onSubmit={(e) => {
          e.preventDefault();
          if (busy) return;
          if (typed.trim()) void look(typed);
          else fail("Type the code first.");
        }}
      >
        <Input
          label="The code"
          hint="Eight letters, like BCDF-GHJK."
          value={typed}
          maxLength={20}
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          mistake={mistake?.text}
          asked={mistake?.times}
          onChange={(e) => setTyped(e.target.value)}
        />
        <p style={{ marginTop: 16 }}>
          <Button type="submit" busy={busy === "look"}>
            Go on
          </Button>
        </p>
      </form>
    </Head>
  );
}

/**
 * Whether this page has been in front for a second without a break. Somebody else's page can lead itself here behind a
 * small window of its own and ask for a double click: the first closes the window, and the second would be our yes.
 * A window that floats above all others takes no focus away, so the second also begins again when a mouse comes in, and
 * with each press that is too early. Such a press lands here, so the page is in front, also in a browser that does not say so.
 */
function useInFront() {
  const [is, setIs] = React.useState(false);
  React.useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    let ready = false;
    const begin = (pressed = false) => {
      clearTimeout(timer);
      ready = false;
      setIs(false);
      if (document.visibilityState !== "visible" || !(pressed || document.hasFocus())) return;
      timer = setTimeout(() => {
        ready = true;
        setIs(true);
      }, 1_000);
    };
    begin();
    const stop = new AbortController();
    const { signal } = stop;
    // The first four come only for the window and the page themselves, and not for what is in it.
    window.addEventListener("focus", () => begin(), { signal });
    window.addEventListener("blur", () => begin(), { signal });
    document.addEventListener("visibilitychange", () => begin(), { signal });
    document.documentElement.addEventListener("pointerenter", (e) => e.pointerType === "mouse" && begin(true), { signal });
    document.addEventListener("pointerdown", () => ready || begin(true), { signal, capture: true });
    return () => {
      clearTimeout(timer);
      stop.abort();
    };
  }, []);
  return is;
}

function Question({
  ask,
  account,
  busy,
  mistake,
  answer,
}: {
  ask: Ask;
  account: string;
  busy?: string;
  mistake?: { text: string; times: number };
  answer: (yes: boolean, workspace?: string) => Promise<void>;
}) {
  const { id, all, error } = useWorkspace();
  const inFront = useInFront();
  const [picked, setPicked] = React.useState<string>();
  const pays = picked ?? id ?? undefined;
  const nameOf = (w: { name: string; own?: boolean }) => (w.own ? "My own" : w.name);
  const may = MAY[ask.scope]!;
  return (
    <Head title={`Connect “${ask.name}”?`} lead={`A program that calls itself ${ask.name} wants to ${may.lead}, and you pay for it from your balance.`}>
      <div style={{ maxWidth: "42rem" }}>
        <p style={{ marginTop: 22 }}>Does it show this code?</p>
        <p data-testid="its-code" style={{ fontSize: "2rem", fontWeight: 700, letterSpacing: "0.08em" }}>
          {ask.code}
        </p>
        <p style={{ marginTop: 8 }}>
          <b>Say yes only if you have just started this yourself,</b> and the code is the same. If somebody has sent you here, say no: they would spend your balance.
        </p>
        <Rows label="What a yes means">
          <Row title="What it may do" more={may.what} />
          <Row title="How long" more={`Until you end the key “${ask.name}” under “Builds and keys”.`} />
          {may.after ? <Row title="What stays" more={may.after} /> : null}
          {may.most ? <Row title="What it can cost" more={may.most(ask.grid_a_day)} /> : null}
          <Row title="Who pays" more={all.length > 1 ? "The balance that you choose here." : `Your balance${account ? `, ${account}` : ""}.`} />
        </Rows>
        {all.length > 1 ? (
          <div style={{ marginTop: 16 }}>
            <Choices label="Who pays">
              {all.map((w) => (
                <Choice key={w.id} name="pays" value={w.id} title={nameOf(w)} checked={w.id === pays} onChange={() => setPicked(w.id)} />
              ))}
            </Choices>
          </div>
        ) : null}
        {error ? (
          <p role="alert" className="mistake">
            Your balance cannot be reached right now. Load this page again in a moment.
          </p>
        ) : null}
        {mistake ? (
          <p key={mistake.times} role="alert" className="mistake">
            {mistake.text}
          </p>
        ) : null}
        <div className="row" style={{ marginTop: 24 }}>
          <Button busy={busy === "yes"} disabled={!pays || !inFront || busy === "no"} onClick={() => void answer(true, pays)}>
            Yes, connect it
          </Button>
          <Button look="line" busy={busy === "no"} disabled={busy === "yes"} onClick={() => void answer(false)}>
            No
          </Button>
        </div>
      </div>
    </Head>
  );
}
