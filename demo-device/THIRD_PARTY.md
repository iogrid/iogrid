# What comes from others

`screen/screen.swift` calls private frameworks of Xcode in the way that the first two projects found out. Parts of it
follow their code, changed and put into one program. Their licences, and those of the program itself, are in `licenses/`.

| Project | Licence | Read at | What |
|---|---|---|---|
| [tapflow](https://github.com/jo-duchan/tapflow), `@tapflowio/ios-agent` | MIT | `0b0f338282f67bf4ca25a21c30a30ac2b7500c8e` | the picture from the framebuffer, the message that turns the phone, the keyboard of glass; the list in `services.go`, and where it goes |
| [baguette](https://github.com/tddworks/baguette) | Apache-2.0 | `5c95922cba8c9d5789da783055986f665c387b90` | a finger as a digitizer event, two fingers as one hand |
| [simslim](https://github.com/MobAI-App/simslim) | MIT, Copyright (c) 2026 Interlap | `e752a728`, through tapflow | the names in `services.go` |

The program `demo-device` contains [github.com/coder/websocket](https://github.com/coder/websocket) (ISC) and the
standard library of Go (BSD-3-Clause).
