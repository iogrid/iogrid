"use client";

import { Section, Trouble } from "@/design";
import { protoTimestampToMillis } from "@/lib/format";
import { read, useLook, useNow } from "@/lib/look";
import type { ListFiltersResponse } from "@/lib/types";
import { ago, count } from "@/lib/words";

/**
 * The rules of antiabuse-svc, as gateway-bff gives them out. The service keeps no list of what they have caught, so
 * there is none to show, and nothing is made up for a field that a rule does not have.
 */
export function AbusePanel() {
  const { data, error } = useLook(() => read<ListFiltersResponse>("/api/v1/admin/abuse-queue"));
  const now = useNow();
  const rules = data?.rules ?? [];
  return (
    <>
      {error ? <Trouble>The rules could not be loaded: {error}</Trouble> : null}
      {data === null && !error ? <p className="soft">They are being looked at.</p> : null}
      {data && rules.length === 0 ? <p>There is no rule now, so nothing is blocked.</p> : null}
      {rules.length ? (
        <Section title={count(rules.length, "rule")}>
          <ul className="list">
            {rules.map((rule) => {
              // Go writes the time as seconds and nanos and not as a text, so it is read first (#304).
              const changed = protoTimestampToMillis(rule.last_updated_at);
              return (
                <li key={rule.id || rule.slug} className="stk1" data-testid="rule">
                  <div className="w">
                    <b>{rule.description || rule.slug || rule.id || "A rule without a name"}</b>
                    <span>
                      {[rule.slug || rule.id, rule.version && `version ${rule.version}`].filter(Boolean).join(", ")}.{" "}
                      {changed === null ? "When it changed is not known." : `Changed ${ago(changed, now)}.`}
                    </span>
                  </div>
                </li>
              );
            })}
          </ul>
          {data?.ruleset_hash ? <p className="soft small none">The mark of these rules together: {data.ruleset_hash}</p> : null}
        </Section>
      ) : null}
    </>
  );
}
