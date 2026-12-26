"use client";

import * as React from "react";

import { ApiError, browserApi } from "@/lib/api";
import { inTime } from "@/lib/in-time";
import { listPhones, opensOne } from "@/lib/phones";
import type { CustomerBalance, CustomerCredit, OwnerEarnings } from "@/lib/types";
import { useWorkspace } from "@/lib/use-workspace";

/**
 * What somebody has here, once: the tokens of the workspace, and in his own workspace also what he has
 * earned with his Macs and what has not left yet. All that shows it reads this one answer, so the top of
 * the page and the page never say two different amounts.
 */

export const WALLET_PAGE = "/customer/billing";
const EARNINGS = "/api/v1/provide/earnings";

/** How often the numbers are read again while somebody looks at them. */
const AGAIN = 20_000;

/** Less than nothing is possible: a payment was given back after its tokens were used. */
const AMOUNT = /^-?\d+$/;
const WHOLE = /^\d+$/;

/** An answer that is not a balance is a mistake to show, never "0 GRID". */
function right(b: CustomerBalance): CustomerBalance {
  if (!AMOUNT.test(b?.available) || !WHOLE.test(b.reserved) || !Array.isArray(b.lines)) {
    throw new Error("not a balance");
  }
  return b;
}

function rightEarnings(e: OwnerEarnings): OwnerEarnings {
  const sums = [e?.waiting, e?.payable, e?.held, e?.in_payout, e?.paid].map((sum) => sum?.amount);
  if (!sums.every((amount) => WHOLE.test(amount)) || !WHOLE.test(e.in_balance ?? "0") || typeof e.earned?.builds !== "number") {
    throw new Error("not earnings");
  }
  return e;
}

/**
 * The balance of a workspace. `now` counts the minutes of what runs now, and comes from the service
 * that starts builds. The books know them only when it has ended; without that service they
 * still say everything else, so the page stands on them. `moved` is what the purchases were
 * when it was read.
 */
export interface Shown {
  books: CustomerBalance;
  now: CustomerCredit | null;
  moved: string;
}

/** What the lines of the books come to, for each of the two. */
const booked = (b: CustomerBalance | CustomerCredit) => BigInt(b.available) + BigInt(b.reserved);

async function read(workspace: string, moved: string, once = false): Promise<Shown> {
  const api = browserApi();
  const [books, now] = await Promise.all([
    api.get<CustomerBalance>(`/api/v1/customer/billing/balance?workspace_id=${workspace}`),
    api.get<CustomerCredit>(`/api/v1/customer/credit?workspace_id=${workspace}`).catch(() => null),
  ]);
  if (!now || !AMOUNT.test(now.balance) || !AMOUNT.test(now.available)) return { books: right(books), now: null, moved };
  // Something was booked between the two answers: a phone would have two lines, or none.
  if (!once && WHOLE.test(now.reserved) && booked(right(books)) !== booked(now)) return read(workspace, moved, true);
  return { books: right(books), now, moved };
}

/** Null: that cannot be read. */
interface Answers {
  workspace: string;
  balance: Shown | null;
  /** The balance is an older one, or none: the last answer did not come. */
  failed: boolean;
  earnings: OwnerEarnings | null;
}

/** The answer, else the last one. But not after a refusal: then somebody else has signed in here, or nobody is, and the last one is not for him. */
function orLast<T>(answer: PromiseSettledResult<T>, last: T | null | undefined): T | null {
  if (answer.status === "fulfilled") return answer.value;
  const refused = answer.reason instanceof ApiError && [401, 403, 404].includes(answer.reason.status);
  return refused ? null : (last ?? null);
}

/** `person`: whose earnings they shall be. Those of somebody else do not come. */
function useAnswers(workspace: string | null, person: string | undefined, moved: string) {
  const [answers, setAnswers] = React.useState<Answers | null>(null);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    if (!workspace) return;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      if (document.visibilityState !== "hidden") {
        // Together: what goes from one to the other in between would be in both, or in none.
        const [balance, earnings] = await Promise.allSettled([
          inTime(read(workspace, moved)),
          inTime(browserApi().get<OwnerEarnings>(`${EARNINGS}${person ? `?person=${person}` : ""}`)).then(rightEarnings),
        ]);
        if (gone) return;
        setAnswers((before) => {
          const last = before?.workspace === workspace ? before : null;
          return {
            workspace,
            balance: orLast(balance, last?.balance),
            failed: balance.status === "rejected",
            // Whoever has never earned anything misses nothing when this one answer does not come.
            earnings: orLast(earnings, last?.earnings?.earned.builds === 0 ? last.earnings : null),
          };
        });
      }
      clearTimeout(timer);
      timer = setTimeout(look, AGAIN);
    };
    // Whoever comes back from his phone reads what is there now, not what was there before it.
    const seen = () => {
      if (document.visibilityState !== "hidden") void look();
    };
    const kept = (e: PageTransitionEvent) => {
      if (e.persisted) seen();
    };
    document.addEventListener("visibilitychange", seen);
    window.addEventListener("pageshow", kept);
    void look();
    return () => {
      gone = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", seen);
      window.removeEventListener("pageshow", kept);
    };
  }, [workspace, person, moved, asked]);
  return { answers: answers?.workspace === workspace ? answers : null, again };
}

