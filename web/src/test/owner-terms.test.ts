import { createHash } from "node:crypto";
import { expect, it } from "vitest";

import { OWNER_TERMS, OWNER_TERMS_VERSION } from "@/content/owner-terms";

// The date is stored with what an owner accepts, so it has to name one text. Whoever changes the
// text gives it the date of that day, and puts both here.
it("has a new date when the text for owners changes", () => {
  const text = createHash("sha256").update(JSON.stringify(OWNER_TERMS)).digest("hex").slice(0, 16);
  expect({ version: OWNER_TERMS_VERSION, text }).toEqual({ version: "2026-12-27", text: "d84b07ab783d8ca7" });
});
