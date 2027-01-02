/** What a page does a moment later ends with the page: nothing asks, and nothing is written, for somebody who has left. */
import { cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { useAfter } from "@/lib/use-after";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it("does it once, and the newest takes the place of the one before", () => {
  const [first, second] = [vi.fn(), vi.fn()];
  const after = renderHook(() => useAfter()).result.current;
  after(2_000, first);
  vi.advanceTimersByTime(1_900);
  after(2_000, second);
  vi.advanceTimersByTime(1_900);
  expect([first, second].map((f) => f.mock.calls.length)).toEqual([0, 0]);
  vi.advanceTimersByTime(10_000);
  expect([first, second].map((f) => f.mock.calls.length)).toEqual([0, 1]);
});

it("does nothing for a page that is gone, whether it was asked before or after that", () => {
  const then = vi.fn();
  const { result, unmount } = renderHook(() => useAfter());
  result.current(2_000, then);
  unmount();
  result.current(2_000, then);
  vi.advanceTimersByTime(10_000);
  expect(then).not.toHaveBeenCalled();
});
