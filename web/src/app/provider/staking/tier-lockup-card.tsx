"use client";

/**
 * TierLockupCard — the lockup of a provider's $GRID earnings and the vesting
 * schedule of every payout (whitepaper §7). Everybody is on the Standard tier:
 * no service offers the others yet.
 */

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { DEFAULT_TIER, PROVIDER_TIERS } from "@/lib/provider-tiers";

export function TierLockupCard() {
  const activeTier = DEFAULT_TIER;
  return (
    <Card data-testid="tier-lockup-card">
      <CardHeader>
        <CardTitle>Earnings lockup &amp; tier</CardTitle>
        <p className="mt-1 text-sm text-muted-foreground">
          Every $GRID payout is auto-locked at receipt under the vesting
          program. Your tier sets the cliff, the linear-vest window, and
          your rewards multiplier.
        </p>
      </CardHeader>
      <CardContent className="space-y-5">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Stat
            label="Current tier"
            value={activeTier.name}
            hint="Mandatory base lockup"
          />
          <Stat
            label="Rewards multiplier"
            value={`${activeTier.multiplier.toFixed(2)}×`}
            hint="Applied to effective work weight"
          />
        </div>

        <div>
          <p className="mb-2 text-sm font-medium text-foreground">
            Tier ladder
          </p>
          <div className="overflow-hidden rounded-md border border-border">
            <table className="w-full text-sm">
              <thead className="bg-muted text-left text-xs uppercase text-muted-foreground">
                <tr>
                  <th className="px-3 py-2 font-medium">Tier</th>
                  <th className="px-3 py-2 font-medium">Cliff</th>
                  <th className="px-3 py-2 font-medium">Linear vest</th>
                  <th className="px-3 py-2 text-right font-medium">
                    Multiplier
                  </th>
                </tr>
              </thead>
              <tbody>
                {PROVIDER_TIERS.map((t) => {
                  const isActive = t.name === activeTier.name;
                  return (
                    <tr
                      key={t.name}
                      className={cn(
                        "border-t border-border",
                        isActive && "bg-success/10 dark:bg-success/15",
                      )}
                    >
                      <td className="px-3 py-2">
                        <span className="font-medium">{t.name}</span>
                        {isActive ? (
                          <span className="ml-2 rounded-full bg-success/15 px-2 py-0.5 text-[10px] font-semibold uppercase text-success dark:bg-success/15 dark:text-success">
                            Active
                          </span>
                        ) : null}
                        <span className="mt-0.5 block text-xs text-muted-foreground">
                          {t.blurb}
                        </span>
                      </td>
                      <td className="px-3 py-2 text-muted-foreground">
                        {t.cliffDays}d
                      </td>
                      <td className="px-3 py-2 text-muted-foreground">
                        {t.vestDays}d
                      </td>
                      <td className="px-3 py-2 text-right font-medium">
                        {t.multiplier.toFixed(2)}×
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <p className="mt-2 text-xs text-muted-foreground">
            Rolling, per-payout: each distribution starts its own clock —
            0% during the cliff, then linear to 100% over the vest window.
            The longer tiers cannot be chosen yet.
          </p>
        </div>
      </CardContent>
    </Card>
  );
}

function Stat({
  label,
  value,
  hint,
}: {
  label: string;
  value: string;
  hint?: string;
}) {
  return (
    <div className="rounded-md border border-border bg-card p-3">
      <p className="text-xs uppercase tracking-wide text-muted-foreground">
        {label}
      </p>
      <p className="mt-1 text-lg font-semibold text-foreground">{value}</p>
      {hint ? (
        <p className="mt-0.5 text-xs text-muted-foreground">{hint}</p>
      ) : null}
    </div>
  );
}
