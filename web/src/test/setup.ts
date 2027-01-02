import { configure } from "@testing-library/react";
import * as React from "react";
import { beforeEach } from "vitest";

// What a page shows a moment later comes later still on a busy machine: nobody gives up after one second. How long a whole test may take stands in vitest.config.ts.
configure({ asyncUtilTimeout: 10_000 });

/** The steps, `act(...)`, that are open: React says it nowhere else. Another version of React has another name for it, and then nothing is waited for. */
const steps = (React as unknown as Record<string, { ReactCurrentActQueue?: { current: unknown } } | undefined>).__SECRET_INTERNALS_DO_NOT_USE_OR_YOU_WILL_BE_FIRED?.ReactCurrentActQueue;
/** The real one, whatever a test has put in its place. */
const later = setTimeout;
let tries = 500;

// A test that took too long is cut, and the step in its middle goes on. When the next test begins one before it is over, React
// loses count, and from there on every page of the file stays empty: one slow test, and 85 behind it fall. So that step ends first.
// One that never ends is waited for once.
beforeEach(async () => {
  for (; steps?.current && tries > 0; tries--) await new Promise((done) => later(done, 10));
});
