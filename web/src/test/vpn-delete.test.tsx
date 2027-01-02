/** /vpn/delete: somebody has the number of his device deleted, without an account. */
import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import MobilePrivacyPage from "@/app/legal/mobile-privacy/page";
import PrivacyPage from "@/app/privacy/page";
import sitemap from "@/app/sitemap";
import DeleteNumberPage from "@/app/vpn/delete/page";

vi.mock("@/lib/auth", () => ({ auth: async () => null }));
vi.mock("next/headers", () => ({ headers: async () => new Headers(), cookies: async () => ({ getAll: () => [] }) }));

const api = vi.fn();
const answers = (status: number, body: object = {}) => api.mockResolvedValueOnce(new Response(JSON.stringify(body), { status }));
function type(number: string) {
  fireEvent.change(screen.getByLabelText("Your number"), { target: { value: number } });
  fireEvent.click(screen.getByRole("button", { name: "Delete the number" }));
}
const title = () => screen.getByRole("heading", { level: 1 });

beforeEach(() => {
  api.mockReset();
  vi.stubGlobal("fetch", api);
  vi.stubEnv("IOGRID_API_URL", "https://api.grid.example/");
  render(<DeleteNumberPage />);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it("sends the number as the app shows it, and nothing else of whoever asks", async () => {
  answers(200, { found: true });
  type(" 1234 5678 9012 3456 ");
  await waitFor(() => expect(title()).toHaveTextContent("Your number is deleted."));
  expect(title()).toHaveFocus();
  expect(api.mock.calls).toEqual([
    [
      "https://api.grid.example/v1/vpn/forget",
      { method: "POST", credentials: "omit", headers: { "content-type": "application/json" }, body: '{"number":"1234567890123456"}' },
    ],
  ]);
  expect(screen.getByText("Our books no longer say which connections were yours. What stays for a while stands below.")).toBeInTheDocument();
  for (const [what, long] of [
    ["A stop", "as long as the stop holds, and 31 days longer."],
    ["What our people have done", "keep it for one year, with a number that is made from yours."],
    ["Messages between our servers", "gone after 14 days, or after 30 if a server could not read it."],
  ]) expect(screen.getByText(what).parentElement).toHaveTextContent(long);
  expect(screen.queryByText(/paid month stays with/)).toBeNull();
  expect(screen.queryByText(/We have stopped the VPN for this number\./)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Another number" }));
  expect(screen.getByLabelText("Your number")).toHaveValue("");
});

it("says what stays with the number, and until when", async () => {
  answers(200, { found: true, paid_until: "2027-01-20T10:00:00Z", stopped: true });
  type("1234567890123456");
  expect(await screen.findByText(/The paid month stays with the number until 20 January 2027\. 31 days later it is gone as well\./)).toBeInTheDocument();
  expect(screen.getByText(/We have stopped the VPN for this number\. That stays as long as the stop holds, and 31 days longer\./)).toBeInTheDocument();
});

it("does not say that it has deleted what was not there", async () => {
  answers(200, { found: false });
  type("1234-5678-9012-3456");
  await waitFor(() => expect(title()).toHaveTextContent("We do not have this number."));
  expect(document.body).not.toHaveTextContent("Your number is deleted.");
});

it("asks for all 16 digits before it asks the server", () => {
  for (const wrong of ["", "1234", "1234 5678 9012 345a", "12345678901234567"]) {
    type(wrong);
    expect(screen.getByRole("alert"), wrong).toHaveTextContent("The number has 16 digits.");
    expect(screen.getByLabelText("Your number")).toHaveAccessibleDescription(/16 digits/);
  }
  expect(api).not.toHaveBeenCalled();
});

it.each([
  ["an error", () => answers(503)],
  ["no answer", () => api.mockRejectedValueOnce(new TypeError("offline"))],
])("says after %s that the number may still be there, and keeps it for the next try", async (_, answer) => {
  answer();
  type("1234567890123456");
  expect(await screen.findByRole("alert")).toHaveTextContent("your number may still be there. Try it again in a minute.");
  expect(title()).toHaveTextContent("Have your VPN number deleted.");
  expect(screen.getByLabelText("Your number")).toHaveValue("1234567890123456");
  answers(200, { found: true });
  fireEvent.click(screen.getByRole("button", { name: "Delete the number" }));
  await waitFor(() => expect(title()).toHaveTextContent("Your number is deleted."));
});

it("is where the stores and the pages about privacy look for it", () => {
  expect(sitemap().map(({ url }) => new URL(url).pathname)).toContain("/vpn/delete");
  cleanup();
  const { container } = render(<MobilePrivacyPage />);
  expect(screen.getByRole("link", { name: "iogrid.org/vpn/delete" })).toHaveAttribute("href", "/vpn/delete");
  for (const fact of [
    "ioGrid VPN for iPhone and Android",
    "On an iPhone they are kept in its keychain.",
    "no backup has them",
    "every quarter of an hour",
    "The VPN does not write it down. It only counts how many new numbers come from one address, so that no program can make them without end. We look at an address only when very many come from it, and the count forgets it about a day after the last one.",
    "So long, and an hour longer at the most, we keep that address.",
    "The app for Android has no sign-in and no balance.",
    "it looks there once a day, when you open it, whether there is a newer one.",
  ]) expect(container).toHaveTextContent(fact);
  cleanup();
  expect(render(<PrivacyPage />).container).toHaveTextContent("iogrid.org/vpn/delete");
});
