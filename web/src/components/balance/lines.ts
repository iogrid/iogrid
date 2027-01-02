import type { LedgerLine } from "@/design";
import { nameOf, paidFor, type TopUp } from "@/components/balance/shop";
import { transactionUrl } from "@/lib/solana/explorer";
import type { BalanceLine, CustomerCredit } from "@/lib/types";
import { dayOf, dollars, many, monthOf, whenOf } from "./words";

/** So many lines of each kind the server gives at most. A kind that is full may have older ones. */
export const FULL = 50;

const kindOf = (l: BalanceLine) => (l.kind === "earned" || l.kind === "storage" || l.kind === "vpn_gb" ? l.kind : "usual");
const utcDay = (iso: string) => iso.slice(0, 10);
const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);
/** "a", "a and b", "a, b and c". */
const together = (all: string[], and = " and ") => (all.length > 1 ? `${all.slice(0, -1).join(", ")}${and}${all.at(-1)}` : (all[0] ?? ""));

/**
 * Below this line the list may have gaps: older lines of a kind exist that it does not hold.
 * Undefined: the list holds everything.
 */
function gapBelow(lines: BalanceLine[]): number | undefined {
  const oldest = ["usual", "storage", "vpn_gb", "earned"].flatMap((kind) => {
    const of = lines.filter((l) => kindOf(l) === kind);
    return of.length >= FULL ? [Math.min(...of.map((l) => l.id))] : [];
  });
  return oldest.length ? Math.max(...oldest) : undefined;
}

/**
 * What somebody had after each line. The books are the sum of all lines, so it is counted back from what
 * he has now. Null where that is not known: below a gap; and below what his Mac earned, for the rest of that
 * day, because that line is the sum of a day whose hours are not told.
 */
export function thenHad(lines: BalanceLine[], has: bigint): Map<number, bigint | null> {
  const gap = gapBelow(lines);
  const then = new Map<number, bigint | null>();
  let rest = has;
  let summed = "";
  for (const line of lines) {
    const known = (gap === undefined || line.id >= gap) && utcDay(line.at) !== summed;
    then.set(line.id, known ? rest : null);
    rest -= BigInt(line.amount);
    if (line.kind === "earned") summed = utcDay(line.at);
  }
  return then;
}

export interface Names {
  /** The name of his Mac, when he has one and no other. */
  mac?: string;
  /** Where the receipt of a purchase is. */
  receipt: (topup: string) => string;
}

/** What a line is, and what there is to say about it. */
export function title(l: BalanceLine, names: Pick<Names, "mac"> = {}): [string, string?] {
  const minutes = many(l.minutes ?? 0, "minute");
  // Whose wallet it was, only the owner and he himself hear.
  const wallet = l.ends_in ? `The wallet that ends in ${l.ends_in}.` : "The wallet of a member.";
  switch (l.kind) {
    case "topup":
      return ["Bought", "Paid with Ping."];
    case "grant":
      return ["A present", "From ioGrid."];
    case "takeback":
      return ["Money back", "You got this payment back."];
    case "refund":
      return [l.ai ? "AI models" : l.program ? "A program" : l.phone ? "A phone" : "An app", "Given back to you."];
    case "close":
      if (l.ai) return ["AI models", "What they answered."];
      if (l.program) return ["A program", `Ran for ${minutes}.`];
      return l.phone ? ["A phone", `Open for ${minutes}.`] : ["An app", `Built for ${minutes}.`];
    case "storage":
      return ["A phone", `Kept for a day${l.gb ? `, ${l.gb} GB` : ""}.`];
    case "vpn":
      return ["The VPN", "A month without a limit."];
    case "vpn_gb":
      return ["The VPN", "What your devices used that day."];
    case "send":
      return ["Sent to a wallet", l.state === "on_its_way" ? `${wallet} On its way.` : wallet];
    case "send_back":
      return ["Came back", ["It did not arrive.", l.reason ? `${capital(l.reason)}.` : "", wallet].filter(Boolean).join(" ")];
    case "earned": {
      const what = [
        l.builds ? many(l.builds, "app") : "",
        l.phones ? many(l.phones, "phone") : "",
        l.programs ? many(l.programs, "program") : "",
        l.ai ? "AI models" : "",
      ].filter(Boolean);
      return [names.mac ?? (l.programs || l.ai ? "Your computer" : "Your Mac"), what.length ? `Worked for ${together(what)}.` : undefined];
    }
    default:
      return ["Changed"];
  }
}

