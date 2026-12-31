// Run before "expo prebuild": this build has no accounts (src/lib/build-options.ts) and opens no links to
// iogrid.org, because each of the two needs a right of its own from Apple.
import { readFileSync, writeFileSync } from "node:fs";

const all = JSON.parse(readFileSync("app.json", "utf8"));
all.expo.extra.accounts = false;
delete all.expo.ios.associatedDomains;
writeFileSync("app.json", JSON.stringify(all, null, 2) + "\n");