export interface Wallet {
  /** Neither has answered yet. */
  loading: boolean;
  balance: Shown | null;
  failed: boolean;
  /** What the person has earned, whatever workspace the page shows. */
  earnings: OwnerEarnings | null;
  /** The workspace is the person's own, so what he has earned belongs to this wallet. */
  own: boolean;
  again: () => void;
  /** Anything that changes when a purchase has changed the balance: then all is read again at once. */
  setMoved: (moved: string) => void;
}

const Context = React.createContext<Wallet | null>(null);

/** Reads it once for all that is inside, for the workspace that the page is about. */
export function WalletProvider({ children }: { children: React.ReactNode }) {
  const { id, error, all, person } = useWorkspace();
  const [moved, setMoved] = React.useState("");
  const { answers, again } = useAnswers(id, person, moved);
  const own = all.some((w) => w.id === id && w.own === true);
  const wallet = React.useMemo<Wallet>(
    () => ({
      loading: !answers && !error,
      balance: answers?.balance ?? null,
      failed: answers ? answers.failed : error !== null,
      earnings: answers?.earnings ?? null,
      own,
      again,
      setMoved,
    }),
    [answers, error, own, again],
  );
  return <Context.Provider value={wallet}>{children}</Context.Provider>;
}

export function useWallet(): Wallet {
  const wallet = React.useContext(Context);
  if (!wallet) throw new Error("useWallet needs a WalletProvider around it");
  return wallet;
}

/** The balance of the workspace, with what is held for what runs now. */
export const total = ({ books, now }: Shown) =>
  now ? BigInt(now.balance) : BigInt(books.available) + BigInt(books.reserved);

/** What a minute costs, 0 when nobody can say it. */
export const pricePerMinute = ({ books }: Shown) =>
  WHOLE.test(books.price_per_minute) ? BigInt(books.price_per_minute) : 0n;

/** Whether it is enough for a minute at the first price: for each phone, and for a build. */
function opens(balance: Shown): boolean {
  const has = total(balance);
  return has > 0n && has >= pricePerMinute(balance) && !balance.books.frozen && !balance.now?.frozen;
}

/** Whether he can open a phone. With less than such a minute the cards of his phones say it, each with its own price. */
export function useOpens(workspace: string, balance: Shown | null): boolean {
  const [one, setOne] = React.useState(false);
  const enough = balance !== null && opens(balance);
  const asks = balance !== null && !enough;
  React.useEffect(() => {
    if (!asks) return;
    let gone = false;
    listPhones(workspace)
      .then((all) => !gone && setOne(opensOne(all)))
      .catch(() => {}); // then he is led to more tokens, and from there to his phones
    return () => {
      gone = true;
    };
  }, [asks, workspace]);
  return enough || (asks && one);
}

export interface Sum {
  /** All of it. Null: a part of it cannot be read, and then there is no sum. */
  all: bigint | null;
  /** What was bought or given. */
  bought: bigint | null;
  /** What he has earned and what has not left. Undefined: there is nothing of that kind here. */
  earned: bigint | null | undefined;
  /** What he has earned pays for phones and builds: the server says so. */
  usable: boolean;
}

/**
 * The two parts and their sum. What he has earned and what goes to his own wallet some day is no part of
 * the balance, until the server says how much of the balance it is (`in_balance`). From then on it can be
 * used like bought tokens, and only what still waits comes on top. What is held back is in no sum.
 * What runs now is off the balance before it is in `in_balance`, so never more is earned than there is.
 * Every page that shows the two parts takes them from here.
 */
export function sumOf({ balance, earnings, own }: Pick<Wallet, "balance" | "earnings" | "own">): Sum {
  const has = balance ? total(balance) : null;
  if (!own || earnings?.earned.builds === 0) return { all: has, bought: has, earned: undefined, usable: false };
  if (!earnings) return { all: null, bought: has, earned: null, usable: false };
  const comes = BigInt(earnings.waiting.amount) + BigInt(earnings.payable.amount);
  const said = BigInt(earnings.in_balance ?? "0");
  const inside = has === null || said <= has ? said : has > 0n ? has : 0n;
  return {
    all: has === null ? null : has + comes,
    bought: has === null ? null : has - inside,
    earned: comes + inside,
    usable: earnings.in_balance != null && earnings.goes_to !== "wallet",
  };
}

/** The sum for a place that does not say that a number is an old one: there an old one is none. */
export const sumNow = (read: Wallet): Sum => sumOf(read.failed ? { ...read, balance: null } : read);

/** What to say when there is no sum. */
export const missing = ({ bought }: Sum) =>
  bought === null
    ? "Your balance cannot be read right now. Your tokens are not lost."
    : "What you earned with a Mac cannot be read right now, so there is no sum here. Nothing of it is lost.";
