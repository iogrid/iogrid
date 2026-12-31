import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Bar, Button, CodeInput, Device, GRID, Input, Ledger, OsSign, Phone, Plate, Said, Sheet, short, signed, Stage, Switch, useSay, width } from "@/design";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const g = (n: number) => BigInt(Math.round(n * 1000)) * (GRID / 1000n);

describe("amounts", () => {
  it("have at most two decimals, no zeros at the end and a real minus sign", () => {
    expect([178, 24.2, 0.425, 1240, 0, -0.5, -0.001].map((n) => short(g(n)))).toEqual(["178", "24.2", "0.43", "1,240", "0", "−0.5", "0"]);
    expect([signed(g(0.43)), signed(g(-10.2)), signed(0n)]).toEqual(["+0.43", "−10.2", "0"]);
  });
});

it("a large number of 10,000 or more has no decimals, and counts as wide as it is", () => {
  render(<Plate balance={g(12523.67)} />);
  expect(screen.getByTestId("balance")).toHaveTextContent("12,523");
  expect(width(g(178))).toBe(3);
  expect(width(g(1240))).toBeGreaterThan(width(g(24.36)));
});

describe("the plate", () => {
  it("shows the sum and what it is made of", () => {
    render(<Plate balance={g(178)} bought={g(100)} earned={g(78)} coming={g(5.95)} dollars="14.24 dollars" testMoney />);
    expect(screen.getByRole("link", { name: "178 GRID, see what came in and went out" })).toHaveAttribute("href", "/balance");
    const plate = screen.getByRole("region", { name: "Balance" });
    expect(plate).toHaveTextContent("14.24 dollars, test money");
    expect(plate).toHaveTextContent("100 bought + 78 earned");
    expect(plate).toHaveTextContent("+5.95 on its way");
  });

  it("shows no sum when a part of it is not known", () => {
    render(
      <Plate balance={null} bought={g(100)} earned={null}>
        <p>What you earned does not answer.</p>
      </Plate>,
    );
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByRole("region", { name: "Balance" })).toHaveTextContent(/^–\s*What you earned does not answer\.$/);
    expect(screen.getByText("–"), "a dash is not read out").toHaveAttribute("aria-hidden", "true");
  });

  it("keeps the last number while it looks, and does not read it out as the balance", () => {
    render(<Plate balance={null} last={g(178)} loading bought={g(100)} earned={g(78)} />);
    expect(screen.getByRole("status")).toHaveTextContent("One moment, we look it up");
    expect(screen.getByText("178")).toHaveAttribute("aria-hidden", "true");
    expect(screen.queryByText(/bought/)).toBeNull();
  });
});

describe("the bar", () => {
  const macs = { name: "Mac mini", says: "earns", on: true };
  const phones = { name: "My iPhone", says: "is paused", on: false };

  it("says what is so in three links, and which page this is", () => {
    render(<Bar here="macs" macs={macs} phones={phones} balance={g(178)} />);
    const [a, b, c] = within(screen.getByRole("navigation", { name: "Main" })).getAllByRole("link");
    expect(a).toHaveTextContent("Mac mini earns");
    expect(a).toHaveAttribute("aria-current", "page");
    expect(a).toHaveClass("sun", "on");
    expect(b).toHaveAccessibleName("178 GRID, see what came in and went out");
    expect(c).not.toHaveClass("on");
    expect(c).not.toHaveAttribute("aria-current");
  });

  it("is called what one sees, also for the balance of a team", () => {
    render(<Bar macs={macs} phones={phones} balance={g(178)} under="The team" />);
    expect(screen.getByRole("link", { name: "178 The team, in GRID, see what came in and went out" })).toHaveTextContent("178 The team");
  });

  it("shows no number when none is known", () => {
    render(<Bar macs={{ ...macs, trouble: true, on: false, says: "is silent" }} phones={phones} balance={null} under="GRID" />);
    expect(screen.getByTestId("bar-balance")).toHaveTextContent("–");
    expect(screen.getByRole("link", { name: /Mac mini/ })).toHaveClass("bad");
  });
});

