import { ApiError, browserApi } from "@/lib/api";
import { NOT_A_MEMBER } from "@/lib/team";

/**
 * A customer's own program on somebody's computer (docs/contracts/programs-v1.md): the words of its service, what it
 * costs, and what a page says about it.
 */

export interface ProgramOrder {
  name?: string;
  image: string;
  processor?: "amd64" | "arm64";
  cpus?: number;
  memory_mib?: number;
  card_memory_mib?: number;
  ends_after_secs?: number;
  stays?: boolean;
  port?: number;
  ready?: string;
  internet?: boolean;
  checked?: boolean;
  copies?: number;
  country?: string;
  arguments?: string[];
  settings?: Record<string, string>;
  /** Only in answers: the values never come back. */
  setting_names?: string[];
}

export type ProgramState = "waiting" | "fetching" | "starting" | "ready" | "stopping" | "ended" | "stopped" | "failed" | "gone";

export interface ProgramCopy {
  copy: number;
  state: ProgramState;
  reason?: string;
  ready_at?: string | null;
  exit_code?: number | null;
  runs?: number;
}

export interface Program {
  id: string;
  name?: string;
  order: ProgramOrder;
  state: ProgramState;
  reason?: string;
  copies: ProgramCopy[];
  url?: string;
  /** In GRID, as a decimal number in words: what one minute of all copies costs, and what was taken so far. */
  grid_per_minute: string;
  grid_charged: string;
  created_at: string;
  ended_at?: string | null;
}

// ---- the calls ----------------------------------------------------------------

const PLACE = "/api/v1/customer/programs";
const of = (workspace: string, rest = "", more: Record<string, string> = {}) => `${PLACE}${rest}?${new URLSearchParams({ workspace_id: workspace, ...more })}`;

export const listPrograms = (workspace: string) => browserApi().get<{ programs: Program[] }>(of(workspace));
export const oneProgram = (workspace: string, id: string) => browserApi().get<Program>(of(workspace, `/${id}`));
export const stopProgram = (workspace: string, id: string) => browserApi().del<Program>(of(workspace, `/${id}`));
/** `once`: the same word for the same order, however often it is sent. */
export const startProgram = (workspace: string, order: ProgramOrder, once: string) =>
  browserApi().post<Program>(of(workspace), order, { headers: { "Idempotency-Key": once } });

export interface LogPart {
  text: string;
  /** Where the next call goes on. */
  next: number;
  /** Which run wrote it. With another one the log begins anew. */
  run: string;
}

/** What one copy has written from this byte on. Empty while it has no computer yet. */
export async function readLog(workspace: string, id: string, copy: number, from: number): Promise<LogPart> {
  const answer = await fetch(of(workspace, `/${id}/logs`, { copy: String(copy), from: String(from) }), { cache: "no-store" });
  if (answer.status === 404) return { text: "", next: 0, run: "" };
  if (!answer.ok) throw new ApiError(answer.status, "log", "");
  return { text: await answer.text(), next: Number(answer.headers.get("iogrid-next") ?? from), run: answer.headers.get("iogrid-run") ?? "" };
}

/** Programs are not switched on. */
export const isOff = (e: unknown) => e instanceof ApiError && e.code === "programs_off";
export const OFF = "ioGrid does not take programs yet.";

/** Why something did not work, in one sentence. The service says it itself where it is about the order. */
export function why(e: unknown): string {
  if (!(e instanceof ApiError) || e.status === 0) return "We cannot reach ioGrid. Look at your internet, then try again.";
  if (isOff(e)) return OFF;
  if (e.code === "insufficient_credit") return "You do not have enough GRID for it. Buy some, then start it.";
  if (e.code === "owner_or_admin_only") return NOT_A_MEMBER;
  if (["bad_order", "too_many", "idempotency_conflict", "workspace_closed"].includes(e.code) && e.message) {
    const text = e.message.charAt(0).toUpperCase() + e.message.slice(1);
    return /[.!?]$/.test(text) ? text : `${text}.`;
  }
  if (e.status === 404) return "There is no such program.";
  return "That did not work. Try it once more.";
}

// ---- what it costs --------------------------------------------------------------

/** In thousandths of a GRID, so that no sum has a tail (the rows of the price list, section 7 of the contract). */
const ENDS = 20;
const STAYS = 2;
const CARD = 30;
const CARD_STEP = 16_384;
const WITH_CARD = { cpus: 4, memory: 8_192 };

/** Processors, or 2 GB of memory each: whichever gives more. */
const size = (cpus: number, memory: number) => Math.max(cpus, Math.ceil(memory / 2_048), 0);

/** What a minute of all copies costs, in thousandths of a GRID. The same as the service says after the order. */
export function minuteOf(o: Pick<ProgramOrder, "cpus" | "memory_mib" | "card_memory_mib" | "stays" | "copies">): number {
  const cpus = o.cpus ?? 1;
  const memory = o.memory_mib ?? cpus * 2_048;
  const card = o.card_memory_mib ?? 0;
  const one = card
    ? Math.ceil(card / CARD_STEP) * CARD + size(cpus - WITH_CARD.cpus, memory - WITH_CARD.memory) * ENDS
    : size(cpus, memory) * (o.stays ? STAYS : ENDS);
  return one * (o.copies ?? 1);
}

/** "0.002", "5.76", "1,240". */
export const grid = (thousandths: number) => (thousandths / 1000).toLocaleString("en-US", { maximumFractionDigits: 3 });

// ---- what a page says -------------------------------------------------------------

/** Nothing happens any more. */
export const isOver = (p: Program) => ["ended", "stopped", "failed", "gone"].includes(p.state);

export const STEPS = ["It waits for a computer", "The computer fetches the image", "It starts", "It runs"];
/** At which of them it is; none for one that is over. */
export const stepOf = (p: Program) => ["waiting", "fetching", "starting", "ready"].indexOf(p.state);

const STATE: Record<ProgramState, string> = {
  waiting: "waits for a computer",
  fetching: "is on its way to a computer",
  starting: "starts",
  ready: "runs",
  stopping: "ends",
  ended: "has ended",
  stopped: "is stopped",
  failed: "did not run",
  gone: "has lost its computer",
};
/** "runs", "waits for a computer". A word that this page does not know yet is said as it is. */
export const doesNow = (state: ProgramState) => STATE[state] ?? state;

/** What it is called: its own name, or the last part of its image. */
export const nameOf = (p: Pick<Program, "name" | "order">) =>
  p.name || (p.order.image.split("@")[0]!.split("/").pop() ?? p.order.image).replace(/:[^:]*$/, "") || "Program";

export const memoryOf = (o: ProgramOrder) => (o.memory_mib ?? (o.cpus ?? 1) * 2_048) / 1024;
/** "2 processors, 4 GB of memory, a graphics card with 8 GB". */
export const sizeOf = (o: ProgramOrder) =>
  [
    `${o.cpus ?? 1} ${(o.cpus ?? 1) === 1 ? "processor" : "processors"}`,
    `${Number(memoryOf(o).toFixed(1))} GB of memory`,
    o.card_memory_mib ? `a graphics card with ${Number((o.card_memory_mib / 1024).toFixed(1))} GB` : "",
  ]
    .filter(Boolean)
    .join(", ");

const regions = new Intl.DisplayNames(["en"], { type: "region", fallback: "none" });
/** "Germany" for "DE", undefined for two letters that are no country. */
export function countryOf(code: string): string | undefined {
  try {
    return /^[A-Z]{2}$/.test(code) ? regions.of(code) : undefined;
  } catch {
    return undefined;
  }
}
