import { endOf, lineOf, offerOf, placeOf } from "./description";
import type { Candidate, End, ToServer } from "./protocol";

/**
 * Whoever has heard nothing for so long takes the relay: no packet of a picture, and no word. The device says something ten times a second,
 * and an older one, that does not say how often, five times. ICE itself notices it after 5 s and more. A line that was only gone for a
 * moment is no loss: it goes on where it was, and the relay brings the picture meanwhile.
 */
const SILENT = 500;
const SILENT_OLDER = 700;
const LOOK_EVERY = 50;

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
 * the fingers (docs/contracts/demo-v1, "The direct way"). It is made for the offer of one try.
 * When its way breaks it can rest, and go on over another way: the two ends know each other.
 */
export class Line {
  private readonly pc: RTCPeerConnection;
  private readonly hands: RTCDataChannel;
  /** Our end is on its way to the device. Not sooner do places count, on either side. */
  private answered: Promise<boolean>;
  private places = 0;
  private looks?: ReturnType<typeof setInterval>;
  private word = 0;
  private silent = SILENT_OLDER;
  private receiver?: RTCRtpReceiver;
  private stamp?: number;
  private closed = false;
  private rests = false;

  constructor(
    private id: number,
    offer: End,
    stun: string[],
    private readonly video: HTMLVideoElement,
    private readonly relay: (m: ToServer) => void,
    private on: LineEvents,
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
      if (pc.connectionState === "failed" && !this.rests) this.fails();
    };
    pc.ontrack = (e) => this.shows(e);
    pc.onicecandidate = ({ candidate }) => {
      const place = candidate && placeOf(candidate.candidate);
      if (!place || ++this.places > PLACES) return;
      const { id, answered } = this;
      void answered.then((yes) => yes && !this.closed && this.id === id && relay({ t: "candidate", try: id, ...place }));
    };
    this.answered = this.begins(offer);
  }

  /** Its way is gone. Nothing of it counts until it goes on. */
  rest(): void {
    this.rests = true;
    clearInterval(this.looks);
    this.looks = undefined;
  }

  /** The two ends look for another way (an ICE restart). All that is slow is done already: who they are, and the decoder. */
  goOn(id: number, offer: End, on: LineEvents): void {
    [this.id, this.on, this.places, this.rests] = [id, on, 0, false];
    this.answered = this.begins(offer);
    this.waits();
    this.play();
  }

  private begins(offer: End): Promise<boolean> {
    return this.answer(offer).catch(() => {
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
    clearInterval(this.looks);
    this.looks = undefined;
    document.removeEventListener("click", this.play, true);
    document.removeEventListener("visibilitychange", this.goesOn);
    this.video.removeEventListener("pause", this.goesOn);
    this.pc.close();
    this.video.srcObject = null;
  }

  private async answer(offer: End): Promise<boolean> {
    const { pc, id } = this;
    await pc.setRemoteDescription({ type: "offer", sdp: offerOf(offer) });
    await pc.setLocalDescription(await pc.createAnswer());
    if (this.closed || this.id !== id) return false;
    const end = endOf(pc.localDescription?.sdp ?? "");
    // A browser without this kind of H.264 says no to the picture, and yes to the rest.
    if (!end || pc.getTransceivers()[0]?.currentDirection !== "recvonly") {
      this.fails(true);
      return false;
    }
    this.relay({ t: "answer", try: id, ...end });
    return true;
  }

  private message(data: unknown): void {
    this.heard();
    // It goes back from here and not by a timer: those of a tab that is not seen are slow.
    if (typeof data !== "string" || !/^\{"t":"alive"[,}]/.test(data)) return;
    if (data.includes('"every":')) this.silent = SILENT;
    if (this.hands.readyState === "open") this.hands.send(data);
  }

  private heard(): void {
    this.word = Date.now();
    if (this.looks !== undefined || this.closed || this.rests) return;
    this.looks = setInterval(() => {
      const stamp = this.receiver?.getSynchronizationSources?.()[0]?.rtpTimestamp;
      if (stamp !== this.stamp) this.word = Date.now();
      this.stamp = stamp;
      if (Date.now() - this.word >= this.silent) this.fails();
    }, LOOK_EVERY);
  }

  private shows({ track, receiver }: RTCTrackEvent): void {
    this.receiver = receiver;
    // This is no film: each picture at once. The second name is the older one, in Chrome and Safari.
    Object.assign(receiver, { jitterBufferTarget: 0, playoutDelayHint: 0 });
    const { video } = this;
    video.srcObject = new MediaStream([track]);
    this.waits();
    this.play();
    document.addEventListener("visibilitychange", this.goesOn);
    video.addEventListener("pause", this.goesOn);
  }

  /** Until the video shows a picture that came this way. */
  private waits(): void {
    const { video, id } = this;
    const from = performance.now();
    const seen = (_?: unknown, frame?: unknown) => {
      if (this.closed || this.id !== id) return;
      // One of the way before, that a tab which nobody saw has not shown yet.
      if (((frame as Partial<VideoFrameCallbackMetadata> | undefined)?.receiveTime ?? from) < from) video.requestVideoFrameCallback(seen);
      else {
        if (this.hands.readyState === "open") this.heard(); // from here on silence says something
        this.on.seen();
      }
    };
    // Firefox has it since version 132. Without it: the first picture is there before it is drawn, and each one moves the time on.
    if (typeof video.requestVideoFrameCallback === "function") video.requestVideoFrameCallback(seen);
    else video.addEventListener(video.readyState < 2 ? "loadeddata" : "timeupdate", seen, { once: true });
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
