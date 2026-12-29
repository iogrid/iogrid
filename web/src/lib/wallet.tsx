"use client";

import * as React from "react";

import { ApiError, browserApi } from "@/lib/api";
import { WHOLE, type HomeAnswer, type HomeMac, type Missing, type Part } from "@/lib/home/answer";
import { inTime } from "@/lib/in-time";
import { listPhones, opensOne, type Phones } from "@/lib/phones";
import { signedOut } from "@/lib/signed-out";
import type { CustomerBalance, CustomerCredit, OwnerEarnings, OwnerTerms } from "@/lib/types";
import { useWorkspace } from "@/lib/use-workspace";

/**
 * What somebody has here, once: the tokens of the workspace, and in his own workspace also what he has
 * earned with his Macs and what has not left yet. All that shows it reads this one answer, so the top of
 * the page and the page never say two different amounts.
 */

export const WALLET_PAGE = "/balance";
const HOME = "/api/home";

/** How often the numbers are read again while somebody looks at them. */
const AGAIN = 20_000;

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

/** Null: that cannot be read. */
interface Answers {
  workspace: string;
  balance: Shown | null;
  /** The balance is an older one, or none: the last answer did not come. */
  failed: boolean;
  earnings: OwnerEarnings | null;
  macs: HomeMac[] | null;
  terms: OwnerTerms | null;
  phones: Phones | null;
  /** What did not answer the last time. */
  missing: Missing;
  /** When it came. */
  at: string;
}

const NOTHING: Missing = { balance: "silent", earnings: "silent", macs: "silent", phones: "silent" };
const refused = (e: unknown) => e instanceof ApiError && [401, 403, 404].includes(e.status);

/** `workspace`: null while it is not known, empty when it cannot be known. `person`: whose earnings they shall be. Those of somebody else do not come. */
function useAnswers(workspace: string | null, person: string | undefined, moved: string) {
  const [answers, setAnswers] = React.useState<Answers | null>(null);
  const [asked, again] = React.useReducer((n: number) => n + 1, 0);
  React.useEffect(() => {
    if (workspace === null) return;
    let gone = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const look = async () => {
      clearTimeout(timer);
      if (document.visibilityState !== "hidden") {
        const query = new URLSearchParams({ workspace_id: workspace, ...(person && { person }) });
        let came: HomeAnswer | null = null;
        let missing = NOTHING;
        try {
          came = await inTime(browserApi().get<HomeAnswer>(`${HOME}?${query}`));
          missing = came.missing;
        } catch (e) {
          if (gone) return;
          if (e instanceof ApiError && e.status === 401) signedOut();
          if (refused(e)) missing = { balance: "refused", earnings: "refused", macs: "refused", phones: "refused" };
        }
        if (gone) return;
        setAnswers((before) => {
          const last = before?.workspace === workspace ? before : null;
          // The answer, else the last one. But not after a refusal: then somebody else has signed in here, or nobody is, and the last one is not for him.
          const orLast = <T,>(part: Part, now: T | null | undefined, was: T | null | undefined): T | null =>
            now ?? (missing[part] === "refused" ? null : (was ?? null));
          return {
            workspace,
            balance: orLast("balance", came?.balance && { ...came.balance, moved }, last?.balance),
            failed: !came?.balance,
            // Beside a new balance old earnings make no sum. Beside the old one they do: the last one that was known.
            // And whoever has never earned anything misses nothing when this one answer does not come.
            earnings: orLast("earnings", came?.earnings, !came?.balance || last?.earnings?.earned.builds === 0 ? last?.earnings : null),
            macs: orLast("macs", came?.macs, last?.macs),
            terms: orLast("macs", came?.terms, last?.terms),
            phones: orLast("phones", came?.phones, last?.phones),
            missing,
            at: came?.balance ? came.as_of : (last?.at ?? ""),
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
  /** All of his Macs, and the phones of the workspace. Null: they are not known. */
  macs: HomeMac[] | null;
  /** What this person has answered to the terms for owners. */
  terms: OwnerTerms | null;
  phones: Phones | null;
  missing: Missing;
  /** When the balance came, as a time. Empty: never. */
  at: string;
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
  const { answers, again } = useAnswers(id ?? (error ? "" : null), person, moved);
  const own = all.some((w) => w.id === id && w.own === true);
  const wallet = React.useMemo<Wallet>(
    () => ({
      loading: !answers,
      balance: answers?.balance ?? null,
      failed: answers ? answers.failed : error !== null,
      earnings: answers?.earnings ?? null,
      macs: answers?.macs ?? null,
      terms: answers?.terms ?? null,
      phones: answers?.phones ?? null,
      missing: answers?.missing ?? {},
      at: answers?.at ?? "",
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

/** Whether one of us has stopped this balance: nothing of it can be used until he lets it go again. */
export const isStopped = ({ books, now }: Shown): boolean => books.frozen || !!now?.frozen;

/** Whether it is enough for a minute at the first price: for each phone, and for a build. */
function opens(balance: Shown): boolean {
  const has = total(balance);
  return has > 0n && has >= pricePerMinute(balance) && !isStopped(balance);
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
  /** Earned, and not in the balance yet: it stands apart from the sum. 0 as long as the sum still has it in it. */
  coming: bigint;
  /** What was bought or given. */
  bought: bigint | null;
  /** What he has earned and what has not left. Undefined: there is nothing of that kind here. */
  earned: bigint | null | undefined;
  /** What he has earned pays for phones and builds: the server says so. */
  usable: boolean;
}

/**
 * The two parts and their sum. As long as what he has earned is no part of the balance, it is counted on top.
 * As soon as the server says how much of the balance it is (`in_balance`), it can be used like bought tokens:
 * then the sum is what has arrived, and what still waits stands apart. What is held back is in no sum.
 * Whoever is paid to his own wallet has only that apart: it does not come here (`goes_to`).
 * What runs now is off the balance before it is off `in_balance`, so never more is earned than there is, and never less than nothing.
 */
export function sumOf({ balance, earnings, own }: Pick<Wallet, "balance" | "earnings" | "own">): Sum {
  const has = balance ? total(balance) : null;
  if (!own || earnings?.earned.builds === 0) return { all: has, coming: 0n, bought: has, earned: undefined, usable: false };
  if (!earnings) return { all: null, coming: 0n, bought: has, earned: null, usable: false };
  const comes = BigInt(earnings.waiting.amount) + BigInt(earnings.payable.amount);
  if (earnings.in_balance == null) {
    return { all: has === null ? null : has + comes, coming: 0n, bought: has, earned: comes, usable: false };
  }
  const said = BigInt(earnings.in_balance);
  const inside = has === null || said <= has ? said : has > 0n ? has : 0n;
  return { all: has, coming: comes, bought: has === null ? null : has - inside, earned: inside, usable: earnings.goes_to !== "wallet" };
}

/** The sum for a place that does not say that a number is an old one: there an old one is none. */
export const sumNow = (read: Wallet): Sum => sumOf(read.failed ? { ...read, balance: null } : read);

/** What to say when there is no sum. */
export const missing = ({ bought }: Sum) =>
  bought === null
    ? "Your balance cannot be read right now. Your tokens are not lost."
    : "What you earned cannot be read right now, so there is no sum here. Nothing of it is lost.";
