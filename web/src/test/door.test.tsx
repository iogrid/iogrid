/** The door, in the browser: the address, then the code. */
import { act, fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Door, type DoorProps } from "@/app/in/door";

const steps = { sendCode: vi.fn(), signIn: vi.fn(), anotherAddress: vi.fn(), joinList: vi.fn() };
const sent = { email: "ann@example.org", at: 1_000, ago: 0 };
const show = (props: Partial<DoorProps> = {}) => <Door way="in" closed={false} {...steps} {...props} />;
const codeField = () => screen.getByLabelText("Six digits from the mail");
const address = () => screen.getByLabelText("Your mail address");
const press = async (name: string | RegExp) => {
  await act(async () => fireEvent.click(screen.getByRole("button", { name })));
};
const type = async (field: HTMLElement, value: string) => {
  await act(async () => fireEvent.change(field, { target: { value } }));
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
  steps.sendCode.mockResolvedValue({ problem: "This is not one mail address.", at: 1 });
  render(show());
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Sign in");
  expect(address()).toHaveAttribute("type", "email");
  expect(address()).toHaveAttribute("autocomplete", "email");
  await type(address(), "ann@example.org");
  await press("Send me the code");
  expect(steps.sendCode.mock.calls[0]![0].get("email")).toBe("ann@example.org");
  expect(screen.getByRole("alert")).toHaveTextContent("This is not one mail address.");
  expect(address()).toHaveValue("ann@example.org"); // to be corrected, not typed again
});

it("asks once, however often somebody presses, and says when no answer comes", async () => {
  let fail = (_: Error) => {};
  steps.sendCode.mockReturnValue(new Promise((_, reject) => (fail = reject)));
  render(show());
  await type(address(), "ann@example.org");
  await press("Send me the code");
  expect(screen.getByRole("button", { name: "Send me the code" })).toHaveAttribute("aria-busy", "true");
  fireEvent.submit(address().closest("form")!);
  expect(steps.sendCode).toHaveBeenCalledOnce();
  await act(async () => fail(new Error("no network")));
  expect(screen.getByRole("alert")).toHaveTextContent("Try it again in a minute.");
  expect(screen.getByRole("button", { name: "Send me the code" })).not.toHaveAttribute("aria-busy");
});

it("takes the code in a field that a phone fills in, sends it by itself, and goes to the page", async () => {
  const assign = vi.fn();
  vi.stubGlobal("location", { assign });
  steps.signIn.mockResolvedValue({ to: "https://grid.example/customer", at: 1 });
  render(show({ sent }));
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Look in your mail.");
  expect(screen.getByText("We sent a code to", { exact: false })).toHaveTextContent("We sent a code to ann@example.org.");
  expect(codeField()).toHaveAttribute("inputmode", "numeric");
  expect(codeField()).toHaveAttribute("autocomplete", "one-time-code");
  expect(codeField()).not.toHaveAttribute("maxlength"); // "123 456" is pasted whole
  expect(codeField()).toHaveFocus();
  await type(codeField(), "12345");
  expect(steps.signIn).not.toHaveBeenCalled();
  await type(codeField(), "123 456");
  expect(steps.signIn).toHaveBeenCalledOnce();
  expect(steps.signIn.mock.calls[0]![0].get("code")).toBe("123456");
  expect(assign).toHaveBeenCalledWith("https://grid.example/customer");
  expect(codeField()).toHaveAttribute("readonly"); // until the next page is there
});

it("says after a wrong code what to do, and takes the next one", async () => {
  steps.signIn.mockResolvedValue({ problem: "This is not the code.", at: 1 });
  render(show({ sent }));
  await type(codeField(), "123456");
  expect(screen.getByRole("alert")).toHaveTextContent("This is not the code.");
  expect(codeField()).not.toHaveAttribute("readonly");
  await type(codeField(), "654321");
  expect(steps.signIn).toHaveBeenCalledTimes(2);
});

it("has a button for the same figures once more, when no answer came", async () => {
  steps.signIn.mockRejectedValueOnce(new Error("no network"));
  render(show({ sent }));
  await type(codeField(), "123456");
  expect(screen.getByRole("alert")).toHaveTextContent("Try it again in a minute.");
  expect(codeField()).toHaveValue("123456");
  await press("Sign in");
  expect(steps.signIn).toHaveBeenCalledTimes(2);
  expect(steps.signIn.mock.calls[1]![0].get("code")).toBe("123456");
});

