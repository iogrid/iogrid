"use server";

import { auth } from "@/lib/auth";
import { leaveWish, wishMessage } from "@/lib/wishes";

export interface Told {
  /** Who hears of it, when it was written down. */
  mail?: string;
  problem?: string;
  at: number;
}

/** "Tell me when": with the address of his login, or with the one that he has typed. */
export async function tellMe(form: FormData): Promise<Told> {
  const mail = (await auth())?.user?.email ?? String(form.get("mail") ?? "").trim();
  const problem = await leaveWish({ mail, what: String(form.get("what") ?? "") });
  return { ...(problem ? { problem: wishMessage(problem) } : { mail }), at: Date.now() };
}
