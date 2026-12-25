import { describe, expect, it, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import {
  ScheduleCalendar,
  bitmasksToCalendarWindows,
  calendarWindowsToBitmasks,
} from "@/components/dashboard/schedule-calendar";

// `hidden` leaves out the question whether a parent hides a button: for 168 of them
// that is most of the time of these tests.
describe("ScheduleCalendar", () => {
  it("renders 7 rows × 24 toggleable cells = 168 buttons", () => {
    render(<ScheduleCalendar value={new Array(7).fill(0)} onChange={() => {}} />);
    expect(screen.getAllByRole("button", { hidden: true })).toHaveLength(7 * 24);
  });

  it("toggles a cell via mousedown", () => {
    const onChange = vi.fn();
    render(<ScheduleCalendar value={new Array(7).fill(0)} onChange={onChange} />);
    // Mon 0:00 — first button.
    fireEvent.mouseDown(screen.getAllByRole("button", { hidden: true })[0]);
    expect(onChange).toHaveBeenCalled();
    const next = onChange.mock.calls[0][0] as number[];
    expect(next[0] & 1).toBe(1);
  });
});

describe("calendarWindowsToBitmasks", () => {
  it("returns full-week availability when given no windows", () => {
    const masks = calendarWindowsToBitmasks([]);
    expect(masks).toHaveLength(7);
    expect(masks.every((m) => m === 0xffffff)).toBe(true);
  });

  it("packs a single Mon 9-17 window into the right bits", () => {
    const masks = calendarWindowsToBitmasks([
      {
        daysOfWeek: [1],
        startLocalTime: "09:00",
        endLocalTime: "17:00",
      },
    ]);
    // Bits 9..16 set on day 0.
    expect(masks[0] & (1 << 9)).toBeTruthy();
    expect(masks[0] & (1 << 16)).toBeTruthy();
    expect(masks[0] & (1 << 17)).toBeFalsy();
  });

  it("reads several days and a window that runs into the next day", () => {
    const masks = calendarWindowsToBitmasks([
      { daysOfWeek: [6, 7], startLocalTime: "22:00", endLocalTime: "02:00" },
    ]);
    const night = (1 << 22) | (1 << 23);
    const morning = (1 << 0) | (1 << 1);
    expect(masks).toEqual([morning, 0, 0, 0, 0, night, night | morning]);
  });
});

describe("bitmasksToCalendarWindows", () => {
  it("collapses contiguous bits into half-open intervals", () => {
    const masks = new Array(7).fill(0);
    // Wed 10..14
    masks[2] = (1 << 10) | (1 << 11) | (1 << 12) | (1 << 13);
    const out = bitmasksToCalendarWindows(masks, "UTC");
    expect(out).toEqual([
      {
        daysOfWeek: [3],
        startLocalTime: "10:00",
        endLocalTime: "14:00",
        timezone: "UTC",
      },
    ]);
  });

  it("sends the full week as no windows, which means always", () => {
    expect(
      bitmasksToCalendarWindows(new Array(7).fill(0xffffff), "UTC"),
    ).toEqual([]);
  });

  it("never sends an hour above 23, which the backend refuses", () => {
    const windows = bitmasksToCalendarWindows(
      [0xffffff, 0xff0000, 0, 0, 0, 0, 0],
      "UTC",
    );
    expect(windows.map((w) => [w.startLocalTime, w.endLocalTime])).toEqual([
      ["00:00", "23:00"],
      ["23:00", "00:00"],
      ["16:00", "00:00"],
    ]);
  });

  it("survives a round-trip via calendarWindowsToBitmasks", () => {
    const masks = [0xffffff, 0xff00, 0, 0x800001, 0x7fffff, 0x0fffff, 0xa5a5a5];
    expect(
      calendarWindowsToBitmasks(bitmasksToCalendarWindows(masks, "Europe/Berlin")),
    ).toEqual(masks);
  });
});
