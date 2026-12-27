"use client";

import { read, useLook } from "@/lib/look";

import type { Hold } from "./refund";

/** A balance, by the number that the ledger has for it. */
export type Account = {
  workspace_id: string;
  available: string;
  reserved: string;
  /** What came in from what its owner has earned. Not from a billing-svc before that went into a balance. */
  earned?: string;
  frozen_at?: string;
  frozen_why?: string;
  updated_at: string;
};

/** The stopped balances, then the 200 that changed last; and what builds and phones hold, the oldest first, at most 100. */
export type Balances = { accounts: Account[]; open_holds: Hold[] };

export const useBalances = () => useLook(() => read<Balances>("/api/v1/admin/credit"));
