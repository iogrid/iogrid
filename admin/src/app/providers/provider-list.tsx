"use client";

import * as React from "react";

import { formatMoney } from "@/lib/format";
import { hostInfoLines } from "@/lib/host-info";

import { CheckCell, OpenChecks, nameOf, type Provider } from "./build-check";

type ListResp = { providers?: Provider[]; page?: { nextPageToken?: string } };

// Money crosses the wire as proto3-JSON {currency, micros} where micros
// is the unit value × 1e6 (e.g. 11.05 $GRID == "11050000"). settledGrid
// is always $GRID; settledBuilds is the count of on-chain-settled iOS
// builds attributed to the provider.
type Money = { currency?: string; micros?: string };
type EarningsSummary = {
  settledGrid?: Money;
  settledBuilds?: string;
  totalEarned?: Money;
};
type EarningsResp = { summary?: EarningsSummary };

// Per-provider earnings cell state: undefined = not fetched yet,
// null = fetch failed (render "—"), else the parsed summary.
type EarningsCell = EarningsSummary | null | undefined;

/** micros → $GRID display string ("11050000" → "11.05 $GRID"). */
function gridFromMicros(m: Money | undefined): string {
  const micros = Number(m?.micros ?? 0);
  if (!Number.isFinite(micros) || micros === 0) return "0 $GRID";
  return formatMoney(micros / 1_000_000, "GRID");
}

/**
 * /providers list — fetches the registered-daemon roster from
 * the same-origin BFF proxy `/api/v1/providers/list` (#237, moved
 * out of web/src/app/api/v1/admin/providers/list/ in EPIC #422
 * Phase 1 — the entire admin/ app is admin-only, so `/admin` in
 * the URL would be redundant).
 *
 * The proxy reads the NextAuth session server-side, forwards to
 * providers-svc.ListProviders (Connect-RPC) with the IOGRID_SERVICE_TOKEN
 * + X-Iogrid-User-Id shim, and asserts the ADMIN role so the upstream
 * RequireRole check accepts the materialised Claims. Going same-origin
 * makes the NextAuth cookie ride the request and dodges the CORS
 * preflight that the previous cross-origin Connect-RPC call required.
 *
 * Earnings columns (#758): for each listed provider we additionally
 * fetch `/api/v1/admin/providers/{id}/earnings` (gateway-bff
 * GetAdminProviderEarnings → billing-svc.GetEarningsSummary, ADMIN-
 * gated, NOT ownership-gated) so the operator SEES the real settled
 * on-chain $GRID + build count for ANY provider — an operator's own
 * account owns other machines than the ones that run the builds, so
 * this is the only UI path to another provider's numbers.
 */
