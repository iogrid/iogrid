import type { Candidate, End } from "./protocol";

/**
 * The description of the device's end (docs/contracts/demo-v1, "The direct way"). It is never
 * sent: all in it but the End is the same each time, and is written here.
 */
export function offerOf({ ufrag, pwd, fingerprint }: End): string {
  const end = [
    "c=IN IP4 0.0.0.0",
    `a=ice-ufrag:${ufrag}`,
    `a=ice-pwd:${pwd}`,
    "a=ice-options:trickle",
    `a=fingerprint:sha-256 ${fingerprint}`,
    "a=setup:actpass",
  ];
  const lines = [
    "v=0",
    "o=- 1 1 IN IP4 127.0.0.1",
    "s=-",
    "t=0 0",
    "a=group:BUNDLE 0 1",
    "m=video 9 UDP/TLS/RTP/SAVPF 102",
    ...end,
    "a=mid:0",
    "a=extmap:1 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01",
    "a=extmap:2 http://www.webrtc.org/experiments/rtp-hdrext/playout-delay",
    "a=sendonly",
    "a=msid:demo screen",
    "a=rtcp-mux",
    "a=rtcp-rsize",
    "a=rtpmap:102 H264/90000",
    "a=rtcp-fb:102 transport-cc",
    "a=rtcp-fb:102 nack",
    "a=rtcp-fb:102 nack pli",
    "a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
    "m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
    ...end,
    "a=mid:1",
    "a=sctp-port:5000",
    "a=max-message-size:4096",
  ];
  return lines.map((l) => `${l}\r\n`).join("");
}

/** What the device has to know of the browser's description. Nothing if the browser left out a part. */
export function endOf(sdp: string): End | undefined {
  const field = (name: string) => new RegExp(`^a=${name}(\\S+)`, "im").exec(sdp)?.[1];
  const [ufrag, pwd, fingerprint] = [field("ice-ufrag:"), field("ice-pwd:"), field("fingerprint:sha-256 ")];
  return ufrag && pwd && fingerprint ? { ufrag, pwd, fingerprint: fingerprint.toUpperCase() } : undefined;
}

/** A candidate of the device as the browser wants it. All are of one kind: an address that a server outside has seen. */
export const lineOf = ({ ip, port }: Pick<Candidate, "ip" | "port">) =>
  `candidate:1 1 udp 1677729535 ${ip} ${port} typ srflx raddr 0.0.0.0 rport 0`;

/**
 * Where a candidate of the browser is. Nothing for one by TCP, and for a name that ends with
 * ".local": browsers show it instead of an address inside of a home, and it leads nowhere outside.
 */
export function placeOf(line: string): Pick<Candidate, "ip" | "port"> | undefined {
  const [, , protocol, , ip, port] = line.split(" ");
  if (!ip || !port || protocol?.toLowerCase() !== "udp" || ip.endsWith(".local")) return undefined;
  return { ip, port: Number(port) };
}
