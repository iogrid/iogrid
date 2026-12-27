/**
 * A window takes a moment to turn with its phone, and meanwhile has the shape of before. So the phone is not seen for that
 * moment, and then is there, large and turned. Only its opacity changes: a touch finds the picture where it is.
 */
function appears(phone: HTMLElement): void {
  if (window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
  phone.animate?.([{ opacity: 0 }, { opacity: 0, offset: 0.35 }, { opacity: 1 }], { duration: 340, easing: "ease-out" });
}

/** So many colours along an edge of the picture, and so many across all of the screen. */
const ALONG = 64;
const ACROSS = 4;
/** Not with each picture: it is only the edge, and a phone has better things to do. */
const EVERY = 100;

/** The screen may be so many times as wide (or as high) as the picture. Beyond that all around it is black. */
const MOST = 2;

/**
 * What lies around the picture where it fills the screen. A visitor's phone is rarely as wide and
 * high as the simulated one, and the picture is never stretched or cut. The stripes that are left
 * have the colours of the picture's own edge: a few points of it, which the browser draws large and
 * soft behind the picture. Where they would be larger than the picture, as beside an upright one on
 * a mobile that lies on its side, one could not see any more where the phone ends: there is nothing
 * then. A phone in its body (body.tsx) has none.
 */
export class Edges {
  private from?: HTMLCanvasElement | HTMLVideoElement;
  private last = 0;
  private timer?: ReturnType<typeof setTimeout>;

  constructor(
    /** Behind the picture, as large as the screen. */
    private readonly glass: HTMLCanvasElement,
    /** As large as the picture. Its shape is in `--shape`. */
    private readonly box: HTMLElement,
  ) {
    window.addEventListener("resize", this.again);
  }

  /** In the same step as the size of the canvas, or one could see the picture out of shape. Its body turns in that step too. */
  shape(width: number, height: number): void {
    const { box } = this;
    const wide = width > height;
    const turns = box.style.getPropertyValue("--shape") !== "" && wide !== box.hasAttribute("data-wide");
    box.style.setProperty("--shape", String(width / height));
    box.toggleAttribute("data-wide", wide);
    if (turns && box.dataset.held) appears(box);
  }

  /** There is something new in `from`. */
  changed(from: HTMLCanvasElement | HTMLVideoElement): void {
    this.from = from;
    if (this.timer) return;
    const wait = this.last + EVERY - performance.now();
    if (wait <= 0) this.paint();
    else this.timer = setTimeout(this.paint, wait);
  }

  close(): void {
    clearTimeout(this.timer);
    window.removeEventListener("resize", this.again);
  }

  /** The stripes may be at other sides now. */
  private readonly again = () => {
    if (this.from) this.changed(this.from);
  };

  private readonly paint = () => {
    this.timer = undefined;
    this.last = performance.now();
    const { glass, from } = this;
    const [w, h] = from instanceof HTMLVideoElement ? [from.videoWidth, from.videoHeight] : [from!.width, from!.height];
    const { clientWidth, clientHeight } = glass;
    if (!w || !h || !clientHeight) return;
    const wider = clientWidth / clientHeight / (w / h);
    if (Math.max(wider, 1 / wider) > MOST) {
      glass.width = 0;
      return;
    }
    const beside = wider > 1;
    const [width, height] = beside ? [ACROSS, ALONG] : [ALONG, ACROSS];
    if (glass.width !== width) glass.width = width;
    if (glass.height !== height) glass.height = height;
    const at = glass.getContext("2d");
    if (!at) return;
    // One half for each edge: in between, the picture lies on it.
    const half = ACROSS / 2;
    const thin = 2;
    if (beside) {
      at.drawImage(from!, 0, 0, thin, h, 0, 0, half, ALONG);
      at.drawImage(from!, w - thin, 0, thin, h, half, 0, half, ALONG);
    } else {
      at.drawImage(from!, 0, 0, w, thin, 0, 0, ALONG, half);
      at.drawImage(from!, 0, h - thin, w, thin, 0, half, ALONG, half);
    }
  };
}