it("the stage always has in, balance, out in this order", () => {
  render(
    <Stage in={{ tone: "sun", folded: true, children: "No Mac yet." }} out={{ tone: "night", on: true, children: "My iPhone is open." }}>
      <Plate balance={0n} />
    </Stage>,
  );
  expect(screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"))).toEqual(["What comes in", "Balance", "What goes out"]);
});

it("the history says for whoever only hears it what came in, what went out and what was left", () => {
  render(
    <Ledger
      lines={[
        { id: "1", amount: g(100), then: g(178), title: "Bought", when: "Today, 09:12" },
        { id: "2", amount: g(-10.2), then: null, title: "My iPhone", more: "Open for 40 minutes", when: "Yesterday" },
      ]}
    />,
  );
  const [first, second] = screen.getAllByRole("listitem");
  expect(first).toHaveTextContent("Came in: +100Then you had 178");
  expect(second).toHaveTextContent("Went out: −10.2");
  expect(second).not.toHaveTextContent("Then you had");
});

describe("what is pressed", () => {
  it("a button that works cannot be pressed twice, and keeps its name", () => {
    const press = vi.fn();
    const { rerender } = render(<Button onClick={press} about="My iPhone">Pause</Button>);
    fireEvent.click(screen.getByRole("button", { name: "Pause My iPhone" }));
    rerender(<Button onClick={press} about="My iPhone" busy>Pause</Button>);
    fireEvent.click(screen.getByRole("button", { name: "Pause My iPhone" }));
    expect(press).toHaveBeenCalledTimes(1);
  });

  it("a switch says whether it is on, and asks for the other", () => {
    const to = vi.fn();
    render(<Switch on={false} label="iPhones" onSwitch={to} />);
    expect(screen.getByRole("switch", { name: "iPhones" })).toHaveAttribute("aria-checked", "false");
    fireEvent.click(screen.getByRole("switch"));
    expect(to).toHaveBeenCalledWith(true);
  });

  it("a code can be pasted with a space in it, and the last figure sends it", () => {
    const [value, full] = [vi.fn(), vi.fn()];
    render(<CodeInput label="The code" value="" onValue={value} onFull={full} />);
    fireEvent.change(screen.getByLabelText("The code"), { target: { value: "204 816" } });
    expect(value).toHaveBeenCalledWith("204816");
    expect(full).toHaveBeenCalledWith("204816");
  });

  it("a mistake stands at its field", () => {
    render(<Input label="Your mail address" mistake="This is not a mail address." />);
    expect(screen.getByLabelText("Your mail address")).toHaveAccessibleDescription("This is not a mail address.");
    expect(screen.getByLabelText("Your mail address")).toBeInvalid();
  });

  it("a sheet asks one question and closes with a press beside it", () => {
    const close = vi.fn();
    render(<Sheet open title="Take it away?" onClose={close}><p>All of it goes.</p></Sheet>);
    const sheet = screen.getByRole("dialog", { name: "Take it away?" });
    fireEvent.click(screen.getByText("All of it goes."));
    fireEvent.click(sheet);
    expect(close).toHaveBeenCalledTimes(1);
  });
});

it("one line says what was done, and goes by itself", () => {
  vi.useFakeTimers();
  const Speaks = () => {
    const say = useSay();
    return <button onClick={() => say("Paused.")}>Pause</button>;
  };
  render(<Said><Speaks /></Said>);
  fireEvent.click(screen.getByRole("button"));
  expect(screen.getByRole("status")).toHaveTextContent("Paused.");
  act(() => vi.advanceTimersByTime(5000));
  expect(screen.getByRole("status")).toBeEmptyDOMElement();
});

it("the drawn phone shows the first letter of an app and is only a drawing", () => {
  const { container } = render(<Phone size={3} apps={["shopping list"]} />);
  expect(container.firstElementChild).toHaveAttribute("aria-hidden", "true");
  expect(container.querySelector(".letter")).toHaveTextContent("S");
});

describe("a device stands there as its own box", () => {
  const { container: apple } = render(<OsSign os="mac" />);
  const sign = apple.querySelector("path")!.getAttribute("d")!;

  it.each(["mini", "laptop", "imac", "studio"] as const)("a Mac as %s has the sign of Apple on it once", (box) => {
    const { container } = render(<Device os="mac" box={box} />);
    expect(container.firstElementChild).toHaveAttribute("aria-hidden", "true");
    expect([...container.querySelectorAll("path")].filter((p) => p.getAttribute("d") === sign)).toHaveLength(1);
  });

  it("without a known box each system has its usual one, and no two look the same", () => {
    const drawn = (["mac", "win", "linux", "ios", "android"] as const).map((os) => render(<Device os={os} />).container.innerHTML);
    expect(new Set(drawn).size).toBe(5);
  });

  it("carries the mark of a paused one", () => {
    expect(render(<Device os="mac" mark="paused" />).container.querySelector("i path")).not.toBeNull();
    expect(render(<Device os="mac" />).container.querySelector("i")).toBeNull();
  });
});

describe("the signs of Windows, Linux, Apple and Android", () => {
  it.each(["win", "linux", "mac", "ios", "android"] as const)("%s is one drawing, and a word beside it says it to who does not see", (os) => {
    const { container } = render(<OsSign os={os} />);
    expect(container.firstElementChild).toHaveAttribute("aria-hidden", "true");
    expect(container.querySelectorAll("svg, img")).toHaveLength(1);
    expect(container.querySelector("i")).toBeNull();
  });

  it("does not fade when it is paused or silent: a small mark says it", () => {
    const { container, rerender } = render(<OsSign os="mac" mark="paused" />);
    const paused = container.querySelector("i path")!.getAttribute("d");
    rerender(<OsSign os="mac" mark="silent" />);
    expect(container.querySelector("i path")!.getAttribute("d")).not.toBe(paused);
  });

  it("stands on a drawn phone, and in the bar only where there is one of a kind", () => {
    const { container } = render(<Phone size={3} kind="android" />);
    expect(container.querySelector(".os.android")).not.toBeNull();
    cleanup();
    const one = { name: "Mac", says: "earns", on: true };
    const { container: bar } = render(<Bar macs={{ ...one, os: "mac" }} phones={{ ...one, name: "Phone", os: "ios" }} balance={0n} />);
    // A Mac and an iPhone have the same sign: in the bar the phone has its shape around it.
    expect([...bar.querySelectorAll(".os")].map((e) => e.className)).toEqual(["os dev laptop", "os dev iphone"]);
    cleanup();
    expect(render(<Bar macs={one} phones={one} balance={0n} />).container.querySelector(".os")).toBeNull();
  });
});
