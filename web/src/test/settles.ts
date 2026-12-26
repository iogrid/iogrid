import { act, waitFor } from "@testing-library/react";
import { expect, vi } from "vitest";

import { MOMENT } from "@/lib/use-settled";

/** Until this button takes a press: one that has only just come waits a moment, one that works (busy) does not count. */
export async function settles(button: HTMLElement): Promise<void> {
  const waits = () => button.closest('[aria-disabled="true"]:not([aria-busy])');
  if (!waits()) return;
  if (vi.isFakeTimers()) return act(async () => void (await vi.advanceTimersByTimeAsync(MOMENT)));
  await waitFor(() => expect(waits()).toBeNull(), { timeout: MOMENT + 1_000 });
}
