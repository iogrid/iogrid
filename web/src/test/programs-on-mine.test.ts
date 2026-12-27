import { expect, it } from "vitest";

import type { HomeMac } from "@/lib/home/answer";
import { macSays } from "@/lib/home/macs";
import { ofMac } from "@/lib/home/ran";
import { runsNow } from "@/lib/home/runs";
import { runningNow } from "@/lib/running";
import type { EarningBuild, RunningNow } from "@/lib/types";

const at = new Date().toISOString();
const run = (part: Partial<RunningNow>): RunningNow => ({ build_id: "r1", provider_id: "pc", phone: false, program: true, minutes: 12, charged: "2000", own: false, ...part });
const pc = (...now: RunningNow[]) => ({ id: "pc", name: "Attic PC", mac: false, state: "works", now, about: { does: {} } }) as unknown as HomeMac;

it("a computer says which program runs on it, and never calls it an app", () => {
  expect(macSays(pc(run({})))).toMatchObject({ is: "is earning.", text: "Somebody’s program, 12 minutes so far." });
  expect(macSays(pc(run({ minutes: 0, charged: "0" }))).text).toBe("Somebody’s program. It is just starting.");
  expect(macSays(pc(run({}), run({ build_id: "r2" }))).text).toBe("Two orders of others are on it.");
  expect(macSays(pc(run({ own: true, charged: "0" })))).toMatchObject({ is: "runs your program.", text: "Your own program on your own computer: it costs you nothing, and brings nothing." });
  expect(runsNow("computers", [pc(run({}))])).toBe("one now, on Attic PC");
  expect(runsNow("builds", [pc(run({}))])).toBeUndefined();
  expect(runningNow([run({})])).toBe("Running now: 12 minutes. It is booked every few minutes.");
});

it("its list has the program that runs once, and what programs and AI models brought before", () => {
  const earned = (part: Partial<EarningBuild>) =>
    ({ provider_id: "pc", minutes: 30, amount: "1700", paid: "0", state: "credited", credited: "1700", running: false, closed_at: at, payable_from: at, ...part }) as EarningBuild;
  const builds = [
    earned({ build_id: "r1", program: true, running: true, minutes: 10, amount: "850", credited: "850" }),
    earned({ build_id: "r0", program: true }),
    earned({ build_id: "a0", ai: true, minutes: 0 }),
  ];
  const { list, sum } = ofMac(pc(run({})), { builds, since: 0, span: "" }, 85);
  expect(list.map((w) => [w.id, w.what, w.amount])).toEqual([
    ["r1", "Somebody’s program", 1700n],
    ["r0", "Somebody’s program", 1700n],
    ["a0", "Answers of an AI model", 1700n],
  ]);
  expect(list[2]!.when).not.toContain("minute");
  expect(sum).toBe(5100n);
});