it("while ioGrid is closed says the same for every address, and what happens in both cases", () => {
  const { unmount } = render(show({ closed: true, sent: { ...sent, listed: true } }));
  const words = screen.getByRole("heading", { level: 1 }).nextElementSibling;
  expect(words).toHaveTextContent(
    "If ann@example.org is invited, a code is on its way there. If not, you are on the list now, and we write to you.",
  );
  expect(screen.queryByText(/We sent a code/)).toBeNull();
  unmount();
  // Nobody hears that he is on a list when he is not.
  render(show({ closed: true, sent }));
  expect(screen.getByRole("heading", { level: 1 }).nextElementSibling).toHaveTextContent("we could not put you on the list just now");
  expect(screen.queryByText(/you are on the list now/)).toBeNull();
});

it("whoever comes for an invitation has one field and takes the same step", async () => {
  const { container } = render(show({ way: "ask", closed: true, wants: "mac" }));
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Ask for an invitation");
  expect(container.querySelectorAll("input:not([type=hidden])")).toHaveLength(1);
  expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/in");
  await type(address(), "eve@example.org");
  await press("Ask for an invitation");
  expect(Object.fromEntries(steps.sendCode.mock.calls[0]![0])).toEqual({ wants: "mac", email: "eve@example.org" });
  expect(steps.joinList).not.toHaveBeenCalled();
});

it("where people sign in with a link, asking for an invitation puts him on the list and says so", async () => {
  steps.joinList.mockResolvedValue({ listed: "eve@example.org", at: 1 });
  render(show({ way: "ask", closed: true, sendCode: undefined }));
  await type(address(), "eve@example.org");
  await press("Ask for an invitation");
  expect(screen.getByRole("status")).toHaveTextContent("You are on the list.");
  expect(screen.getByRole("status")).toHaveTextContent("writes to eve@example.org");
});

it("sends a new code after 30 seconds, and counts again from there", async () => {
  const { rerender } = render(show({ sent: { ...sent, ago: 10 } }));
  expect(screen.getByRole("button", { name: "Send a new code in 20 s", hidden: true })).toBeDisabled();
  await act(async () => vi.advanceTimersByTime(19_000));
  expect(screen.getByRole("button", { name: "Send a new code in 1 s", hidden: true })).toBeDisabled();
  await act(async () => vi.advanceTimersByTime(1_000));
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Send a new code", hidden: true })));
  expect(steps.sendCode.mock.calls[0]![0].get("email")).toBe("ann@example.org");
  rerender(show({ sent: { ...sent, at: 31_000 } }));
  expect(screen.getByRole("button", { name: "Send a new code in 30 s", hidden: true })).toBeDisabled();
});

it("shows only what the last step has said", async () => {
  const anew = () => act(async () => fireEvent.click(screen.getByRole("button", { name: "Send a new code", hidden: true })));
  steps.signIn.mockResolvedValue({ problem: "Too many wrong tries.", at: 1 });
  render(show({ sent: { ...sent, ago: 40 } }));
  await type(codeField(), "123456");
  expect(screen.getByRole("alert")).toHaveTextContent("Too many wrong tries.");
  steps.sendCode.mockResolvedValue({ problem: "Too many codes.", at: 2 });
  await anew();
  expect(screen.getByRole("alert")).toHaveTextContent("Too many codes.");
  steps.sendCode.mockResolvedValue({ at: 3 });
  await anew();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});

it("has the link where there are no codes, and says so when there is no way at all", () => {
  const { rerender } = render(show({ sendCode: undefined, sendLink: async () => {} }));
  expect(screen.getByRole("button", { name: "Send me the link" })).toBeVisible();
  expect(address()).toBeVisible();
  rerender(show({ sendCode: undefined, sendLink: undefined }));
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  expect(screen.getByText("Nobody can sign in here just now.")).toBeVisible();
});

it("does not show what somebody can do otherwise as an error", () => {
  const { rerender } = render(show({ message: "Do this." }));
  expect(screen.getByRole("alert")).toHaveClass("mistake");
  rerender(show({ message: "Do this.", calm: true }));
  expect(screen.getByRole("alert")).not.toHaveClass("mistake");
});
