# iogrid-demo.v1: the messages between a visitor, the relay and a device

A visitor tries an iPhone app in the browser. The app runs in a simulator on a Mac, in a VM that is there for this
one demo. Both ends connect to `demo-gateway` with a WebSocket, and it passes the messages on. Why it is so:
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
| `{"t":"hello","width":1206,"height":2622,"scale":3,"codec":"avc1.640032","device":"iPhone 17"}` | first, within 10 s, and again before the first picture whenever size or codec change. `codec` is `avc1.` with six hexadecimal digits, or `jpeg`. The next picture is a key frame. The first `hello` uses the key up: from then on no other device gets in |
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

## From the relay to the visitor

- `{"t":"demo","state":"waiting","app":"Shop","place":2,"builds_before":3,"waited_seconds":12,"start_up_to_seconds":240,"away_seconds":300}`:
  where the demo stands, whenever that changes. `state` is `waiting`, `starting`, `running` or `ended`; `left_seconds` while it
  runs; `reason` at the end. While it waits: `place` is his place among the visitors; `machine` = it is his turn, and he waits
  for a Mac; `builds_before` = how many builds have to end before a Mac is his: the one that it has now included, and of
  several Macs that all have one only the first that ends. When a Mac has his order the state is `starting`. Without that field nobody
  knows. `start_up_to_seconds`, until the first picture: how long a start can take, from the begin on a Mac. All but one of the
  last ten took no longer, and until there are ten it is at least 240. `away_seconds`: so long his page may be away, and he does not
  lose his place or his demo; 30 s when it closes the connection itself with 1000 or 1001. The same comes from `POST /v1/demos/{id}/state`.
- `{"t":"warning","reason":"idle","seconds":30}`: it ends soon, by `idle` or `time_over`. `none`: it does not any more.

From the visitor to the relay itself: `{"t":"stay"}`, he is still here and the time without a touch begins again, and
`{"t":"end"}`, the demo is over. The device cannot send any of these four, and never gets one.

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
`DEMO_APP` (`app/app.zip`), `DEMO_SECONDS` (how long a demo can last from the begin of the order) and the secret
`DEMO_DEVICE_KEY`. The maker of the app can read the log of the order: no touch, no key and no text of the visitor goes there.
