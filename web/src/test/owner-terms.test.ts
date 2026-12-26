import { createHash } from "node:crypto";
import { expect, it } from "vitest";

import { ownerTerms, ownerTermsVersion } from "@/content/owner-terms";

// The date is stored with what an owner accepts, so it has to name one text. Whoever changes the
// text gives it the date of that day, and puts both here.
it.each([
  { switches: false, version: "2026-12-26", text: "5235e2ae9dd73f14" },
  { switches: true, version: "2026-12-27", text: "d84b07ab783d8ca7" },
])("has a new date when the text for owners changes: $version", ({ switches, version, text }) => {
  const sum = createHash("sha256").update(JSON.stringify(ownerTerms(switches))).digest("hex").slice(0, 16);
  expect({ version: ownerTermsVersion(switches), text: sum }).toEqual({ version, text });
});
