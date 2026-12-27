"use client";

import * as React from "react";

import { whenOf } from "@/components/balance/words";
import { type Problem, WalletProblem } from "@/components/wallet/problem";
import { Button, ButtonLink, Choice, Head, Row, Rows, Section, Sheet, atMost, useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { useFresh } from "@/lib/use-while-seen";

const PATH = "/api/v1/me/leaving";
const HERE = "/you/leave";

/** What GET /api/v1/me/leaving answers. */
export interface LeavingAnswer {
  leaving: { asked_at: string; ends_at: string; gives_up: string; held: string; begun: boolean } | null;
  workspaces: { id: string; name: string; others: number; closed: boolean }[];
  open: { orders: number; topups: number; payouts: number; subscription: boolean; balance: string; earned: string };
}

interface InTheWay {
  key: string;
  title: string;
  more: string;
  way?: { href: string; word: string };
}

/** What has to end first, each with its way out. The balance is not here: it can be given up. */
export function inTheWay({ workspaces, open }: LeavingAnswer): InTheWay[] {
  const all: InTheWay[] = workspaces
    .filter((w) => w.others > 0)
    .map((w) => ({
      key: w.id,
      title: w.others === 1 ? `Somebody else uses the balance of ${w.name}` : `${w.others} others use the balance of ${w.name}`,
      more: "They would lose it without a word. Tell them, then take them out.",
      way: { href: `/you/team?${new URLSearchParams({ workspace: w.id })}`, word: "Look" },
    }));
  if (open.orders > 0)
    all.push({
      key: "orders",
      title: open.orders === 1 ? "A phone, a build or a program runs for you now" : `${open.orders} phones, builds or programs run for you now`,
      more: "Pause the phone, and stop the program. A build ends by itself, or you stop it.",
      way: { href: "/home", word: "Look" },
    });
  if (open.topups > 0)
    all.push({
      key: "topups",
      title: "A payment into your balance is on its way",
      more: "Wait until it is there, or cancel it. One that nobody pays ends by itself within the hour.",
      way: { href: "/balance", word: "Look" },
    });
  if (open.payouts > 0)
    all.push({
      key: "payouts",
      title: "GRID are on their way to your wallet",
      more: "Wait until they are there. You need not do anything for it.",
      way: { href: "/balance/earned", word: "Look" },
    });
  if (open.subscription)
    all.push({
      key: "subscription",
      title: "A card is still charged each month",
      more: "Write to us, and we end it. You cannot do that here yourself yet.",
    });
  return all;
}

/** Why it did not happen on its day. */
const HELD: Record<string, string> = {
  balance: "More GRID came in after you had asked. Use them, send them to your wallet, or give them up below. Your account stays until then.",
  others_in_team: "Somebody uses a balance of yours with you again. Take them out first. Your account stays until then.",
  orders: "Something ran for you on that day. We look again by ourselves.",
  topups: "A payment was on its way into your balance. We look again by ourselves.",
  payouts: "GRID were on their way to your wallet. We look again by ourselves.",
  subscription: "A card is still charged each month. Write to us, and we end it.",
  working: "A computer of yours worked for somebody on that day, and what it earns would have been lost. Pause it. We look again by ourselves.",
};

/** /you/leave: what goes, what stays, what has to end first, and seven days to change one's mind. */
export function LeavePage() {
  const { value, failed, ask } = useFresh<LeavingAnswer>(PATH);
  const say = useSay();
  const [gives, setGives] = React.useState("");
  const [asks, setAsks] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [problem, setProblem] = React.useState<Problem | null>(null);

  if (!value) {
    return (
      <Head title="Delete my account" back={{ href: "/you", word: "You" }}>
        <p role="status" className="soft" style={{ marginTop: 14 }}>
          {failed ? "We cannot see right now what would go with it, so nothing can be deleted. We ask again by ourselves." : "One moment, we look what would go with it."}
        </p>
      </Head>
    );
  }
  const { leaving, open } = value;
  const has = BigInt(open.balance) + BigInt(open.earned);
  // Given up is the amount that stood there when it was pressed, never more.
  const given = gives !== "" && BigInt(gives) >= has;
  const first = inTheWay(value);

  const step = async (what: () => Promise<unknown>, done: string) => {
    setBusy(true);
    setProblem(null);
    try {
      await what();
      say(done);
    } catch (err) {
      setProblem(trouble(err));
    } finally {
      setBusy(false);
      setAsks(false);
      ask();
    }
  };
  const go = () => step(() => browserApi().post(PATH, { gives_up: has > 0n ? gives : "0" }), "Written down. Until then nothing changes.");
  const keep = () => step(() => browserApi().del(PATH), "Your account stays.");

  if (leaving?.begun) {
    return (
      <Head title="Your account is being deleted." lead="It takes a few minutes, and nobody can stop it any more. You are then signed out here." back={{ href: "/you", word: "You" }} />
    );
  }
  const asksAgain = leaving?.held === "balance" && has > BigInt(leaving.gives_up);
  return (
    <>
      <Head
        title={!leaving ? "Delete my account" : leaving.held ? "Your account is still here." : `Your account goes: ${whenOf(leaving.ends_at)}.`}
        lead={
          !leaving
            ? "You have seven days to change your mind. Then it is gone for good."
            : leaving.held
              ? (HELD[leaving.held] ?? "Something stood in the way. We look again by ourselves.")
              : "Until then nothing changes, and one press keeps it."
        }
        back={{ href: "/you", word: "You" }}
      >
        {leaving ? (
          <>
            <div className="row" style={{ marginTop: 20 }}>
              <Button busy={busy && !asks} onClick={keep}>
                Keep my account
              </Button>
            </div>
            <WalletProblem problem={problem} here={HERE} />
          </>
        ) : null}
      </Head>
      {first.length > 0 ? (
        <Section id="first" title={leaving ? "What still has to end" : "First this has to end"}>
          <Rows label="What has to end first">
            {first.map(({ key, title, more, way }) => (
              <Row key={key} title={title} more={more}>
                {way ? (
                  <ButtonLink look="line" small href={way.href} about={title}>
                    {way.word}
                  </ButtonLink>
                ) : null}
              </Row>
            ))}
          </Rows>
        </Section>
      ) : null}
      <section className="sec">
        <div className="two">
          <div id="goes">
            <h2>What goes</h2>
            <Rows label="What goes">
              <Row title="You" more="Your address, your ways to sign in, where you are signed in, and the teams that you are in." />
              <Row title="Your phones" more="With everything that is saved on them, and the links that show them to others." />
              <Row title="Your builds, programs and keys" more="The apps, the files, the settings, what a program wrote, and every key: what works with one stops." />
              <Row title="Your computers" more="They are given back and work for nobody any more. Take the program off them yourself." />
            </Rows>
          </div>
          <div id="stays">
            <h2>What stays</h2>
            <Rows label="What stays">
              <Row title="What was paid and earned" more="Amounts and days, under a number in place of your name. The law makes us keep them." />
              <Row title="What went to your wallet" more="It is in your wallet, and that is yours alone." />
            </Rows>
          </div>
        </div>
      </section>
      {!leaving || asksAgain ? (
        <Section id="delete" title={asksAgain ? "Give up what came in" : "Delete it"}>
          {has > 0n ? (
            <>
              <p style={{ marginTop: 14, maxWidth: "62ch" }}>
                <b>
                  You still have <span className="num">{atMost(has)}</span> GRID.
                </b>{" "}
                <span className="soft">
                  Use them, or send them to your wallet first.
                  {BigInt(open.earned) > 0n ? ` ${atMost(BigInt(open.earned))} of them your computers have earned, and they are not in your balance yet.` : null}
                </span>
              </p>
              <div className="row" style={{ marginTop: 14 }}>
                <ButtonLink look="word" href="/balance/send">
                  Send them to my wallet
                </ButtonLink>
              </div>
              <div className="pick" style={{ marginTop: 14, maxWidth: 560 }}>
                <Choice
                  kind="checkbox"
                  name="gives"
                  value="all"
                  title={`I give up ${atMost(has)} GRID`}
                  more="Nobody can bring them back afterwards."
                  checked={given}
                  onChange={(e) => setGives(e.target.checked ? String(has) : "")}
                />
              </div>
            </>
          ) : null}
          <p className="soft" style={{ marginTop: 14, maxWidth: "62ch" }}>
            If a computer of yours works for others, pause it now: what it earns until the last day would keep the account open.{" "}
            <ButtonLink look="word" href="/macs">
              My computers
            </ButtonLink>
          </p>
          <div className="row" style={{ marginTop: 20 }}>
            <Button
              look="line"
              disabled={first.length > 0 || (has > 0n && !given)}
              onClick={() => {
                setProblem(null);
                setAsks(true);
              }}
            >
              {asksAgain ? "Give them up" : "Delete my account"}
            </Button>
          </div>
          {first.length > 0 ? (
            <p className="soft small" style={{ marginTop: 12 }}>
              This can be pressed once nothing stands above any more under “{leaving ? "What still has to end" : "First this has to end"}”.
            </p>
          ) : null}
          {leaving ? null : <WalletProblem problem={problem} here={HERE} />}
          <Sheet open={asks} title={asksAgain ? "Give them up?" : "Delete your account in seven days?"} onClose={() => setAsks(false)}>
            <p className="soft">
              {asksAgain ? "Your account is then deleted within minutes. " : "Until then you can keep it with one press. After that nobody can bring it back, we neither. "}
              {has > 0n ? `The ${atMost(has)} GRID go with it.` : null}
            </p>
            <div className="row" style={{ marginTop: 20 }}>
              <Button onClick={() => setAsks(false)}>Keep it</Button>
              <Button look="line" busy={busy} onClick={go}>
                {asksAgain ? "Give them up" : "Delete it in seven days"}
              </Button>
            </div>
          </Sheet>
        </Section>
      ) : null}
    </>
  );
}

function trouble(err: unknown): Problem {
  if (!(err instanceof ApiError)) return { text: "There is no connection right now. Try again." };
  switch (err.code) {
    case "sign_in_again":
      return { text: "Sign in once more first: this counts only within five minutes of a sign-in with a code or a link from your mail. Nothing was changed.", signIn: true };
    case "has_begun":
      return { text: "It has begun, and nobody can stop it any more." };
    case "balance":
      return { text: "More GRID came in meanwhile. Nothing was changed. Look at the amount, then press again." };
    case "orders":
    case "topups":
    case "payouts":
    case "subscription":
    case "others_in_team":
      return { text: "Something still has to end first. Nothing was changed. It stands above now." };
    default:
      return { text: "That did not work, and nothing was changed. Try again in a moment." };
  }
}