/** What a Mac earned, what a phone kept and what the VPN used is booked by the day, everything else by the minute. */
export const whenLine = ({ kind, at }: Pick<BalanceLine, "kind" | "at">) => (kind === "earned" || kind === "storage" || kind === "vpn_gb" ? dayOf(at) : whenOf(at));

export interface Line extends LedgerLine {
  /** When it was, to put it into its month. */
  at: string;
  kind: string;
  /** The order that it came from, and what was paid for it, where that is known. */
  paid?: { id: string; price?: number; currency: string };
}

/** The days of one month that phones were kept, with nothing between them, are one line. */
function daysTogether(lines: Line[]): Line[] {
  const all: (Line & { days?: { many: number; first: string } })[] = [];
  for (const line of lines) {
    const last = all.at(-1);
    if (line.kind === "storage" && last?.kind === "storage" && monthOf(line.at) === monthOf(last.at)) {
      const before = last.days ?? { many: 1, first: last.at };
      // Two phones have two lines for the same day.
      const days = before.many + (utcDay(line.at) === utcDay(before.first) ? 0 : 1);
      all[all.length - 1] = {
        ...last,
        days: { many: days, first: line.at },
        amount: last.amount + line.amount,
        more: days === 1 ? "Kept for a day." : `Kept for ${days} days.`,
      };
    } else {
      all.push(line);
    }
  }
  return all;
}

/** "8.00 dollars, paid with Ping." Without a price where it is not known. Which one of two was late, the order does not say. */
function paid({ id, currency, late, twice }: TopUp, price?: number): Pick<Line, "more" | "paid"> {
  const how = late && !twice ? "paid late with Ping." : "paid with Ping.";
  return { more: price === undefined ? capital(how) : `${dollars(price, currency)}, ${how}`, paid: { id, currency, price } };
}

/** One payment: each has its own line. One of us can book another amount by hand, and then its price is not known here. */
const paidOnce = (t: TopUp, amount: string) => paid(t, amount === t.amount ? t.price : undefined);

/** An order of which only the sum of its payments is known here. That sum is what is left, and the price was for all of it. */
function paidInAll(t: TopUp): Pick<Line, "more" | "paid"> {
  const price = t.taken_back === "0" ? paidFor(t).price : undefined;
  return { ...paid(t, price), ...(price === undefined && t.twice && { more: "Paid with Ping, more than once." }) };
}

/** Everything that has changed the balance, newest first. */
export function history({
  lines,
  has,
  topups,
  names,
  network,
}: {
  lines: BalanceLine[];
  /** The sum of the books: what is free and what is set aside. */
  has: bigint;
  topups: TopUp[];
  names: Names;
  /** Where everybody can see what has left for a wallet. */
  network?: string;
}): Line[] {
  const then = thenHad(lines, has);
  const bought = new Map(topups.map((t) => [t.id, t]));
  const all: Line[] = lines.map((l) => {
    const [name, about] = title(l, names);
    const top = l.topup ? bought.get(l.topup) : undefined;
    return {
      id: String(l.id),
      kind: l.kind,
      at: l.at,
      amount: BigInt(l.amount),
      then: then.get(l.id) ?? null,
      title: name,
      more: about,
      when: whenLine(l),
      ...(l.kind === "topup" && top && paidOnce(top, l.amount)),
      link:
        l.kind === "topup" && top
          ? { href: names.receipt(top.id), word: "receipt" }
          : l.signature && network
            ? { href: transactionUrl(l.signature, network), word: "see the transfer" }
            : undefined,
    };
  });
  // A purchase from before the oldest line of the list is not lost: it stands where its day is.
  const told = new Set(lines.map((l) => l.topup));
  for (const t of topups) {
    if (told.has(t.id) || BigInt(t.added) <= 0n || nameOf(t) !== "In your balance") continue;
    const line: Line = {
      id: `order-${t.id}`,
      kind: "topup",
      at: t.created_at,
      amount: BigInt(t.added),
      then: null,
      title: "Bought",
      ...paidInAll(t),
      when: `Ordered ${whenOf(t.created_at)}`, // when it was paid is no longer known here
      link: { href: names.receipt(t.id), word: "receipt" },
    };
    const place = all.findIndex((l) => l.at < line.at);
    if (place < 0) all.push(line);
    else all.splice(place, 0, line);
  }
  return daysTogether(all);
}