export function ProviderList() {
  const [providers, setProviders] = React.useState<Provider[] | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [more, setMore] = React.useState(false);
  // providerId → settled-$GRID earnings (lazily fetched after the list).
  const [earnings, setEarnings] = React.useState<Record<string, EarningsCell>>(
    {},
  );
  const [changes, changed] = React.useReducer((n: number) => n + 1, 0);

  React.useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const res = await fetch("/api/v1/providers/list", {
          method: "POST",
          credentials: "include",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ page: { pageSize: 200 } }),
        });
        if (!res.ok) {
          setError(`${res.status} ${await res.text()}`);
          return;
        }
        const json: ListResp = await res.json();
        if (cancelled) return;
        setProviders(json.providers ?? []);
        setMore(!!json.page?.nextPageToken);
      } catch (e) {
        if (!cancelled) setError(String(e));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [changes]);

  // Once the roster is in, fan out one earnings fetch per provider. Each
  // resolves independently so a single failure renders "—" for that row
  // without blocking the others or the roster itself.
  React.useEffect(() => {
    if (!providers || providers.length === 0) return;
    let cancelled = false;
    for (const p of providers) {
      const id = p.id?.value;
      if (!id) continue;
      (async () => {
        try {
          const res = await fetch(
            `/api/v1/admin/providers/${encodeURIComponent(id)}/earnings`,
            { credentials: "include", headers: { accept: "application/json" } },
          );
          if (!res.ok) {
            if (!cancelled) setEarnings((e) => ({ ...e, [id]: null }));
            return;
          }
          const json: EarningsResp = await res.json();
          if (!cancelled)
            setEarnings((e) => ({ ...e, [id]: json.summary ?? {} }));
        } catch {
          if (!cancelled) setEarnings((e) => ({ ...e, [id]: null }));
        }
      })();
    }
    return () => {
      cancelled = true;
    };
  }, [providers]);

  if (error) {
    return (
      <div className="rounded-md border border-red-300 bg-red-50 p-3 text-sm text-red-800 dark:border-red-700 dark:bg-red-950 dark:text-red-200">
        Could not load providers: {error}
      </div>
    );
  }
  if (providers === null) {
    return (
      <div className="rounded-md border p-3 text-sm text-muted-foreground">
        Loading providers…
      </div>
    );
  }
  if (providers.length === 0) {
    return (
      <div className="rounded-md border p-3 text-sm text-muted-foreground">
        No machine is paired yet. People add theirs at iogrid.org/onboard.
      </div>
    );
  }
  return (
    <div className="space-y-4">
      {more ? (
        <p role="alert" className="text-sm">
          There are more machines than these 200. Who of the others waits for the check does not
          stand here.
        </p>
      ) : null}
      <OpenChecks providers={providers} onChange={changed} />
      <div className="overflow-x-auto rounded-md border">
        <table className="w-full text-sm">
          <thead className="bg-muted/50">
            <tr>
              <th className="px-3 py-2 text-left font-medium">Provider</th>
              <th className="px-3 py-2 text-left font-medium">Machine</th>
              <th className="px-3 py-2 text-left font-medium">Owner</th>
              <th className="px-3 py-2 text-left font-medium">Status</th>
              <th className="px-3 py-2 text-left font-medium">Check</th>
              <th className="px-3 py-2 text-right font-medium">Settled $GRID</th>
              <th className="px-3 py-2 text-right font-medium">Builds</th>
              <th className="px-3 py-2 text-left font-medium">Registered</th>
              <th className="px-3 py-2 text-left font-medium">Last seen</th>
            </tr>
          </thead>
          <tbody>
            {providers.map((p) => {
              const id = p.id?.value ?? "";
              const owner = p.ownerUserId?.value ?? "";
              const e = earnings[id];
              return (
                <tr key={id} className="border-t">
                  <td className="px-3 py-2 font-mono text-xs">
                    {nameOf(p)}
                    <div className="text-[10px] text-muted-foreground">{id}</div>
                  </td>
                  <td className="px-3 py-2 text-xs" data-testid="machine">
                    {hostInfoLines(p.hostInfo).map((line) => (
                      <div key={line}>{line}</div>
                    ))}
                  </td>
                  <td className="px-3 py-2 font-mono text-xs">
                    {owner.slice(0, 8)}…
                  </td>
                  <td className="px-3 py-2 text-xs">
                    {(p.status ?? "")
                      .replace("PROVIDER_STATUS_", "")
                      .toLowerCase()}
                    {p.removedAt ? (
                      <div>removed by its owner {new Date(p.removedAt).toLocaleString()}</div>
                    ) : null}
                  </td>
                  <td className="px-3 py-2 text-xs">
                    <CheckCell provider={p} onChange={changed} />
                  </td>
                  <td className="px-3 py-2 text-right font-mono text-xs tabular-nums">
                    {e === undefined ? (
                      <span className="text-muted-foreground">…</span>
                    ) : e === null ? (
                      <span className="text-muted-foreground">—</span>
                    ) : (
                      gridFromMicros(e.settledGrid)
                    )}
                  </td>
                  <td className="px-3 py-2 text-right font-mono text-xs tabular-nums">
                    {e === undefined ? (
                      <span className="text-muted-foreground">…</span>
                    ) : e === null ? (
                      <span className="text-muted-foreground">—</span>
                    ) : (
                      Number(e.settledBuilds ?? 0)
                    )}
                  </td>
                  <td className="px-3 py-2 text-xs">
                    {p.registeredAt
                      ? new Date(p.registeredAt).toLocaleString()
                      : "—"}
                  </td>
                  <td className="px-3 py-2 text-xs">
                    {p.lastSeenAt ? new Date(p.lastSeenAt).toLocaleString() : "—"}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}
