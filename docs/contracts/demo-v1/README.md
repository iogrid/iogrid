# iogrid-demo.v1: the messages between a visitor, the relay and a device

A visitor tries an iPhone app in the browser. The app runs in a simulator on a Mac, in a VM that is there for this
one demo. Both ends connect to `demo-gateway` with a WebSocket, and it passes the messages on. Beside that both look for a
[direct way](#the-direct-way) to each other; pictures and fingers move over to it when there is one. Why it is so:
[ADR 0006](../../adr/0006-demo-in-the-browser.md). [`vectors.json`](./vectors.json) has examples of every message and
what the relay does with each. Its own tests, those of the page and those of the program for the device use that file.

| Who | Socket | Shows |
|---|---|---|
| visitor | `/v1/demos/{id}/view` | nothing with the connection. His first message, within 5 s: `{"t":"view","key":"<viewer key>"}` |
| device | `/v1/demos/{id}/device` | `Authorization: Bearer <device key>`. A request with an `Origin` is refused |

The sub-protocol of both is `iogrid-demo.v1`. There is no compression.

## Pictures: binary, device to visitor

| Bytes | What (big endian) |
|---|---|
| 0 | kind: `1` H.264 access unit (Annex B; SPS and PPS in front of each key frame), `2` JPEG |
| 1 | flags: bit 0 = key frame |
| 2 to 3 | free; the relay sets them to 0 |
| 4 to 7 | number of the picture |
| 8 to 15 | time in microseconds |
| 16 | the data, up to 1 MiB |

A picture before `hello`, or of another kind than its `codec` says, is dropped.

## Device to visitor

| Message | |
|---|---|
| `{"t":"hello","width":1206,"height":2622,"scale":3,"codec":"avc1.640032","device":"iPhone 17"}` | first, within 10 s, and again before the first picture whenever size or codec change. `codec` is `avc1.` with six hexadecimal digits, or `jpeg`. The next picture is a key frame. The first `hello` uses the key up: from then on no other device gets in. `"direct":true` in it: this device can be reached directly. The relay keeps that for itself |
| `{"t":"state","state":"launching"}` | `booting`, `installing`, `launching`, `running` or `app_stopped`. After `restart` it is `launching` at once, and the old picture stays until `running` or `app_stopped`. An app that shows up late is `running` after `app_stopped`, by itself |
| `{"t":"keyboard","shown":true}` | the app wants text, or no more |

## Visitor to device

| Message | |
|---|---|
| `{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}` | `down`, `move`, `up`; the place as a part of the picture as it is shown; `id` 0 or 1. When the visitor's connection ends, the relay lifts the fingers that are down |
| `{"t":"text","text":"hello"}` | up to 1000 characters |
| `{"t":"key","key":"enter"}` | `enter`, `delete`, `tab`, `escape`, `arrow-up`, `arrow-down`, `arrow-left`, `arrow-right` |
| `{"t":"button","name":"home"}` | our page does not send it: a visitor gets the app, and nothing else of the phone |
| `{"t":"rotate","to":"landscape"}` | or `portrait` |
| `{"t":"restart"}` | end the app and start it again. What comes before the app is there is done after that, one thing after the other. So our page sends no touch from `restart` until `running` or `app_stopped`: it was meant for the old picture |
| `{"t":"quality","kbps":1500}` | 200 to 6000 |
| `{"t":"codec","want":"jpeg"}` | or `h264`: the browser cannot show the other one. The device answers with a new `hello` and a key frame |
| `{"t":"keyframe"}` | also from the relay itself: a visitor has come, or was too slow. Once a second at most. The answer is a key frame, also when nothing has moved |

`touch`, `text`, `key`, `button`, `rotate` and `restart` can have a number, `"n":17`: see [the direct way](#one-row-of-fingers-over-two-ways).

## From the relay to the visitor

- `{"t":"demo","state":"waiting","app":"Shop","place":2,"builds_before":3,"waited_seconds":12,"start_up_to_seconds":240,"away_seconds":300}`:
  where the demo stands, whenever that changes. `state` is `waiting`, `starting`, `running` or `ended`; `reason`
  at the end. No field says how much time is left, because a demo has no time limit: a page shows no clock. While it waits: `place` is his place among the visitors; `machine` = it is his turn, and he waits
  for a Mac; `builds_before` = how many builds have to end before a Mac is his: the one that it has now included, and of
  several Macs that all have one only the first that ends. When a Mac has his order the state is `starting`. Without that field nobody
  knows. `start_up_to_seconds`, until the first picture: how long a start can take, from the begin on a Mac. All but one of the
  last ten took no longer, and until there are ten it is at least 240. `away_seconds`, only while he waits in the line: so long his page
  may be away, and he does not lose his place; 30 s when it closes the connection itself with 1000 or 1001. Without that field a closed
  page ends nothing: a Mac works for him, and the demo runs until somebody ends it. The same comes from `POST /v1/demos/{id}/state`.
- `{"t":"warning","reason":"idle","seconds":30}`: it ends soon, because nobody has touched it for as long as the maker of the link has
  set. Without such a setting the message never comes. `none`: it does not end any more.
- The same message with `no_credit`: the credit of the one who pays lasts for `seconds` more, at most about 300. With `time_over`: so many
  seconds are left of the minutes that the maker has set for one phone of this link, 60 at first. It comes again when the end moves by more
  than three seconds, and `none` when it is off, because credit has come. No touch and no `stay` changes these two. A page counts down from
  the last one it got. A reason it does not know: it ends soon, for whatever reason.

From the visitor to the relay itself: `{"t":"stay"}`, he is still here and the time without a touch begins again, and
`{"t":"end"}`, the demo is over. The device cannot send any of these four, and never gets one.

## The direct way

WebRTC: ICE with STUN, DTLS, one H.264 track to the visitor and one data channel. The picture begins over the relay and nobody
waits. An older page drops `ways` as each word that it does not know, an older device never hears of it, an older relay never says it:
then everything goes through the relay as before.

| Step | Who | Message, through the relay |
|---|---|---|
| 1 | relay to visitor | `{"t":"ways","direct":true,"stun":["host:3478"]}`: the device can, and nobody has switched it off. `{"t":"ways","direct":false}` later: not any more; the page closes its end at once |
| 2 | visitor | `{"t":"direct","try":1}`, when he sees the first picture. The relay adds `"stun"` for the device. `try` goes up by 1 with each, and is in all that follows; what belongs to another try than the last one counts for nothing |
| 3 | device | `{"t":"offer","try":1,"ufrag":"…","pwd":"…","fingerprint":"0A:…"}`: its end of ICE, and the SHA-256 of a certificate that is new for this try |
| 4 | visitor | `{"t":"answer", …}` with the same fields |
| 3, 4 | both | `{"t":"candidate","try":1,"ip":"203.0.113.7","port":50000}`: where this end may be reached (UDP), as soon as it knows. Up to 8 from each |
| 5 | visitor | `{"t":"way","try":1,"way":"direct"}`: he **sees** a picture that came directly. Only now the device sends none to the relay any more. The relay drops it as long as no picture has gone to him through the relay: his time runs from that one |
| end | either, or the relay | `{"t":"way","try":1,"way":"relay"}`: this try is over, whatever it was at. Both close their end, and a try that is over stays over. The device's next picture to the relay is a key frame |
| | relay to device | `{"t":"gone"}`: the visitor's connection has ended. The device closes its end at once and lifts his fingers. Only to a device whose `hello` said `direct`: an older one gets an `up` for each finger |
| | device | `{"t":"sent","try":1,"pictures":150,"bytes":1250000}`: what went directly since the last one, every 5 s and at the end. For the relay's metrics, and it goes no further |

**No SDP is sent.** All in it but those three fields and the candidates is the same each time, and each side writes the other one's
description itself: `sdp` in the vectors has both, line by line. The device offers. Its end is `actpass`, the browser's `active`.
Codec: H.264 Constrained Baseline, `packetization-mode=1`, payload type 102; parameter sets in front of each key frame. No B-frames, no RTX:
a packet that is asked for again comes as it was. No MID header: a browser that was promised one drops all packets without it.
While both ways get pictures they are the same ones. When the page had asked for `jpeg`, the device goes over to H.264 as soon as the direct way
stands (a new `hello` says so), and back to `jpeg` when the try is over; in between the page keeps its last picture and asks for nothing.

**A candidate is an address of the open internet** with a port from 1024 on. The relay drops all others, and the device looks again: a
visitor must not make the machine knock at what stands in the home around it, nor a device the browser in his. Names (`….local`, which
browsers show instead of inner addresses) are dropped too. A side whose candidates are all dropped can still be reached: the other one
sees where its packets come from.

### The data channel

`hands`, `negotiated` with `id` 0, not ordered, `maxRetransmits` 0, text of up to 4 KiB. The device opens no other and takes no other.

| Who | Message |
|---|---|
| visitor | what he does, with its number, exactly as through the relay. The device reads it as strictly as the relay does |
| device | `{"t":"alive","n":17}` five times a second. The page sends each one back as it is, at once and not by a timer: a hidden tab has slow ones |

**Whoever has heard nothing in the channel for 1.2 s goes back to the relay** (step "end"), without waiting for what ICE says, which takes 5 s
and more. The page keeps the last picture until one from the relay is drawn. So the picture goes on within 2 s.

### One row of fingers over two ways

From the `offer` on, the page gives a number to each thing that the visitor does: 1, 2, 3, and from 1 again in the next try. The device is
ready for them from `direct` on. The page waits for the `offer`, because the relay may have dropped its `direct`. **It sends each
over both ways, with the same number,** as long as the try lasts, and only through the relay after it. The device does each number once, in their
order. One that is ahead of its turn waits for the relay, where all of them come, in their order. A gap in the relay's row is one that the
relay has dropped. So nothing is lost when the direct way dies, nothing is done twice, and the relay still sees with its own eyes whether
somebody is there. `order` in the vectors has examples.

### Limits of the direct way

| | |
|---|---|
| the demo | the same limits as ever, and the relay's: it closes the socket of the device, and the device closes both ways. So does a device that has heard nothing from the relay for 40 s, not even a ping |
| the visitor's socket | when it ends the direct way ends with it (`gone`). The next one begins with `direct`, as a new try |
| from `direct` to the picture | 10 s, then the page sends `way` `relay`. The next try at the earliest 5 s after one that had worked or that ended in a tab that was not seen, else after 60 s |
| tries | 10 in one connection of the visitor; the relay drops more |
| messages in the channel | 120 a second. The device drops more; they come through the relay |
| a broken message in the channel | ends the try |

## Does the visitor's page still get through?

A line of the visitor that breaks without a word (his router has lost the internet, he is in a lift) ends nothing: his picture only stands
still, and what he does waits in his browser and arrives a minute later. So the page says `{"t":"line"}` every 1.5 s while it is seen, and
the relay says `{"t":"line"}` back at once. That is no touch: a demo that nobody uses still ends. It is for the relay alone, and the device can
neither send it nor get it. Once the relay has answered in this connection, a page that has read nothing at all after two of its questions says
that there is no connection, and takes nothing more; after four it connects again. A page that never got an answer waits for none: an older
relay drops the question.

## What the relay does with a message

It reads it, checks it, and writes a new one with the known fields only. So both ends always get exactly the forms above,
whatever the other end sends. A message of an unknown kind is dropped. One that is broken (no JSON, a wrong type, a
missing field) ends the connection.

| Limit | |
|---|---|
| short message, either way | 4 KiB |
| visitor | 120 messages a second; faster ones wait |
| device | 1 MiB for a picture, 2 MiB a second on the average; one that takes nothing for 10 s is lost |
| slow visitor | behind a picture goes a ping. The next picture waits while that has no answer and is a second old, or 256 KiB are behind it. What waits is dropped up to the next key frame. No answer for 15 s: he is gone |
| silence | a ping every 15 s; two of them in a row without an answer within 20 s, and without a whole message in that time, end the connection. So whoever sends is there |
| sockets | 8 of one demo; 400 in one pod; 100 visitors who have not shown a key; 100 devices whose key is not checked yet, one more gets `503` and tries again. No limit counts an address: our entries hide it |

## Close codes

| Code | |
|---|---|
| 1000 | the demo is over. The device ends itself, with exit code 0 |
| 1009 | a message was too large |
| 1012 | connect again: another pod takes over |
| 1013 | too many connections, try again later |
| 4400 | a broken message |
| 4401 | no such demo, or the wrong key |
| 4408 | the first message did not come in time, or many others came in the meantime |
| 4409 | the visitor has the demo open somewhere else |

Before a connection stands, HTTP tells the same: `400` without the sub-protocol, `401` wrong key, `403` wrong `Origin`,
`409` the demo has its device, `410` over, `429` and `503` too many connections. `500`, and `503` with the code `unavailable`:
a fault of ours. Its sentence has a number, and the log of `demo-gateway` the rest.

## Which phone

The app can be one for Android as well: then the device is a phone with Android in a Linux machine ([ADR 0007](../../adr/0007-android-builds-and-demos.md)).
What is written above holds for both. [`vectors-platform.json`](./vectors-platform.json) has the examples for what is different:

- `hello` can have `"platform":"android"` or `"ios"`, behind the other fields. Missing: `ios`. The relay passes on what the device says and adds
  nothing. With another word the connection ends: the page would show the wrong buttons.
- `{"t":"button","name":"back"}` is Android's own Back. The page has a button for it when `hello` says `android`, and only then. When Back leads out of the app,
  the device brings the app to the front again. A device with an iPhone does nothing.
- There is no button for Home and none for the list of all apps: a visitor gets the app, and nothing else of the phone. `home` does nothing in an Android phone.
- `scale` is Android's density (points per inch divided by 160). `device` is what the page shows, for example `Android 14`.
- `{"t":"demo", …}`, the answers of `POST /v1/demos` and `POST /v1/demos/{id}/state`, and the links of a maker have `"platform"` too, so that the page can say it before a phone is there. Missing: `ios`.
- The order has `DEMO_APP=app/app.apk`: one APK, signed or not. The rest of its environment and the command are the same.

A page or a relay from before this section sees a picture and fingers that work, and has no Back.

## What the order gives the program of the device

The source is a `tar.gz` with `demo/`, the program itself, and `app/app.zip`, the result of the maker's build: one `Name.app`
at its top. The command is `bash demo/run.sh`. In the environment: `DEMO_ID`, `DEMO_URL` (the whole address of its socket),
`DEMO_APP` (`app/app.zip`), `DEMO_SECONDS` (how long the order may last at most: 63072000, two years, which stands for "no time limit") and the secret
`DEMO_DEVICE_KEY`. The maker of the app can read the log of the order: no touch, no key and no text of the visitor goes there, and no
address of the direct way.

`DEMO_DIRECT=off` is not from the order: the program on the Mac sets it when the owner does not want that visitors see the address of
his home. Then `hello` has no `direct`, and nobody tries. Without it the direct way is on.
