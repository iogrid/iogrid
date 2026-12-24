"use client";

import * as React from "react";
import type { CalendarWindow } from "@/lib/types";
import { cn } from "@/lib/utils";

/**
 * ScheduleCalendar — a weekly 7×24 grid editor. Each cell is one hour;
 * clicking (or click-dragging) flips its enabled state. The parent owns
 * the canonical state and gets called back via `onChange`.
 *
 * Internal model: a 7-element array of 24-bit masks (bit i = enabled at
 * hour i, local time). This keeps the state cheap to diff against the
 * proto CalendarSchedule.windows list at save time.
 */
export interface ScheduleCalendarProps {
  /** Bitmask per day-of-week, ordered Mon..Sun. */
  value: number[];
  onChange: (next: number[]) => void;
  /** Disable interaction (e.g. while saving). */
  disabled?: boolean;
}

const DAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];

export function ScheduleCalendar({
  value,
  onChange,
  disabled = false,
}: ScheduleCalendarProps) {
  const [dragging, setDragging] = React.useState<"on" | "off" | null>(null);

  const safeValue = React.useMemo(() => {
    const out = new Array<number>(7).fill(0);
    for (let i = 0; i < 7; i++) {
      out[i] = value[i] ?? 0;
    }
    return out;
  }, [value]);

  const set = (day: number, hour: number, on: boolean) => {
    if (disabled) return;
    const next = safeValue.slice();
    const mask = 1 << hour;
    next[day] = on ? next[day] | mask : next[day] & ~mask;
    onChange(next);
  };

  const onDown = (day: number, hour: number) => {
    if (disabled) return;
    const isOn = ((safeValue[day] >> hour) & 1) === 1;
    setDragging(isOn ? "off" : "on");
    set(day, hour, !isOn);
  };
  const onEnter = (day: number, hour: number) => {
    if (!dragging) return;
    set(day, hour, dragging === "on");
  };

  return (
    <div
      data-testid="schedule-calendar"
      className="overflow-x-auto rounded-md border border-border bg-card p-3 dark:border-border"
      onMouseUp={() => setDragging(null)}
      onMouseLeave={() => setDragging(null)}
    >
      <table className="w-full border-collapse text-[10px]">
        <thead>
          <tr>
            <th className="w-12" aria-hidden />
            {Array.from({ length: 24 }, (_, h) => (
              <th
                key={h}
                className="px-0 text-center font-normal text-muted-foreground"
                aria-label={`Hour ${h}`}
              >
                {h % 6 === 0 ? h : ""}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {DAYS.map((day, di) => (
            <tr key={day}>
              <th
                scope="row"
                className="pr-2 text-right text-xs font-medium text-muted-foreground dark:text-muted-foreground"
              >
                {day}
              </th>
              {Array.from({ length: 24 }, (_, hour) => {
                const on = ((safeValue[di] >> hour) & 1) === 1;
                return (
                  <td key={hour} className="p-[1px]">
                    <button
                      type="button"
                      disabled={disabled}
                      onMouseDown={() => onDown(di, hour)}
                      onMouseEnter={() => onEnter(di, hour)}
                      aria-pressed={on}
                      aria-label={`${day} ${hour}:00 ${on ? "enabled" : "disabled"}`}
                      className={cn(
                        "h-5 w-full rounded-sm transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
                        on
                          ? "bg-success hover:bg-success/90"
                          : "bg-muted hover:bg-muted dark:bg-muted dark:hover:bg-muted",
                        disabled && "opacity-50",
                      )}
                    />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-2 text-xs text-muted-foreground">
        Click and drag to enable hours. Green = available for workloads.
      </p>
    </div>
  );
}

const FULL_DAY = 0xffffff;

/**
 * The windows of the contract (scheduling.proto) as the 7×24 bitmask the
 * calendar renders. Weekdays are 1 = Monday .. 7 = Sunday, the end hour is not
 * part of the window, and a window that ends before it starts runs into the next
 * day. No windows at all means always.
 */
export function calendarWindowsToBitmasks(
  windows: Array<Omit<CalendarWindow, "timezone">>,
): number[] {
  if (!windows || windows.length === 0) {
    return new Array<number>(7).fill(FULL_DAY);
  }
  const masks = new Array<number>(7).fill(0);
  for (const w of windows) {
    const start = hourFromLocalTime(w.startLocalTime);
    const end = hourFromLocalTime(w.endLocalTime);
    if (start === null || end === null) continue;
    const hours = (end - start + 24) % 24;
    for (const weekday of w.daysOfWeek ?? []) {
      for (let h = start; h < start + hours; h++) {
        masks[(weekday - 1 + Math.floor(h / 24)) % 7] |= 1 << h % 24;
      }
    }
  }
  return masks;
}

/**
 * The other way round. The backend takes hours up to 23, so a window until
 * midnight ends at "00:00"; a whole day is two windows, because one from
 * "00:00" to "00:00" would be empty. The full week is no windows at all.
 */
export function bitmasksToCalendarWindows(
  masks: number[],
  timezone: string,
): CalendarWindow[] {
  if (masks.every((m) => m === FULL_DAY)) return [];
  const time = (h: number) => `${String(h % 24).padStart(2, "0")}:00`;
  const out: CalendarWindow[] = [];
  masks.forEach((mask, day) => {
    let start = -1;
    for (let h = 0; h <= 24; h++) {
      const on = h < 24 && ((mask >> h) & 1) === 1;
      const wholeDay = start === 0 && h === 23;
      if (start >= 0 && (!on || wholeDay)) {
        out.push({
          daysOfWeek: [day + 1],
          startLocalTime: time(start),
          endLocalTime: time(h),
          timezone,
        });
        start = -1;
      }
      if (on && start < 0) start = h;
    }
  });
  return out;
}

function hourFromLocalTime(s: string): number | null {
  const m = s.match(/^(\d{1,2})(?::(\d{2}))?$/);
  if (!m) return null;
  const h = Number(m[1]);
  if (h > 23) return null;
  return h;
}
