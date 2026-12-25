/**
 * The way back of the visitor's phone (Android's button, a swipe from the edge) belongs to the app
 * while the app fills the screen, and must not leave the page by accident. No page can forbid it.
 * But a page can put one more entry into the history: then that one is gone, and not the page.
 * It is no trap: the menu ends the demo, and a browser leaves the page after a few steps back
 * without a touch between them.
 */

/** The step back that is on its way is our own. */
let own = false;

const isHeld = () => Boolean((window.history.state as { demo?: boolean } | null)?.demo);
const put = () => window.history.pushState({ demo: true }, "");

/** `back` is called for each step back. What this returns takes the entry away again. */
export function holdBack(back: () => void): () => void {
  if (!isHeld()) put(); // it is there after a reload
  const moved = () => {
    if (isHeld()) return;
    const link = window.location.hash !== ""; // the same link once more in this tab, and no step back
    put();
    if (own) own = false;
    else if (!link) back();
  };
  window.addEventListener("popstate", moved);
  return () => {
    window.removeEventListener("popstate", moved);
    if (!isHeld()) return;
    own = true;
    window.addEventListener("popstate", () => (own = false), { once: true });
    window.history.back();
  };
}
