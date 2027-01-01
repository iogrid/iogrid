import { configure } from "@testing-library/react";

// What a page shows a moment later comes later still on a busy machine: nobody gives up after one second. How long a whole test may take stands in vitest.config.ts.
configure({ asyncUtilTimeout: 10_000 });
