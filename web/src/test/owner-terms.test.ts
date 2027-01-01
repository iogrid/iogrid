import { createHash } from "node:crypto";
import { expect, it } from "vitest";

import { ownerTerms, ownerTermsVersion } from "@/content/owner-terms";

// The date is stored with what an owner accepts, so it has to name one text. Whoever changes the
// text gives it the date of that day, and puts both here.
it.each([
  { switches: false, homes: false, version: "2026-12-26", text: "5235e2ae9dd73f14" },
  { switches: false, homes: true, version: "2026-12-26", text: "5235e2ae9dd73f14" },
  { switches: true, homes: false, version: "2026-12-28", text: "31bb735bd300fb02" },
  { switches: true, homes: true, version: "2027-01-01", text: "a9a66db7ca75bef8" },
])("has a new date when the text for owners changes: $version", ({ switches, homes, version, text }) => {
  const sum = createHash("sha256").update(JSON.stringify(ownerTerms(switches, homes))).digest("hex").slice(0, 16);
  expect({ version: ownerTermsVersion(switches, homes), text: sum }).toEqual({ version, text });
});
