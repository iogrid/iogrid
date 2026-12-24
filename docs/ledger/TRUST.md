# Trust ledger: what a person has walked

> **WHAT:** Which surfaces a person has used on a running installation, and what they saw.
> **POINTER:** What is in the code and what is missing → [TRACKER.md](./TRACKER.md). How to walk → [UAT-TEMPLATE.md](./UAT-TEMPLATE.md).

A surface is in one of four states:

| State | Meaning |
|---|---|
| **UNVERIFIED** (default) | The code is on `main` and CI is green. Nobody has walked it yet. |
| **VERIFIED-PASS** | A person walked the surface on a fresh installation; the screenshots are attached to the issue. |
| **VERIFIED-FAIL** | The walk failed, although CI was green. |
| **VERIFIED-PARTIAL** | Some parts pass, others fail. |

A pull request that changes a surface puts it back to UNVERIFIED.

## Entries

None is valid today: every surface that was walked in May and June 2026 has been changed since. The old entries are in
Git's history: `git log -- docs/ledger/TRUST.md`.

A new entry names no person, no mail address and no machine:

| Surface | State | Date | Evidence | Pull request |
|---|---|---|---|---|
| `/path` or screen | one of the four | `YYYY-MM-DD` | link to the comment with the screenshots | `#n` |
