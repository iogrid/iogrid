import { endOf, lineOf, offerOf, placeOf } from "./description";
import type { Candidate, End, ToServer } from "./protocol";

/** Whoever has heard nothing for so long gives the line up. ICE itself notices it after 5 s and more. */
const SILENT = 1_200;

/** So many places of one end count in a try. */
const PLACES = 8;

/** So much may lie in the browser. Then the relay alone brings what comes next. */
const PILE = 16 << 10;

export interface LineEvents {
  /** The video shows the first picture that came this way. */
  seen(): void;
  /** It is broken. `never`: this browser cannot show such a picture at all. */
  broken(never: boolean): void;
}

/**
 * One line straight to the device: WebRTC, with a picture for the video and one channel for
 * the fingers (docs/contracts/demo-v1, "The direct way"). It is made for the offer of one try,
 * and used once.
 */
export class Line {
  private readonly pc: RTCPeerConnection;
  private readonly hands: RTCDataChannel;
  /** Our end is on its way to the device. Not sooner do places count, on either side. */
  private readonly answered: Promise<boolean>;
  private silence?: ReturnType<typeof setTimeout>;
  private closed = false;

  constructor(
    private readonly id: number,
    offer: End,
    stun: string[],
    private readonly video: HTMLVideoElement,
    private readonly relay: (m: ToServer) => void,
    private readonly on: LineEvents,
  ) {
    const pc = new RTCPeerConnection({
      iceServers: stun.length > 0 ? [{ urls: stun.map((s) => `stun:${s}`) }] : [],
      bundlePolicy: "max-bundle",
    });
    this.pc = pc;
    // Nothing is sent twice in it: the relay brings what is lost, and sooner.
    this.hands = pc.createDataChannel("hands", { negotiated: true, id: 0, ordered: false, maxRetransmits: 0 });
    this.hands.onopen = () => this.heard();
    this.hands.onmessage = (e: MessageEvent<unknown>) => this.message(e.data);
    this.hands.onclose = () => this.fails();
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === "failed") this.fails();
    };
    pc.ontrack = (e) => this.shows(e);
    let places = 0;
    pc.onicecandidate = ({ candidate }) => {
      const place = candidate && placeOf(candidate.candidate);
      if (!place || ++places > PLACES) return;
      void this.answered.then((yes) => yes && !this.closed && relay({ t: "candidate", try: id, ...place }));
    };
    this.answered = this.answer(offer).catch(() => {
      this.fails();
      return false;
    });
  }

  /** The device may be reached there. */
  place(c: Candidate): void {
    const add = async (yes: boolean) => {
      if (yes && !this.closed) await this.pc.addIceCandidate({ candidate: lineOf(c), sdpMid: "0", sdpMLineIndex: 0 });
    };
    this.answered.then(add).catch(() => {}); // one that the browser does not take. There are others
  }

  /** A copy of what the relay gets as well. */
  send(message: string): void {
    if (this.hands.readyState === "open" && this.hands.bufferedAmount < PILE) this.hands.send(message);
  }

  close(): void {
    this.closed = true;
    clearTimeout(this.silence);
    document.removeEventListener("click", this.play, true);
    document.removeEventListener("visibilitychange", this.goesOn);
    this.video.removeEventListener("pause", this.goesOn);
    this.pc.close();
    this.video.srcObject = null;
  }

  private async answer(offer: End): Promise<boolean> {
    const { pc } = this;
    await pc.setRemoteDescription({ type: "offer", sdp: offerOf(offer) });
    await pc.setLocalDescription(await pc.createAnswer());
    if (this.closed) return false;
    const end = endOf(pc.localDescription?.sdp ?? "");
    // A browser without this kind of H.264 says no to the picture, and yes to the rest.
    if (!end || pc.getTransceivers()[0]?.currentDirection !== "recvonly") {
      this.fails(true);
      return false;
    }
    this.relay({ t: "answer", try: this.id, ...end });
    return true;
  }

  private message(data: unknown): void {
    this.heard();
    // It goes back from here and not by a timer: those of a tab that is not seen are slow.
    if (typeof data === "string" && /^\{"t":"alive"[,}]/.test(data) && this.hands.readyState === "open") this.hands.send(data);
  }

  private heard(): void {
    clearTimeout(this.silence);
    if (!this.closed) this.silence = setTimeout(() => this.fails(), SILENT);
  }

  private shows({ track, receiver }: RTCTrackEvent): void {
    // This is no film: each picture at once. The second name is the older one, in Chrome and Safari.
    Object.assign(receiver, { jitterBufferTarget: 0, playoutDelayHint: 0 });
    const { video } = this;
    video.srcObject = new MediaStream([track]);
    const seen = () => {
      if (!this.closed) this.on.seen();
    };
    // Firefox has it since version 132. The other one comes with the first picture too, before it is drawn.
    if (typeof video.requestVideoFrameCallback === "function") video.requestVideoFrameCallback(seen);
    else video.addEventListener("loadeddata", seen, { once: true });
    this.play();
    document.addEventListener("visibilitychange", this.goesOn);
    video.addEventListener("pause", this.goesOn);
  }

  /** A phone pauses the video while another app is in front, or a call comes. Nobody else starts it again. */
  private readonly goesOn = () => {
    if (!this.closed && this.video.paused && document.visibilityState === "visible") this.play();
  };

  /** An iPhone that saves power lets no video start by itself, but with a tap. */
  private readonly play = () => {
    this.video.play().catch((e: unknown) => {
      if (this.closed || (e as DOMException).name !== "NotAllowedError") return;
      document.addEventListener("click", this.play, { capture: true, once: true });
    });
  };

  private fails(never = false): void {
    if (!this.closed) this.on.broken(never);
  }
}
