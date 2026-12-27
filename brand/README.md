# iogrid brand identity

The single source of truth for iogrid's **brand expression** — logo, voice, and palette intent. Everything that ships under the iogrid name — landing site, web management plane, daemon installer screens, App Store assets — aligns to this folder.

> **Implementation note.** The *live, code-enforced* design tokens (colors, type, spacing, radius, motion) live in [`web/src/styles/design-tokens.css`](../web/src/styles/design-tokens.css) and are documented in [`docs/design-system.md`](../docs/design-system.md) — the canonical authority. Since December 2026 the website has other colours and letters than the palette in this folder: `design-tokens.css` wins for anything that renders in the product; this folder governs brand-asset usage (logo, voice, clearspace).

## Contents

| Path | Purpose |
|------|---------|
| `logo/wordmark.svg` | The logo: the power sign and "Grid", for light grounds |
| `logo/mark.svg` | The power sign alone |
| `logo/monochrome.svg` | Single-color wordmark for one-ink prints, T-shirts, dark UI overlays |
| `logo/reversed.svg` | Light-on-dark wordmark for use on the brand-primary background |
| `colors.md` | Palette reference (primary, accent, neutral, semantic) — mirrors `design-tokens.css` |
| `typography.md` | Type system spec (UI / display / code / numerical) |
| `tokens/colors.json` | Machine-readable color tokens for brand assets |
| `tokens/spacing.json` | Spacing scale |

## Brand voice

| Audience | Tone | Example |
|----------|------|---------|
| Providers (supply side) | Friendly, candid, plain-spoken. Slightly conspiratorial-in-a-good-way. Always disclose what their PC is doing. | "Your PC is idle 16 hours a day. Let's put it to work — and you'll see every byte." |
| B2B customers (demand side) | Professional, technical, confident. Show pricing, show SLAs, show the audit log. | "Residential proxy with cryptographic audit. 30% cheaper than Bright Data. Same coverage." |
| Token / community | Utility-first, no price talk. The token is a unit of work, not a speculation. | "Earn $GRID for the work your PC contributes. Spend it on services. Or hold it. Your choice." |

Never use crypto-bro language, hype emojis, "to the moon," "wagmi," or any pump phrasing. iogrid is a network, not a meme coin.

## Logo construction

A **power sign** is the "io" of ioGrid: its bar is the "i", its ring is the "o". "Grid" follows in Outfit (SIL Open Font License), turned into paths. The bar is green because it is on, and as high as the "d". The "io" is never written a second time beside the sign.

| Ground | Word and ring | Bar |
|---|---|---|
| Light grounds and the pale fields | `#0E1A1E` | green `#17B26A` |
| Ink `#0E1A1E` and the night fields | white | green `#17B26A` |
| The full sun `#FFB133`, `#F3A52A` | `#0E1A1E` | deep green `#08703F`: the other one is not seen there |
| One ink only | one colour | the same colour |

In the website and the operators' app the logo is `Logo` (the word) and `LogoSign` (the sign alone) in `web/src/design/marks.tsx`; `--lit` is the colour of the bar.

## Clearspace + minimum size

- Clear space around any logo asset: `0.5 × cap-height` on all sides
- Minimum width: wordmark 80px, mark 24px
- Below those minimums, use the monochrome variant
