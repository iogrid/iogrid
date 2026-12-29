import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, expect, it, vi } from "vitest";

import { MailSwitches } from "@/components/you/mail-switches";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const silent = () => screen.getByRole("switch", { name: "A computer of mine is silent" });

// browserApi() keeps the fetch that it finds first, so there is one for all tests.
let answer: (init?: RequestInit) => Response;
vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => answer(init));
afterEach(cleanup);

/** Stands in for the server, and returns what was saved. Without prefs it does not answer. */
function server(prefs: unknown, save: () => Response, mails = true) {
  const saved: unknown[] = [];
  answer = (init) => {
    if (init?.method !== "POST") return prefs === undefined ? json({}, 500) : json({ prefs, mails });
    saved.push(JSON.parse(String(init.body)));
    return save();
  };
  return saved;
}

it("is on until somebody switches it off, and leaves the others as they were", async () => {
  const saved = server({ grid_low: { email: false, in_app: true }, other: { email: true } }, () => new Response(null, { status: 204 }));
  render(<MailSwitches />);
  await waitFor(() => expect(silent()).toHaveAttribute("aria-checked", "true"));
  expect(screen.getByRole("switch", { name: "My GRID are nearly used up" })).toHaveAttribute("aria-checked", "false");
  fireEvent.click(silent());
  await waitFor(() =>
    expect(saved).toEqual([{ prefs: { grid_low: { email: false, in_app: true }, other: { email: true }, computer_silent: { email: false } } }]),
  );
  expect(silent()).toHaveAttribute("aria-checked", "false");
});

it("goes back when it could not be saved", async () => {
  const saved = server(null, () => json({}, 500));
  render(<MailSwitches />);
  await waitFor(() => expect(silent()).toHaveAttribute("aria-checked", "true"));
  fireEvent.click(silent());
  await waitFor(() => expect(saved).toHaveLength(1));
  await waitFor(() => expect(silent()).toHaveAttribute("aria-checked", "true"));
});

it("does not say that mails come while the installation sends none", async () => {
  server(null, () => new Response(null, { status: 204 }), false);
  render(<MailSwitches />);
  await screen.findByText("We send none of these yet. What you choose counts from the first one.");
  fireEvent.click(silent());
  await waitFor(() => expect(silent()).toHaveAttribute("aria-checked", "false"));
  expect(screen.queryByText(/We also write/)).toBeNull();
});

it("has no switch while nobody knows what was chosen", async () => {
  server(undefined, () => json({}));
  render(<MailSwitches />);
  await screen.findByText("What you have chosen cannot be read just now.");
  expect(screen.queryAllByRole("switch")).toHaveLength(0);
});
