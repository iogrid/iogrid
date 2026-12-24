import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Alarms } from "@/app/alarms";
import { CreditPanel } from "@/app/credit/panel";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import { formatGrid, parseGrid } from "@/lib/grid";

const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const FROZEN = "33333333-3333-4333-8333-333333333333";
const BUILD = "0123456789abcdef0123456789abcdef";
const now = new Date().toISOString();

const get = vi.fn();
const post = vi.fn();
beforeEach(() => {
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  vi.spyOn(toast, "error");
  vi.spyOn(toast, "success");
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});

describe("amounts", () => {
  it("are exact in both directions", () => {
    for (const [text, units, shown] of [
      ["0.5", "500000000", "0.5 GRID"],
      ["1000", "1000000000000", "1,000 GRID"],
      ["0.000000001", "1", "0.000000001 GRID"],
      [" 12.340 ", "12340000000", "12.34 GRID"],
      // More digits than a number can hold.
      ["999999999.999999999", "999999999999999999", "999,999,999.999999999 GRID"],
    ] as const) {
      expect(parseGrid(text), text).toBe(units);
      expect(formatGrid(units), text).toBe(shown);
    }
    expect(formatGrid("0")).toBe("0 GRID");
  });

  it("are refused when they could mean something else", () => {
    for (const text of ["", "0", "0.0", "-1", "1,5", "1,000", "1e3", "0x10", ".5", "5.", "1.0000000001", "ten"]) {
      expect(parseGrid(text), text).toBeNull();
    }
  });
});

const type = (form: string, label: string, value: string) =>
  fireEvent.change(within(screen.getByRole("form", { name: form })).getByLabelText(label), { target: { value } });
const submit = (form: string) => fireEvent.submit(screen.getByRole("form", { name: form }));

describe("the page of the credit", () => {
  beforeEach(() => {
    get.mockResolvedValue({
      accounts: [
        { workspace_id: FROZEN, available: "0", reserved: "0", frozen_at: now, frozen_why: "abuse", updated_at: now },
        { workspace_id: WORKSPACE, available: "1500000000", reserved: "30000000000", updated_at: now },
      ],
      open_holds: [
        { build_id: BUILD, workspace_id: WORKSPACE, reserved: "30000000000", charged: "0", created_at: now },
      ],
    });
  });

  async function open() {
    render(<CreditPanel />);
    await screen.findByText("1.5 GRID");
  }

  it("shows the balances and the open holds", async () => {
    await open();
    expect(within(screen.getByRole("region", { name: "Balances" })).getByText("30 GRID")).toBeInTheDocument();
    expect(screen.getByText(/abuse/)).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Open holds" })).getByText(BUILD)).toBeInTheDocument();
  });

  it("sends the same grant again after a lost connection, and a new one after a yes", async () => {
    await open();
    type("Give credit", "Workspace", ` ${WORKSPACE.toUpperCase()} `);
    expect(screen.getByTestId("workspace-balance")).toHaveTextContent("Has 1.5 GRID now.");
    type("Give credit", "Amount in GRID", "100");
    type("Give credit", "Reason", "trial");

    post.mockRejectedValueOnce(new Error("Failed to fetch")).mockResolvedValue({});
    submit("Give credit");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to fetch"));
    submit("Give credit");
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("100 GRID given."));
    type("Give credit", "Amount in GRID", "100");
    type("Give credit", "Reason", "trial");
    submit("Give credit");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3));

    const sent = post.mock.calls.map(([path, body]) => {
      expect(path).toBe("/api/v1/admin/credit/grants");
      expect(body).toMatchObject({ workspace_id: WORKSPACE, amount: "100000000000", reason: "trial" });
      return (body as { id: string }).id;
    });
    expect(sent[1]).toBe(sent[0]);
    expect(sent[2]).not.toBe(sent[0]);
  });

  it("says so when the lost try has arrived and the form was changed since", async () => {
    await open();
    type("Give credit", "Workspace", WORKSPACE);
    type("Give credit", "Amount in GRID", "200");
    type("Give credit", "Reason", "trial");
    post.mockRejectedValueOnce(new ApiError(409, "other_content", "x")).mockResolvedValue({});
    submit("Give credit");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("Look at the balance")));
    expect(get).toHaveBeenCalledTimes(2);
    submit("Give credit");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls[1]![1].id).not.toBe(post.mock.calls[0]![1].id);
  });

  it("sends no amount that it does not understand", async () => {
    await open();
    type("Give credit", "Workspace", WORKSPACE);
    type("Give credit", "Amount in GRID", "1,5");
    type("Give credit", "Reason", "trial");
    submit("Give credit");
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining("The amount"));
    expect(post).not.toHaveBeenCalled();
  });

  it("refunds the build that was chosen", async () => {
    await open();
    fireEvent.click(screen.getByRole("button", { name: `Choose ${BUILD}` }));
    type("Give the charge of a build back", "Reason", "our store was away");
    post.mockResolvedValue({ charged: "6000000000" });
    submit("Give the charge of a build back");
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(expect.stringContaining("6 GRID given back")));
    expect(post).toHaveBeenCalledWith(`/api/v1/admin/credit/holds/${BUILD}/refund`, { reason: "our store was away" });
  });

  it("freezes a workspace, and unfreezes one that is frozen", async () => {
    await open();
    post.mockResolvedValue({});
    fireEvent.click(screen.getByRole("button", { name: `Choose ${WORKSPACE}` }));
    type("Freeze a workspace", "Reason", "abuse");
    submit("Freeze a workspace");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    fireEvent.click(screen.getByRole("button", { name: `Choose ${FROZEN}` }));
    type("Unfreeze a workspace", "Reason", "a mistake");
    submit("Unfreeze a workspace");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    expect(post.mock.calls).toEqual([
      [`/api/v1/admin/credit/accounts/${WORKSPACE}/freeze`, { frozen: true, reason: "abuse" }],
      [`/api/v1/admin/credit/accounts/${FROZEN}/freeze`, { frozen: false, reason: "a mistake" }],
    ]);
  });
});

describe("the alarms of the first page", () => {
  const alarms = [
    { id: 8, text: "Build b2 has no answer.", created_at: now },
    { id: 7, text: "Build b1 has no answer.", created_at: now, mailed_at: now },
  ];

  it("stay until they are closed", async () => {
    get.mockResolvedValueOnce({ alarms }).mockResolvedValue({ alarms: alarms.slice(1) });
    render(<Alarms />);
    const row = (await screen.findByText("Build b2 has no answer.")).closest("li")!;
    expect(row).toHaveTextContent("not mailed");
    expect(screen.getByText("Build b1 has no answer.").closest("li")).not.toHaveTextContent("not mailed");
    post.mockResolvedValue({});
    fireEvent.click(within(row).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByText("Build b2 has no answer.")).toBeNull());
    expect(post).toHaveBeenCalledWith("/api/v1/admin/alarms/8/close", {});
    expect(screen.getByText("Build b1 has no answer.")).toBeInTheDocument();
  });

  it("are not said to be none when nobody knows", async () => {
    get.mockRejectedValue(new Error("billing-svc did not answer"));
    render(<Alarms />);
    expect(await screen.findByRole("alert")).toHaveTextContent("billing-svc did not answer");
    expect(screen.queryByText("No open alarms.")).toBeNull();
  });

  it("are none when there is none", async () => {
    get.mockResolvedValue({ alarms: [] });
    render(<Alarms />);
    expect(await screen.findByText("No open alarms.")).toBeInTheDocument();
  });
});
