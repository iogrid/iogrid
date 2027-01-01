# iogrid-demo.v1: the messages between a visitor, the relay and a device

A visitor tries an iPhone app in the browser. The app runs in a simulator on a Mac, in a VM that is there for this
one demo. Both ends connect to `demo-gateway` with a WebSocket, and it passes the messages on. Beside that both look for a
[direct way](#the-direct-way) to each other; pictures and fingers move over to it when there is one. Why it is so:
[ADR 0006](../../adr/0006-demo-in-the-browser.md). [`vectors.json`](./vectors.json) has examples of every message and
what the relay does with each. Its own tests, those of the page and those of the program for the device use that file. What only a
program says and hears has [its own](./vectors-still.json).

| Who | Socket | Shows |
|---|---|---|
| visitor | `/v1/demos/{id}/view` | nothing with the connection. His first message, within 5 s: `{"t":"view","key":"<viewer key>"}` |
| device | `/v1/demos/{id}/device` | `Authorization: Bearer <device key>`, and after a break [its own key](#a-line-that-breaks). A request with an `Origin` is refused |

The sub-protocol of both is `iogrid-demo.v1`. There is no compression.

## Pictures: binary, device to visitor

| Bytes | What (big endian) |
|---|---|
| 0 | kind: `1` H.264 access unit (Annex B; SPS and PPS in front of each key frame), `2` JPEG. `3` is no picture of the film: [an answer](#what-is-on-the-glass-now) |
| 1 | flags: bit 0 = key frame |
| 2 to 3 | free; the relay sets them to 0 |
| 4 to 7 | number of the picture |
| 8 to 15 | time in microseconds |
| 16 | the data, up to 1 MiB |

A picture before `hello`, or of another kind than its `codec` says, is dropped.

## Device to visitor

| Message | |
|---|---|
| `{"t":"hello","width":1206,"height":2622,"scale":3,"codec":"avc1.640032","device":"iPhone 17"}` | first, within 10 s, and again before the first picture whenever size or codec change. `codec` is `avc1.` with six hexadecimal digits, or `jpeg`. The next picture is a key frame. The first `hello` uses the key up: from then on no other device gets in. `"direct":true` in it: this device can be reached directly. `"again"` and `"line"`: it [can come back](#a-line-that-breaks). The relay keeps all three for itself |
| `{"t":"state","state":"launching"}` | `booting`, `installing`, `launching`, `running` or `app_stopped`. After `restart` it is `launching` at once, and the old picture stays until `running` or `app_stopped`. An app that shows up late is `running` after `app_stopped`, by itself |
| `{"t":"keyboard","shown":true}` | the app wants text, or no more |
| `{"t":"link","id":3,"is":"opened"}` | what became of the link with this `id`: `opened` (the app has it, or iOS now asks the visitor whether to open it), `not_of_this_app` or `failed`. A device that does not know `link` says nothing, and the page says so after a while |

## Visitor to device

| Message | |
|---|---|
| `{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}` | `down`, `move`, `up`; the place as a part of the picture as it is shown; `id` 0 or 1. When the visitor's connection ends, the relay lifts the fingers that are down |
| `{"t":"text","text":"hello"}` | up to 1000 characters |
| `{"t":"key","key":"enter"}` | `enter`, `delete`, `tab`, `escape`, `arrow-up`, `arrow-down`, `arrow-left`, `arrow-right`. And `clear`, which our page never sends: it empties the field that has the cursor. Only an Android phone does it, and whoever asks looks first whether a field has the cursor. A relay or a device from before drops the word |
| `{"t":"button","name":"home"}` | our page sends it only to [the phone of its owner](#the-phone-of-its-owner): a visitor gets the app, and nothing else of the phone |
| `{"t":"rotate","to":"landscape"}` | or `portrait` |
| `{"t":"restart"}` | end the app and start it again. What comes before the app is there is done after that, one thing after the other. So our page sends no touch from `restart` until `running` or `app_stopped`: it was meant for the old picture. Another `restart` before that word is the same one, not a second |
| `{"t":"link","id":3,"link":"example://connect?to=a&ask=b"}` | [a link](#a-link-of-the-app) for the app, or on [the phone of its owner](#the-phone-of-its-owner) the address of a web page, 1 to 2048 characters of printable ASCII without a space. `id` is a number from 1 that the page gives it |
| `{"t":"quality","kbps":1500}` | 200 to 6000 |
| `{"t":"codec","want":"jpeg"}` | or `h264`: the browser cannot show the other one. The device answers with a new `hello` and a key frame |
| `{"t":"zone","name":"Asia/Muscat"}` | the time zone of the visitor, as his browser names it: [the phone shows his time](#the-time-of-the-visitor) |
| `{"t":"keyframe"}` | also from the relay itself: a visitor has come, or was too slow. Once a second at most. The answer is a key frame, also when nothing has moved |

`touch`, `text`, `key`, `button`, `rotate`, `restart` and `link` can have a number, `"n":17`: see [the direct way](#one-row-of-fingers-over-two-ways).

## The time of the visitor

The page says its time zone with each connection, right behind its key. The relay keeps the last one and gives it to a device as soon as that has said
`hello`: mostly long before the phone starts. It passes on a name of the time zone database by its form alone (letters, digits, `/ _ + -`, 64 characters),
and drops everything else. The device takes a zone only when it knows it, and says nothing to one that it does not know. It is no touch: it keeps no phone
open. It tells roughly where the visitor is, so neither the relay nor the device writes it into a log; the app in the phone sees it, as on every phone.

A page, a relay or a device from before this section does not have it, and the phone shows the time of its machine (UTC), as before.

## A link of the app

For an app that has links of its own, to come back from a sign-in or a payment, or to connect. The device opens a link only when the app
itself has declared its first part (`example:`), and hands it to this app and no other program. It never opens `http`, `https`, `file`,
`content`, `intent`, `javascript`, `data` or one of the phone's own, also when the app has declared it; `http` and `https` only on
[the phone of its owner](#the-phone-of-its-owner). On an iPhone it can happen that iOS asks
whether to open the app: that is for the visitor, nothing presses it for him. An app that does not run is started first.

A link can hold a secret. It stands in no log and no error, neither of the relay nor of the device, and not in the address of the page.

## From the relay to the visitor

- `{"t":"demo","state":"waiting","app":"Shop","place":2,"builds_before":3,"waited_seconds":12,"start_up_to_seconds":240,"away_seconds":300}`:
  where the demo stands, whenever that changes. `state` is `waiting`, `starting`, `running` or `ended`; `reason`
  at the end. No field says how much time is left, because a demo has no time limit: a page shows no clock. While it waits: `place` is his place among the visitors; `machine` = it is his turn, and he waits
  for a Mac; `builds_before` = how many builds have to end before a Mac is his: the one that it has now included, and of
  several Macs that all have one only the first that ends. When a Mac has his order the state is `starting`. Without that field nobody
  knows. `none_can` = no Mac that is connected can run it, so it is no line and nobody knows when it opens; it opens by itself when one is
  back. `could_run`, with it: what kind of computer could, in words for a person ("a Mac with macOS 26 or newer"); without that field none of
  that kind was here in the last 30 days. The order then stays until workloads-svc ends it after 24 hours, and has the whole time of the line
  once such a Mac is there. `tells`: its owner gets a mail when it begins. `start_up_to_seconds`, until the first picture: how long a start can take, from the begin on a Mac. All but one of the
  last ten took no longer, and until there are ten it is at least 240. `away_seconds`, only while he waits in the line, or as the visitor of a link with `none_can`: so long his page
  may be away, and he does not lose his place; 30 s when it closes the connection itself with 1000 or 1001. Without that field a closed
  page ends nothing: a Mac works for him, and the demo runs until somebody ends it. `idle_seconds`: after so long without a touch it ends by itself, and without that
  field it does not. The same comes from `POST /v1/demos/{id}/state`.
- `{"t":"warning","reason":"idle","seconds":30}`: it ends soon, because nobody has touched it for as long as the maker of the link has
  set. Without such a setting the message never comes. `none`: it does not end any more.
- The same message with `no_credit`: the credit of the one who pays lasts for `seconds` more, at most about 300. With `time_over`: so many
  seconds are left of the minutes that the maker has set for one phone of this link, 60 at first. It comes again when the end moves by more
  than three seconds, and `none` when it is off, because credit has come. With `moving`: the owner of the machine needs it, and the phone
  ends there in `seconds`, 70 at first; `none` when he does not need it after all. No touch and no `stay` changes these three. A page counts
  down from the last one it got. A reason it does not know: it ends soon, for whatever reason.

- `{"t":"state","state":"reconnecting"}`: the line between the device and the relay [is broken](#a-line-that-breaks). What the visitor does
  now is dropped, so the page says that and takes nothing. The device's next `state` ends it. No device says this word: it is dropped.
  Whoever sees the picture directly never gets it: nothing has changed for him.
- `{"t":"state","state":"away"}`: the same, and it has taken two minutes. That is no limit, only another word: this may take a while. Whoever
  opens the page then gets it at once.

From the visitor to the relay itself: `{"t":"stay"}`, he is still here and the time without a touch begins again (as it does when the page of a phone that
answers `still`, its owner's, is closed), and `{"t":"end"}`: he wants it to end. It is over with the state `ended`, and that comes when the device or `build-gateway` has heard it. Until then the page
says that it is not over yet, and sends `end` again in each new connection: another pod may have the demo by then. The device cannot send any of these, and never gets one.

## A line that breaks

The phone is in its machine, with everything in it, and nowhere else. So a line that breaks ends no demo: the device connects again. Its
key from the order works once, and what is in the app may read it. So the device makes a second one, only in its memory.

| Step | Who | |
|---|---|---|
| 1 | device | makes 32 random bytes when it starts. Each connection begins with a `hello` that has `"again"`, the SHA-256 (64 small hexadecimal digits) of the text of that key, and `"line"`, the number of this connection: 1, 2, 3. The other `hello`s of a connection have neither |
| 2 | relay | gives the hash to `build-gateway` in the call that spends the first key. That one keeps the first hash that it gets, and no later one |
| 3 | relay to device | `{"t":"kept"}`: `build-gateway` has the hash. From here on the first key is worth nothing, and only now the app may come into the phone. A relay that will say this has the header `Iogrid-Demo-Kept: yes` in its answer to the connection. Without that header the device does not wait |
| 4 | device | after a break: connects with the second key as the Bearer. When it never read `kept`, with the first one, and with the second when that gets `409` |

- **Exactly one connection counts.** One with the second key and a higher `line` takes the place of the one before, which gets 4409. The same number
  or a lower one gets 4409 itself. The first key never takes a place: while a device has been there it gets `409`, or 1012.
- **No time ends the demo.** The relay waits for the device as long as its order stands. That ends when a person ends the demo, when the time without a touch is
  over that the maker of the link has set, when the machine ends, and when nothing was heard of its Mac for 15 minutes.
- While `build-gateway` does not answer, the pod that has the demo lets in, without asking, the second key whose hash it knows
  and the key of the visitor that opened the demo there. When he ends the demo in that time the device hears it from the pod, with 1000, and he reads that it is over when
  the device has said yes to that. While the line of the device is away as well nobody can end the phone, so he does not read it. The pod goes on asking both. Once it is over, and
  `build-gateway` does not know it yet, the device gets `503`, and after that `410`.
- **When nobody could use the phone** is written down with the demo, from the last sign of the device to its next `hello`. Not while a direct way goes on.
- **The device tries for as long as it runs:** at once, then with pauses that grow to 5 s and are never quite the same. `410` and 1000 end it, and so does its
  order. A no for good are `401`, `409` for the second key, and at the end of a connection 1009, 4400, 4401 and 4409. Nothing else is, once it has been
  connected: an entry that has just started says `404`, and 4408 says only that the line was too slow. A first connection that nobody answers at all is
  given up after 20 s. A device that has had no connection for 24 hours ends itself: its order ended long ago, or nobody can reach it any more.
- **Is the line alive?** A router that starts anew ends no connection, it only lets nothing through. So the relay sends `{"t":"clock"}` to a device whose `hello` had
  `again`, right after that and then every 2 s, and the device sends it back, `{"t":"clock"}`, at once. When the relay has heard nothing at all from it for 6 s, the visitor gets
  `reconnecting`, and of what he does through the relay only an `up` still goes to the device. The connection stays: when something comes again, he gets the last `state`. A device that has
  got a `clock` in this connection takes the line for broken when it reads nothing for 10 s. An older relay sends none, and there it waits for 40 s.
- **What comes too late is not done.** When such a line lives again, all that he did in the meantime comes at once, on whatever the phone shows by then: a button that pays, for
  example. So each message to a device with `again` begins with `"at"`, the milliseconds from its connection to the moment in which this came to the relay from the visitor. The clocks need
  not agree: the device takes the message that was fastest in the last 30 to 60 s for one that nothing has held up, and does nothing that needed 2 s more than that. Only an `up` is always done, and
  each number `n` counts, whether it was done or not. What waits for a number that is missing is not done after 2 s either. Without `at`, from an older relay, all of it is done.
- **A device that ends says so,** with 1000. Then the relay does not wait for it. A broken message ends the demo at once too.
- **Fingers.** When the line breaks the device lifts all of them, but for a visitor who has the direct way. With each new connection it lifts all, for him too: the word that he has lifted
  one may be lost on the direct way, and nobody else has told it. The rest of a touch whose `down` was before the break does nothing.
- A device without `again`, or a `build-gateway` that knows nothing of it: the demo ends with the line, as before.

## The direct way

WebRTC: ICE with STUN, DTLS, one H.264 track to the visitor and one data channel. The picture begins over the relay and nobody
waits. An older page drops `ways` as each word that it does not know, an older device never hears of it, an older relay never says it:
then everything goes through the relay as before.

| Step | Who | Message, through the relay |
|---|---|---|
| 1 | relay to visitor | `{"t":"ways","direct":true,"stun":["host:3478"]}`: the device can, and nobody has switched it off. `{"t":"ways","direct":false}` later: not any more; the page closes its end at once |
| 2 | visitor | `{"t":"direct","try":1}`, when he sees the first picture. The relay adds `"stun"` for the device. `try` goes up by 1 with each, and is in all that follows; what belongs to another try than the last one counts for nothing. With `"goes_on":1` he asks for the connection that try 1 has made ([over another network](#over-another-network)) |
| 3 | device | `{"t":"offer","try":1,"ufrag":"…","pwd":"…","fingerprint":"0A:…"}`: its end of ICE, and the SHA-256 of a certificate that is new for this try. With `"goes_on":1` it is the certificate and the connection of try 1, and only `ufrag` and `pwd` are new. Without: a new connection, also when he had asked for the old one |
| 4 | visitor | `{"t":"answer", …}` with the same fields |
| 3, 4 | both | `{"t":"candidate","try":1,"ip":"203.0.113.7","port":50000}`: where this end may be reached (UDP), as soon as it knows. Up to 8 from each |
| 5 | visitor | `{"t":"way","try":1,"way":"direct"}`: he **sees** a picture that came directly. Only now the device sends none to the relay any more. The relay drops it as long as no picture has gone to him through the relay: his time runs from that one |
| end | either, or the relay | `{"t":"way","try":1,"way":"relay"}`: this try is over, whatever it was at, and it stays over. A connection that had stood is kept for a while, any other one is closed. The device's next picture to the relay is a key frame |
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
sees where its packets come from. So with IPv6 a visitor who is in the home of the machine finds it: the machine knocks at nobody in its own networks, but
it answers whoever knocks from there with the password of this try.

### Over another network

A visitor who leaves his Wi-Fi has the same browser with another address. When a direct way that had stood goes silent, both ends send no picture and take no touch
over it any more, and keep the connection: the device for 30 s, the page for 28 s. The page's next `direct` names the try that has made it, in `goes_on`, and
the `offer` says so too when the device still has it. Then only ICE begins anew (RFC 8445, 9: new `ufrag` and `pwd`, new candidates); certificate, keys, decoder and channel stay.
The relay carries the pictures meanwhile, and the fingers count from 1 as in each try. The word `gone` does not end the kept connection.

### The data channel

`hands`, `negotiated` with `id` 0, not ordered, `maxRetransmits` 0, text of up to 4 KiB. The device opens no other and takes no other.

| Who | Message |
|---|---|
| visitor | what he does, with its number, exactly as through the relay. The device reads it as strictly as the relay does. In a connection that goes on each has its `"try"` as well: one of the try before may still be on its way |
| device | `{"t":"alive","n":17,"every":100}` ten times a second. The page sends each one back as it is, at once and not by a timer: a hidden tab has slow ones |

**Whoever has heard nothing for 0.5 s goes back to the relay** (step "end"), without waiting for what ICE says, which takes 5 s
and more. For the page a packet of a picture is a word too, and for the device what the browser says about its packets. An `alive` without `every` is of an older
device, which says it five times a second: there the page waits for 0.7 s. The page keeps the last picture until one from the relay is drawn.

### The rate

The device numbers all packets of the connection, and the browser says about ten times a second when each of them came
(`transport-cc`). From that the device finds out what the line carries; nobody tells it. ADR 0006, section 14.

### One row of fingers over two ways

From the `offer` on, the page gives a number to each thing that the visitor does: 1, 2, 3, and from 1 again in the next try. The device is
ready for them from `direct` on. The page waits for the `offer`, because the relay may have dropped its `direct`. **It sends each
over both ways, with the same number,** as long as the try lasts, and only through the relay after it. The device does each number once, in their
order. One that is ahead of its turn waits for the relay, where all of them come, in their order. A gap in the relay's row is one that the
relay has dropped. So nothing is lost when the direct way dies, nothing is done twice, and the relay still sees with its own eyes whether
somebody is there. `order` in the vectors has examples. What has waited for 2 s is not done any more.

### Limits of the direct way

| | |
|---|---|
| the demo | the same limits as ever, and the relay's: it closes the socket of the device, and the device closes both ways. So does a device that has heard nothing from the relay for 40 s, not even a ping |
| the device's line to the relay | when it breaks, whoever sees the picture directly goes on for up to 40 s, and longer when the line is back by then. In that time nobody brings what the channel has lost: after 0.2 to 0.4 s the device goes on without it. With its next connection his fingers go up. When the way ends meanwhile, the device says `way` `relay` with it. A try that is not that far is over |
| the visitor's socket | when it ends the direct way ends with it (`gone`). The next one begins with `direct`, as a new try |
| from `direct` to the picture | 10 s, then the page sends `way` `relay`. The next try follows at once when the one before had worked for 10 s, after 5 s when it had worked for less or ended in a tab that was not seen, else after 60 s |
| tries | 10 in one connection of the visitor; the relay drops more |
| messages in the channel | 120 a second. The device drops more; they come through the relay |
| a broken message in the channel | ends the try |

## Does the visitor's page still get through?

A line of the visitor that breaks without a word (he has left his Wi-Fi, his router has lost the internet) ends nothing: his picture only stands
still, and what he does waits in his browser and arrives a minute later. So the page says `{"t":"line"}` when it has read nothing for 0.3 s, and every 5 s while it is seen, and
the relay says `{"t":"line","paces":true}` back at once. That is no touch: a demo that nobody uses still ends. It is for the relay alone, and the device can
neither send it nor get it.

- **No word for longer than an answer usually takes, 0.4 s at the least:** the page opens a second connection beside the first one. Whichever speaks first goes on. The second one says its `view`
  only when it is open and the first one is still silent, so a line that was only slow loses nothing.
  Before a connection has brought a picture or a second answer the page waits four times as long: the first picture is a whole one, and all answers wait behind it.
  As long as something that he has typed or pressed is out there without an answer to a question behind it, the page opens no second one: nobody would see that a letter is missing.
- A page that the browser had stopped (a phone does that behind another app) begins to count anew: what has come meanwhile is not read yet.
- After 3 s without a word it says that there is no connection, and takes nothing more; after 6 s it begins anew.
- A page that never got an answer waits for none: an older relay drops the question.
- `paces` says that this relay finds out by itself what the visitor's line carries ([below](#what-the-relay-does-with-a-message)). Then the page sends `quality` only for its own decoder. An older
  relay leaves the word out, and the page goes on to ask for less when pictures are missing. An older page does not know the word and does the same: the smaller one of the two counts.

## What the relay does with a message

It reads it, checks it, and writes a new one with the known fields only. So both ends always get exactly the forms above,
whatever the other end sends. A message of an unknown kind is dropped. One that is broken (no JSON, a wrong type, a
missing field) ends the connection.

| Limit | |
|---|---|
| short message, either way | 4 KiB |
| visitor | 120 messages a second; faster ones wait |
| device | 1 MiB for a picture, 2 MiB a second on the average; one that takes nothing for 10 s is lost |
| slow visitor | behind each picture goes a ping, and its answer says how long that one had to wait for those before it, and how many bytes came through. When the picture before the last one is 120 ms later than the line explains, or 256 KiB are on the way, the next one waits; what waits longer than half a second is dropped up to the next key frame. Behind a key frame it may wait twice as long as that one needs, 3 s at the most: on a narrow line each key frame would else be the reason for the next. And the relay sends the device a `quality` of its own, within a tenth of a second, so that the pictures get smaller before they wait: down to what came through, and up again when nothing waits. It is never more than the page has asked for. No answer for 15 s: he is gone |
| silence | a ping every 15 s; two of them in a row without an answer within 20 s, and without a whole message in that time, end the connection. So whoever sends is there. A device that can come back gets one every 5 s, and three without an answer within 5 s end its connection: that costs it nothing. Its visitor knows it after 6 s ([is the line alive?](#a-line-that-breaks)) |
| sockets | 8 of one demo; 400 in one pod; 100 visitors who have not shown a key; 100 devices whose key is not checked yet, one more gets `503` and tries again. No limit counts an address: our entries hide it |

## Close codes

| Code | |
|---|---|
| 1000 | the demo is over. The device ends itself, with exit code 0. From the device: it ends, and does not come back |
| 1009 | a message was too large |
| 1012 | connect again: another pod takes over. Both ends get it |
| 1013 | too many connections, try again later |
| 4400 | a broken message |
| 4401 | no such demo, or the wrong key |
| 4408 | the first message did not come in time, or many others came in the meantime. A device that has shown its second key gets 1012 for that: a slow line ends no phone |
| 4409 | the visitor has the demo open somewhere else; a newer connection of the device is there |

Before a connection stands, HTTP tells the same: `400` without the sub-protocol, `401` wrong key, `403` wrong `Origin`,
`409` the demo has its device and this is its first key, `410` over, `429` and `503` too many connections. `500`, and `503` with the code `unavailable`:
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

## The phone of its owner

A visitor is a stranger and gets one app. Whoever opens his own phone gets all of it: the home screen with his apps, the settings, the browser,
the photos. **Only the order says which of the two it is** (`DEMO_HOME`, below). No message of a page, a visitor or the relay can make a phone whole that is
locked to its app.

- `hello` has `"buttons":["home"]` (iPhone) or `["back","home"]` (Android), behind `platform`: the page shows these, and no others. A locked phone does not
  have the field. The relay passes on the names that it knows and leaves out the others; a field that is no list of words ends the connection.
- `{"t":"button","name":"home"}` leads to the home screen, `back` is Android's Back. On the glass a finger from the lower edge does the same as
  on a real iPhone, and one from the upper edge brings iOS's messages or switches. So the page gives the edges of the picture to the phone.
- `hello` has `"browser":true`, behind `buttons`: this phone opens the address of a web page (`http://…`, `https://…`) that comes as a `link`, in its browser or in
  whatever the phone opens such an address with. The page sends one only to a phone that says so. Without the word, also from a device or a relay from before,
  it goes on refusing them.
- `state` is `running` when the home screen is there with all apps. No app opens by itself, and `app_stopped` never comes: when an app ends, the home screen
  is there. `restart` is about one app, so nothing happens, and the answer is `running`.
- When its owner has set a screen lock (Android), the phone opens at that lock, and `state` is `running` there, too: he sees it and can touch it. Nothing of
  his begins before he has unlocked it, so a link gets `failed` until then.

A page or a relay that does not know `buttons` has no Home button; the finger from the lower edge works.

## What is on the glass now

For a program that uses the phone of its owner ([ADR 0013](../../adr/0013-an-agent-uses-a-phone.md)). It does not watch the film, it asks. Our page sends none of
this. [`vectors-still.json`](./vectors-still.json) has examples.

- `hello` has `"still":["picture","texts"]`, behind `browser`: the phone answers these questions. An iPhone has `["picture"]`. A phone that is
  locked to its app never has the field, and answers neither of the two messages below. The relay leaves out words that it does not know.
- **`{"t":"still","id":7,"of":["picture","texts"]}`**, visitor to device: what is on the glass, once it is quiet? `id` is a number from 1 that the asker gives it. `of` can
  be empty or missing: then the answer says only that it is quiet. The device answers when the picture has not changed for 0.4 s, and after 2.5 s all the same. It takes the question in
  its turn with the fingers and the keys: what was sent before it has been done.
- **`{"t":"start","id":8,"app":"org.example.shop"}`**, visitor to device: open this app, by its package or its bundle identifier (a letter, then letters, digits, `. _ -`, up to 200).
  The answer is `{"t":"start","id":8,"is":"opened"}`, `not_there` or `failed`.
- Both count as a touch: the time without one begins again. While the relay does not reach the device they are dropped, like a touch.

The answer to `still` is binary, device to visitor, and comes always over the relay. One connection may get the end of an answer to a question of the one before, so the asker
looks at the number.

| Bytes | What (big endian) |
|---|---|
| 0 | `3` |
| 1 to 3 | free; the relay sets them to 0 |
| 4 to 7 | the `id` of the question |
| 8 to 15 | time in microseconds, on the clock of the film |
| 16 to 19 | length of the JSON that follows |
| 20 | the JSON, and behind it the picture. All of it together up to 1 MiB |

```json
{"quiet": true, "picture": "jpeg", "width": 562, "height": 1000,
 "texts": [{"text": "Sign in", "kind": "button", "x": 0.5, "y": 0.3, "w": 0.9, "h": 0.06, "press": true}],
 "cursor": true, "keyboard": {"x": 0.5, "y": 0.72, "w": 1, "h": 0.41}, "app": "org.example.shop"}
```

| Field | |
|---|---|
| `quiet` | `false`: it was still moving after 2.5 s |
| `picture`, `width`, `height` | only with a picture: upright as somebody sees it, at most 1000 points on its longer side |
| `texts` | only when they were asked for, and `[]` when there are none. Of each: `text`, up to 300 characters, with `\n` at the end of each line, and in a field with each space that is there; `kind`: `text`, `button`, `field`, `checkbox`, `switch`, `choice` or `image`; the middle `x`, `y` and the size `w`, `h`, as parts of the picture, of what can be seen of it: what lies wholly below the keyboard or another window is not in the list. When they are so: `press` it can be pressed, `covered` it could be pressed if nothing else of the app lay over its middle, `focus` it has the cursor, `selected` the part of its text that is selected, `on` true or false for what can be on, `disabled`, `secret` a field for a password, **whose content is never there** (an app that shows it in clear and gives the field another keyboard for that says no more that it is one: then it is a text), `hint` what an empty field asks for, `name` the app's own name of a thing without any text |
| `cut` | `true`: there are more texts than these 400 |
| `cursor` | only with `texts`: whether something takes what is typed now. `true`: a field has the cursor, or the keyboard is open. `false`: **Android itself throws away a part of what is typed**, a space at the beginning and what comes while an app opens its search, so nobody should type. Not there: a device from before |
| `keyboard` | only with `texts`, and only while the one of glass is open: where it is. Its keys are not in the list |
| `app` | only with `texts`: the package name of the app in front, as `start` takes it |
| `failed` | what was asked for and could not be had: `picture`, `texts` |

A text is what the app shows, so whatever a stranger has written there. The device takes out what cannot be seen, and the asker must not take any of it for a word of ours.

## What the order gives the program of the device

The source is a `tar.gz` with `demo/`, the program itself, and `app/app.zip`, the result of the maker's build: one `Name.app`
at its top. It has two gzip members, `demo/` packed and the apps as they are: they are packed already. The command is `bash demo/run.sh`. In the environment: `DEMO_ID`, `DEMO_URL` (the whole address of its socket),
`DEMO_APP` (`app/app.zip`), `DEMO_SECONDS` (how long the order may last at most: 63072000, two years, which stands for "no time limit") and the secret
`DEMO_DEVICE_KEY`. The maker of the app can read the log of the order: no touch, no key and no text of the visitor goes there, and no
address of the direct way.

**A phone has a size:** `DEMO_SIZE` is `small`, `normal`, `large` or `tablet`, the same four words for both kinds, and [`sizes.json`](sizes.json) has what is behind each: the width, the
height and the density of an Android phone, and the points that an app sees on an iPhone, where a tablet is an iPad.
The program of the device alone turns the word into a form. Without the word, or with one that it does not know, a phone has the form that every one of its kind had before
there were sizes: an Android phone is small and an iPhone normal. It starts all the same: `hello` says the form that it really has, and the page tells its owner in one sentence
when that is not the size that they have chosen. An iPhone that is locked to its app, as behind a link, has one form, and its order no such word.

**The phone of its owner** has two more words, always both: `DEMO_HOME=1`, and `DEMO_APPS`, a file beside the apps with all that the phone shall have, the oldest first:
`[{"file":"app/1.apk","id":"org.example.shop","name":"Shop"}]`, at most 20 of them. `DEMO_APP` is the file of the first one. The list may be empty, `[]`: the phone has its home
screen, its browser, its settings and what else the system brings, and no app of its owner. Then there is no file with the name in `DEMO_APP`, and only its ending counts:
`app/1.apk` is an Android phone, `app/1.zip` an iPhone. Only one of the two words, another value, or a list that is not so: a fault of the order, and no phone starts. An app
whose file has another identifier than its `id`, or that the phone refuses, is left out and the phone starts without it. With the data of a phone that stays
([phones-v1](../phones-v1/README.md)) the list is also what goes: an app that was in the list of the opening before and is in this one no more is removed, with its data, the
last one too. An app that its owner has installed himself on the phone stays.

`DEMO_DIRECT=off` is not from the order: the program on the Mac sets it when the owner does not want that visitors see the address of
his home. Then `hello` has no `direct`, and nobody tries. Without it the direct way is on.
