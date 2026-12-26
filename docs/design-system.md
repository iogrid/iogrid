# How ioGrid looks

Canonical for everything that one sees on the website. Since 26 December 2026.

**Colour says one thing only: this runs now.** Sun is what comes in (a Mac earns), night is what goes out
(a phone is open), red is trouble. Everything else is ink on paper. Between the two stands the balance, once.

## Where it is

| File | What |
|---|---|
| [`web/src/styles/design-tokens.css`](../web/src/styles/design-tokens.css) | The values: colour, type, space, motion, light and dark. With a line on each |
| [`web/src/design/`](../web/src/design) | The parts, one import: `@/design`. Their style is `design.css`, below the class `.io`, and `mac.css` for the pages of a Mac: `Head` with a `picture`, and the class `one` for a page that decides one thing (a mobile then shows no bar and no foot) |
| [`web/src/components/layout/frame.tsx`](../web/src/components/layout/frame.tsx) | `Frame` and `Page`: what stands around each page of somebody who is signed in |
| [`web/src/app/fonts/`](../web/src/app/fonts) | Funnel Display and Funnel Sans with their licence (OFL). Never from another server |
| `/parts` | All parts on one page, with `IOGRID_PARTS_PAGE=1` or `next dev`. Not there in production |

A page is `<div className="io">` with parts in it. Pages that are not rebuilt yet have the frame around their old
content: the old names (`bg-card`, `text-muted-foreground`, `components/ui/*`) stand on the new values until the last
of these pages is gone.

## Rules

- **One number.** What somebody has is the same in the bar, on Home and on the balance page: `sumOf` of
  `lib/wallet.tsx`. A page never adds up by itself, and there is no sum while a part of it is missing.
- **What somebody has is cut, never rounded up** (`atMost`). A price or a movement is rounded (`short`).
- **One button decides**, and on a mobile of 390 x 664 it is in the first screen, not below the bar.
- **A picture never starts a cost.** The headline is the link to its page.
- **Sizes in `rem`**, large numbers `min()` or `clamp()`: with text at 200 % nothing leaves the screen.
- **Colour is never the only sign:** in has a bar, out has a ring, trouble has a word.
- WCAG 2.2 AA in light and dark, everything by keyboard, no movement for whoever wants none.
- **No sentence that is not true today.** What is not known is not said, and no 0 stands for "no answer".
