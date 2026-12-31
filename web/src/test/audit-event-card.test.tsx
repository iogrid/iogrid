import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { AuditEventCard } from "@/components/dashboard/audit-event-card";
import type { AuditEvent } from "@/lib/types";

const baseEvent: AuditEvent = {
  kind: "EVENT_KIND_WORKLOAD_DISPATCHED",
  occurredAt: new Date().toISOString(),
  workloadType: "WORKLOAD_TYPE_BANDWIDTH",
  category: "e_commerce",
  customerDisplayName: "Acme Inc.",
  destinationSummary: "api.example.com",
  bytes: "1048576",
};

describe("AuditEventCard", () => {
  it("renders all the basic event metadata", () => {
    render(<AuditEventCard event={baseEvent} />);
    expect(screen.getByText("Workload dispatched")).toBeInTheDocument();
    expect(screen.getByTestId("audit-category")).toHaveTextContent("E Commerce");
    expect(screen.getByText("Acme Inc.")).toBeInTheDocument();
    expect(screen.getByText("api.example.com")).toBeInTheDocument();
    expect(screen.getByText(/transferred/)).toBeInTheDocument();
  });

  // Machines do not receive a block, so the card must not offer one.
  it("has no block buttons", () => {
    render(<AuditEventCard event={baseEvent} />);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("applies the destructive accent on blocked events", () => {
    // EPIC #422 Phase 2.2: status hues moved off the raw `rose-*`
    // palette and onto the semantic `destructive` token so the card
    // participates in the unified design system. The accent is still
    // emitted; the class name just spells "destructive" now.
    const { container } = render(
      <AuditEventCard
        event={{ ...baseEvent, kind: "EVENT_KIND_WORKLOAD_BLOCKED" }}
      />,
    );
    const card = container.querySelector('[data-testid="audit-event-card"]');
    expect(card?.className).toContain("destructive");
  });

  /**
   * Regression for #314: gateway-bff emits proto enums as numeric tags
   * via encoding/json. The card must still render the right label and
   * accent when `kind` arrives as a number.
   */
  it("accepts numeric proto-tag wire form for kind", () => {
    const { container } = render(
      <AuditEventCard event={{ ...baseEvent, kind: 3 as unknown as number }} />,
    );
    expect(screen.getByText("Workload blocked")).toBeInTheDocument();
    const card = container.querySelector('[data-testid="audit-event-card"]');
    expect(card?.className).toContain("destructive");
    expect(card?.getAttribute("data-kind")).toBe("EVENT_KIND_WORKLOAD_BLOCKED");
  });

  /**
   * Regression for #319: the body MUST NOT contain the "Customer-X"
   * placeholder under any circumstance. Older versions of this card
   * fell back to it for non-customer event kinds and for customer
   * events with no display name; both cases now route through the
   * discriminated renderer.
   */
  describe("#319 — no phantom Customer-X placeholder", () => {
    it("says 'A customer' for a customer event without a name", () => {
      const category = "WORKLOAD_CATEGORY_UNSPECIFIED";
      render(<AuditEventCard event={{ ...baseEvent, kind: 5, customerDisplayName: "", category }} />);
      expect(screen.queryByTestId("audit-category")).toBeNull();
      expect(screen.getByText("Suspicious request")).toBeInTheDocument();
      expect(screen.getByTestId("audit-event-body")).toHaveTextContent(
        /^A customer→api\.example\.com$/,
      );
    });

    const states = "SCHEDULER_STATE_";
    it.each<[string, Record<string, string> | undefined]>([
      ["It was added to your account.", { transition: "paired" }],
      ["It was set up again. What you had switched on there is asked at the computer again.", { transition: "set_up_again" }],
      ["iogrid has stopped it.", { transition: "deactivated", reason: "a note of ours" }],
      ["iogrid has stopped it. It gets nothing new: It is slow.", { transition: "held", held: "true", reason: "It is slow.", by: "an-id" }],
      ["iogrid lets it work again: Repaired", { transition: "held", held: "false", reason: "Repaired", by: "an-id" }],
      ["You asked iogrid to check it.", { transition: "build_check_asked", by: "an-id" }],
      ["You removed it from your account.", { transition: "removed", by: "an-id" }],
      ["iogrid lets it build private apps too.", { transition: "build_trust", trusted: "true", by: "an-id" }],
      ["iogrid does not let it build private apps any more.", { transition: "build_trust", trusted: "false" }],
      ["None of its limits is reached.", { from: `${states}UNSPECIFIED`, to: `${states}ACTIVE` }],
      [
        "Its monthly limit for internet traffic is reached, or set to 0. That does not hold back builds and phones.",
        { to: `${states}PAUSED_BANDWIDTH_CAP` },
      ],
      ["Somebody uses it. That does not hold back builds and phones.", { to: `${states}PAUSED_USER_ACTIVE` }],
      ["It was paused, on the website or at the machine itself.", { to: `${states}UNSPECIFIED` }],
      ["You paused it on the website.", { to: `${states}PAUSED_OPERATIONS` }],
      ["It has reported a change.", undefined],
    ])("says in plain words what happened to the machine: %s", (words, metadata) => {
      const { container } = render(
        <AuditEventCard
          event={{
            ...baseEvent,
            kind: "EVENT_KIND_SCHEDULER_TRANSITION",
            customerDisplayName: "",
            destinationSummary: "",
            category: "",
            metadata,
          }}
        />,
      );
      expect(screen.getByText("Your machine")).toBeInTheDocument();
      expect(screen.getByTestId("audit-event-body").textContent).toBe(words);
      expect(screen.queryByTestId("audit-category")).toBeNull();
      expect(container).not.toHaveTextContent(/scheduler|state_|customer-x/i);
    });

    it("renders a debug row for stray KEEPALIVE events", () => {
      const { container } = render(
        <AuditEventCard
          event={{
            ...baseEvent,
            kind: "EVENT_KIND_KEEPALIVE",
            customerDisplayName: "",
            destinationSummary: "",
            category: "",
          }}
        />,
      );
      expect(container.textContent ?? "").not.toContain("Customer-X");
      expect(screen.getByText(/stream keep-alive/i)).toBeInTheDocument();
    });

    it("renders an honest fallback for an unknown numeric kind without inventing a customer", () => {
      const { container } = render(
        <AuditEventCard
          event={{
            ...baseEvent,
            // 99 is well past the proto's defined enum range.
            kind: 99 as unknown as number,
            customerDisplayName: "",
            destinationSummary: "",
            category: "",
            metadata: { reason: "experimental" },
          }}
        />,
      );
      expect(container.textContent ?? "").not.toContain("Customer-X");
      expect(screen.getByText("Event")).toBeInTheDocument();
      expect(screen.getByText(/reason=experimental/)).toBeInTheDocument();
    });
  });
});
