# What comes from others

`screen/screen.swift` and `letters/letters.swift` call private frameworks in the way that the first two projects found out. Parts
of them follow their code, changed. Their licences, and those of the program itself, are in `licenses/`.

| Project | Licence | Read at | What |
|---|---|---|---|
| [tapflow](https://github.com/jo-duchan/tapflow), `@tapflowio/ios-agent` | MIT | `0b0f338282f67bf4ca25a21c30a30ac2b7500c8e` | the picture from the framebuffer, the message that turns the phone, the cable of the keyboard, the service for input events inside the phone; the file in which `services.go` switches a service off; the line of iOS's log that `edge.go` reads |
| [baguette](https://github.com/tddworks/baguette) | Apache-2.0 | `5c95922cba8c9d5789da783055986f665c387b90` | a finger as a digitizer event, two fingers as one hand |

From the description of the touch message in [idb](https://github.com/facebook/idb) (MIT, `PrivateHeaders/SimulatorApp/Indigo.h`, read
at `fae388fecb1eeae00f7a44c75d56b431fcb343b5`) we know where the bits of an edge stand in it and what they are. No code of it is here.

The program `demo-device` contains [github.com/coder/websocket](https://github.com/coder/websocket) (ISC); for the direct way
[Pion](https://github.com/pion): webrtc, ice, dtls, srtp, sctp, sdp, stun, turn, rtp, rtcp, interceptor, datachannel, mdns, transport,
logging and randutil (MIT), with [google/uuid](https://github.com/google/uuid) and [wlynxg/anet](https://github.com/wlynxg/anet)
(both BSD-3-Clause); and the standard library of Go with `golang.org/x/crypto`, `net`, `sys` and `time` (BSD-3-Clause).
The versions are in `go.mod`.

For a phone with Android there is more. The programs `demo-device` and `iogrid-phone` for Linux contain
[github.com/ebitengine/purego](https://github.com/ebitengine/purego) (Apache-2.0). With it they open
[OpenH264](https://github.com/cisco/openh264) (BSD-2-Clause) as Debian 13 builds it, `libopenh264.so.8`: a file beside the programs, unchanged,
known by its checksum (`internal/h264/fetch.sh`). It is not the binary for which Cisco pays the licence of the patents on H.264.

The names of the hidden calls in `android/src/org/iogrid/phone/Phone.java`, and what each one takes, are from the sources of Android 14
([frameworks/base](https://android.googlesource.com/platform/frameworks/base/), `android-14.0.0_r29`, Apache-2.0). No code of it is here.
Android itself is not here either: each machine fetches its image (ADR 0007).
