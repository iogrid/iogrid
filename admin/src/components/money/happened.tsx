import { formatGrid } from "@/lib/grid";
import { count, when } from "@/lib/words";

/** A line of the ledger, as the members of a balance read it. */
export interface BalanceLine {
  id: number;
  at: string;
  kind: string;
  /** With its sign. */
  amount: string;
  /** What was used, for a build. */
  minutes?: number;
  /** It was a phone and no build. */
  phone?: boolean;
  /** Of `storage`, which is one phone for one day. */
  gb?: number;
  /** Of `earned`, which is one day. */
  builds?: number;
  phones?: number;
  /** Nobody was charged for it. */
  test?: boolean;
  topup?: string;
  /** Of a send: how far it is. */
  state?: string;
}

export interface History {
  available: string;
  /** What is held for what runs now. */
  reserved: string;
  frozen: boolean;
  lines: BalanceLine[];
}

/** With its sign and to the last digit: one of us compares it with the ledger. */
export const exact = (amount: string) => (amount.startsWith("-") ? `−${formatGrid(amount.slice(1))}` : `+${formatGrid(amount)}`);

/** So many lines of a kind there are at most. */
const FULL = 50;
const kindOf = (l: BalanceLine) => (l.kind === "earned" || l.kind === "storage" ? l.kind : "usual");

/** What a line is, for one of us: the words are those of web/src/components/balance/lines.ts, but not said to its owner. */
export function wordsOf(l: BalanceLine): [title: string, more?: string] {
  const minutes = count(l.minutes ?? 0, "minute");
  switch (l.kind) {
    case "topup":
      return ["Bought", l.test ? "A test payment: nobody was charged." : "Paid with Ping."];
    case "grant":
      return ["Given by us"];
    case "takeback":
      return ["Taken back"];
    case "refund":
      return [l.phone ? "A phone, given back" : "A build, given back"];
    case "close":
      return l.phone ? ["A phone", `Open for ${minutes}.`] : ["A build", `Ran for ${minutes}.`];
    case "storage":
      return ["A phone", `Kept for a day${l.gb ? `, ${l.gb} GB` : ""}.`];
    case "vpn":
      return ["The VPN", "A month without a limit."];
    case "send":
      return ["Sent to a wallet", l.state === "on_its_way" ? "On its way." : l.state === "came_back" ? "It came back." : undefined];
    case "send_back":
      return ["Came back", "It did not arrive at the wallet."];
    case "earned": {
      const what = [l.builds ? count(l.builds, "build") : "", l.phones ? count(l.phones, "phone") : ""].filter(Boolean);
      return ["Earned by a Mac", what.length ? `For ${what.join(" and ")}.` : undefined];
    }
    default:
      return [`Changed: ${l.kind}`];
  }
}

/** "What happened": everything that has changed a balance, the newest first. */
export function Happened({ lines }: { lines: BalanceLine[] }) {
  if (lines.length === 0) return <p className="soft none">Nothing has ever changed this balance.</p>;
  const full = ["usual", "storage", "earned"].some((kind) => lines.filter((l) => kindOf(l) === kind).length >= FULL);
  return (
    <>
      <ul className="list">
        {lines.map((l) => {
          const [title, more] = wordsOf(l);
          return (
            <li key={l.id} className="stk1" data-testid="line">
              <div className="w">
                <b>{title}</b>
                <span>{[more, `${when(l.at)}.`].filter(Boolean).join(" ")}</span>
              </div>
              <b className="nb">{exact(l.amount)}</b>
            </li>
          );
        })}
      </ul>
      {full ? <p className="soft small none">Only the newest {FULL} of each kind stand here.</p> : null}
    </>
  );
}
