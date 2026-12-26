import { act, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { CodeForm } from "@/app/account/code-form";
import { SignInPanel } from "@/app/account/sign-in";

const steps = { sendCode: vi.fn(), signIn: vi.fn(), anotherAddress: vi.fn() };
const sent = { email: "ann@example.org", at: 1_000, ago: 0 };
const codeField = () => screen.getByLabelText("The code from the mail");
const press = async (name: string | RegExp) => {
  await act(async () => fireEvent.click(screen.getByRole("button", { name })));
};

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(console, "error").mockImplementation(() => {}); // the React of the tests knows no action that is a function
  for (const step of Object.values(steps)) step.mockReset().mockResolvedValue({ at: 1 });
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("asks for the address first", async () => {
  steps.sendCode.mockResolvedValue({ problem: "Please check the address.", at: 1 });
  render(<CodeForm {...steps} />);
  const field = screen.getByLabelText("Your email address");
  expect(field).toHaveAttribute("type", "email");
  expect(field).toHaveAttribute("autocomplete", "email");
  fireEvent.change(field, { target: { value: "ann@example.org" } });
  await press("Send me a code");
  expect(steps.sendCode.mock.calls[0]![0].get("email")).toBe("ann@example.org");
  expect(screen.getByRole("alert")).toHaveTextContent("Please check the address.");
  expect(field).toHaveValue("ann@example.org"); // to be corrected, not typed again
});

it("asks once, however often somebody presses, and says when no answer comes", async () => {
  let fail = (_: Error) => {};
  steps.sendCode.mockReturnValue(new Promise((_, reject) => (fail = reject)));
  render(<CodeForm {...steps} />);
  fireEvent.change(screen.getByLabelText("Your email address"), { target: { value: "ann@example.org" } });
  await press("Send me a code");
  expect(screen.getByRole("button", { name: "Sending…" })).toBeDisabled();
  fireEvent.submit(screen.getByLabelText("Your email address").closest("form")!);
  expect(steps.sendCode).toHaveBeenCalledOnce();
  await act(async () => fail(new Error("no network")));
  expect(screen.getByRole("alert")).toHaveTextContent("Please try again in a minute.");
  expect(screen.getByRole("button", { name: "Send me a code" })).toBeEnabled();
});

it("then for the code, in a field that a phone fills in, and goes to the page", async () => {
  const assign = vi.fn();
  vi.stubGlobal("location", { assign });
  steps.signIn.mockResolvedValue({ to: "https://grid.example/customer", at: 1 });
  render(<CodeForm sent={sent} {...steps} />);
  expect(screen.getByRole("status")).toHaveTextContent("We sent a code to ann@example.org. It is good for 10 minutes.");
  expect(codeField()).toHaveAttribute("inputmode", "numeric");
  expect(codeField()).toHaveAttribute("autocomplete", "one-time-code");
  expect(codeField()).not.toHaveAttribute("maxlength"); // "123 456" is pasted whole
  expect(codeField()).toHaveFocus();
  fireEvent.change(codeField(), { target: { value: "123 456" } });
  await press("Sign in");
  expect(steps.signIn.mock.calls[0]![0].get("code")).toBe("123 456");
  expect(assign).toHaveBeenCalledWith("https://grid.example/customer");
  expect(screen.getByRole("button", { name: "Signing in…" })).toBeDisabled();
});

it("promises no mail while only invited people sign in, and shows the way to an invitation", () => {
  render(<CodeForm sent={sent} {...steps} invitedOnly />);
  expect(screen.getByRole("status")).toHaveTextContent("If ann@example.org is invited, a code is on its way there. It is good for 10 minutes.");
  expect(screen.queryByText(/We sent a code/)).toBeNull();
  expect(screen.getByRole("link", { name: "Ask for an invitation" })).toHaveAttribute("href", "/beta");
});

it("sends a new one after 30 seconds, and counts again from there", async () => {
  const { rerender } = render(<CodeForm sent={{ ...sent, ago: 10 }} {...steps} />);
  expect(screen.getByRole("button", { name: "Send a new one in 20 s" })).toBeDisabled();
  await act(async () => vi.advanceTimersByTime(19_000));
  expect(screen.getByRole("button", { name: "Send a new one in 1 s" })).toBeDisabled();
  await act(async () => vi.advanceTimersByTime(1_000));
  await press("Send a new one");
  expect(steps.sendCode.mock.calls[0]![0].get("email")).toBe("ann@example.org");
  rerender(<CodeForm sent={{ ...sent, at: 31_000 }} {...steps} />);
  expect(screen.getByRole("button", { name: "Send a new one in 30 s" })).toBeDisabled();
});

it("shows only what the last step has said", async () => {
  steps.signIn.mockResolvedValue({ problem: "Too many wrong tries.", at: 1 });
  render(<CodeForm sent={{ ...sent, ago: 40 }} {...steps} />);
  fireEvent.change(codeField(), { target: { value: "1" } });
  await press("Sign in");
  expect(screen.getByRole("alert")).toHaveTextContent("Too many wrong tries.");
  steps.sendCode.mockResolvedValue({ problem: "Too many codes.", at: 2 });
  await press("Send a new one");
  expect(screen.getByRole("alert")).toHaveTextContent("Too many codes.");
  steps.sendCode.mockResolvedValue({ at: 3 });
  await press("Send a new one");
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});

it("takes the place of the link", () => {
  const noop = async () => {};
  const panel = { signInWithGoogle: noop, signInWithEmail: noop, googleEnabled: false };
  const { rerender } = render(<SignInPanel {...panel} code={<CodeForm {...steps} />} />);
  expect(screen.queryByText("Send magic link")).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Send me a code" })).toBeInTheDocument();
  expect(screen.getByText(/Sign in with email — your role/)).toBeInTheDocument();

  rerender(<SignInPanel {...panel} emailEnabled={false} />);
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  expect(screen.getByText(/Nobody can sign in here just now/)).toBeInTheDocument();
});