export interface Month {
  name: string;
  lines: Line[];
  /** What came and what went in it. Only of a month of which every line is there. */
  sums?: { came: bigint; went: bigint };
  /** For how long phones were open, apps were built and programs ran in it, each of them on its own. Known where the sums are. */
  minutes?: { phones: number; apps: number; programs?: number };
}

/** "Phones were open for 34 minutes, and apps were built for 12 minutes." */
export function minutesOf({ minutes: { phones, apps, programs = 0 } = { phones: 0, apps: 0 } }: Pick<Month, "minutes">): string {
  const what = [
    phones || !(apps || programs) ? `phones were open for ${many(phones, "minute")}` : "",
    apps ? `apps were built for ${many(apps, "minute")}` : "",
    programs ? `programs ran for ${many(programs, "minute")}` : "",
  ].filter(Boolean);
  return `${capital(together(what, ", and "))}.`;
}

/** The history by months. */
export function months(lines: Line[], books: BalanceLine[]): Month[] {
  const gap = gapBelow(books);
  const until = gap === undefined ? undefined : books.find((l) => l.id === gap)?.at;
  const all: Month[] = [];
  for (const line of lines) {
    const name = monthOf(line.at);
    if (all.at(-1)?.name === name) all.at(-1)!.lines.push(line);
    else all.push({ name, lines: [line] });
  }
  return all.map((month) => {
    const whole = until === undefined || (monthOf(until) !== month.name && month.lines[0].at > until);
    if (!whole) return month;
    const came = month.lines.reduce((sum, l) => (l.amount > 0n ? sum + l.amount : sum), 0n);
    const went = month.lines.reduce((sum, l) => (l.amount < 0n ? sum - l.amount : sum), 0n);
    const used = books.filter((l) => l.kind === "close" && monthOf(l.at) === month.name);
    const sum = (which: (l: BalanceLine) => unknown) => used.reduce((all, l) => (which(l) ? all + (l.minutes ?? 0) : all), 0);
    const minutes = { phones: sum((l) => l.phone), apps: sum((l) => !l.phone && !l.program && !l.ai), programs: sum((l) => l.program) || undefined };
    return { ...month, sums: { came, went }, minutes: minutes.phones || minutes.apps || minutes.programs ? minutes : undefined };
  });
}

/** What runs right now, before it is in the books: so much of it is used so far. */
export function running(now: CustomerCredit | null, has: bigint, books: bigint): Line[] {
  const runs = now?.runs ?? [];
  const programs = BigInt(now?.programs_used ?? 0);
  const used = runs.reduce((sum, r) => sum + BigInt(r.amount), programs);
  // Only when the two answers are of the same moment, what he had after it is known too.
  const fits = books - used === has;
  let then = has;
  const lines = runs.map((run) => {
    const amount = -BigInt(run.amount);
    const line: Line = {
      id: `run-${run.build_id}`,
      kind: "run",
      at: new Date().toISOString(),
      amount,
      then: fits ? then : null,
      title: run.phone ? "A phone" : "An app",
      more: `${run.phone ? "Open" : "Being built"} for ${many(run.minutes, "minute")} so far.`,
      when: "Now",
    };
    then -= amount;
    return line;
  });
  // How much each of them has used stands on its own page. Here they are one line, so that the numbers add up.
  if (programs > 0n) {
    lines.push({
      id: "run-programs",
      kind: "run",
      at: new Date().toISOString(),
      amount: -programs,
      then: fits ? then : null,
      title: "Programs and AI models",
      more: "What they used so far.",
      when: "Now",
    });
  }
  return lines;
}
