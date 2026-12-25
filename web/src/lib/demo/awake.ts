/**
 * Keeps the screen of a phone on while the page is seen. A phone locks itself after half a
 * minute without a touch, which stops the page, and a demo without its visitor ends.
 *
 * Safari gives the first lock only right after a tap, so `on` belongs into the click on
 * "Start". After the page was loaded again the next tap brings it; a tap into the app is no
 * click, only the end of a touch. A browser may have no such
 * lock, or refuse it, as a phone does that saves power: `changed` says whether there is one,
 * and the page tells the visitor what to do without it.
 */
export class Awake {
  private wanted = false;
  private asking = false;
  private lock?: WakeLockSentinel;

  constructor(private readonly changed: (held: boolean) => void) {}

  on(): void {
    if (!this.wanted) {
      this.wanted = true;
      document.addEventListener("visibilitychange", this.ask);
      document.addEventListener("click", this.ask, true);
      document.addEventListener("touchend", this.ask, true);
    }
    void this.ask();
  }

  off(): void {
    this.wanted = false;
    document.removeEventListener("visibilitychange", this.ask);
    document.removeEventListener("click", this.ask, true);
    document.removeEventListener("touchend", this.ask, true);
    void this.lock?.release();
    this.lock = undefined;
  }

  /** The browser takes the lock away whenever the page is not seen, and may do so at any time. */
  private readonly ask = async () => {
    if (this.asking || (this.lock && !this.lock.released) || document.visibilityState !== "visible") return;
    this.asking = true;
    try {
      const lock = await navigator.wakeLock?.request("screen");
      this.lock = lock;
      lock?.addEventListener("release", () => this.lock === lock && this.changed(false));
    } catch {
      // Not allowed now.
    }
    this.asking = false;
    if (!this.wanted) return this.off();
    this.changed(this.lock !== undefined && !this.lock.released);
  };
}
