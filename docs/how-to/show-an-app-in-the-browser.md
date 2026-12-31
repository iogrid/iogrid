# Show an app in the browser

You have built an app for the iOS simulator with ioGrid. Make a link to it: whoever has the
link can use the app in a browser, without an iPhone and without an account. The app runs on a
simulated iPhone on one of our Macs, in a virtual machine that is deleted afterwards. How it
works and why: [ADR 0006](../adr/0006-demo-in-the-browser.md).

An app for Android runs on an Android phone there. This page holds for it too, but for step 1 and
[what is different](./build-an-android-app.md#show-it-in-the-browser).

An answer `503 switched_off` means that demos are switched off for the moment. The website has no button for a link: there is no page of a build yet (#868).

## A phone of your own, without a link

For yourself you need neither a build nor an API key. Sign in on the website, open **My phones**, and press **New phone**. Choose a file
from your device: an Android app (`.apk`, for `arm64-v8a`), or, where iPhones are open for your workspace, an iPhone app for the simulator (a `.zip` that
holds `Name.app`). An app that one of your builds has made is there to choose too. It may have 250 MB, all of yours together
1000 MB, and a file that does not fit is refused with a sentence that says why.

**Open** shows it in a window of its own, on a mobile on the whole screen. It costs 0.5 GRID a minute for the first 20 minutes of its day, then 0.01 GRID
a minute. Each minute that has begun counts, from the moment your phone is there until you press **Pause**, also when you close the page. Its day
begins with the first minute that you pay for it, and lasts 24 hours. The card says what you have and for how long it lasts. With nothing left
the phone is paused by itself, and the button leads to the page where you buy tokens. What is saved in the phone costs 0.1 GRID a day for each started
GB, open or paused. Without tokens for that nothing is deleted: it stays for at least 30 days. The phone stays until you delete it; after that you can
bring it back for 7 days.

**What you do in the phone is kept.** It is saved when you pause it, and every 5 minutes while you use it. The next time it opens,
perhaps on another Mac, your apps are there with your sign-ins, your settings and your files. The apps that were open are closed: the phone starts anew, at its Home
screen, and what an app has not saved itself is gone. The card says when it was saved last. When a Mac stops without a
word, you lose what you did since then, and read that too. Of an iPhone the data of your app is kept, but no photos, nothing from Safari and not what
the app was allowed. For each phone we also keep the version before: when a phone does not start with the last one, its page offers you that one. We store it
all encrypted. The Mac belongs to a member of ioGrid and we have checked it, but while your phone is open its owner could look into it: use no real
passwords there. A phone that you made as a temporary one keeps nothing.

Where we do not keep the data of phones, the page says so, and the app starts fresh each time. The rest of this page is about links for others.

**For an AI agent or a test of yours** there is the same phone by commands: [Let an agent test your app on a phone](./test-with-an-agent.md).

## Make the link

1. Build for the simulator, with the app as a result. Say nothing about the signature: Xcode signs the app locally, and
   without that its keychain does not work ([why](./submit-ios-build.md)):

   ```bash
   iogrid build --result 'build/**/*-iphonesimulator/*.app' \
     --command 'xcodebuild -scheme App -sdk iphonesimulator -derivedDataPath build ARCHS=arm64 build'
   ```

   An app for a real iPhone (`-sdk iphoneos`, an `.ipa`) does not run there. All demos run on the iPhone of the Xcode
   version that a build gets when it [names none](./submit-ios-build.md), also when you built with another one: the app must
   not need a newer iOS.

2. Ask for a link, with the id of the build and the API key that you have from us (one that you have made for builds orders builds only):

   ```bash
   curl -sS -X POST -H "Authorization: Bearer $IOGRID_API_KEY" \
     "https://build.iogrid.org/v1/builds/$BUILD_ID/demo-links"
   ```

   ```json
   {"id": "5c0e…", "url": "https://iogrid.org/demo#wq3…", "build_id": "f7a3…", "artifact": "App.app.zip",
    "app": "App", "created_at": "…",
    "note": "The phone says that it is at a made-up place. But every server that the app calls …"}
   ```

   When the build has more than one app for the simulator, name one:
   `--data '{"artifact": "App.app.zip"}'`.

   A link has no last day and no number of starts, and a phone runs until you end it. When you want a limit, set it here, in
   the same object; each one is for this link only:

   | Field | |
   |---|---|
   | `idle_seconds` | ends a phone that nobody has touched for so long, 60 to 604800. The visitor is warned 30 seconds before |
   | `max_minutes` | ends each phone of this link after so many minutes, 1 to 527040, whatever the visitor does. So it is what one start can cost you at most. He is warned a minute before |
   | `starts` | how often the link can be started, 1 to 1000000 |
   | `expires_at` | its last day, such as `"2027-03-31T00:00:00Z"` |

   You can also do that later, for a link that you have given away. This ends a phone that somebody has forgotten:

   ```sh
   curl -sS -X PUT -H "Authorization: Bearer $IOGRID_API_KEY" --data '{"idle_seconds": 900}' \
     "https://build.iogrid.org/v1/builds/$BUILD_ID/demo-links/$LINK_ID"
   ```

   A phone of this link that runs now takes it over within ten seconds, and counts from then on.

3. **Know what your app gives away.** The phone says that it is at a made-up place. But every server that your app calls sees
   the address of the line at which the Mac stands, and so its region. When your app shows that, or something that depends on
   it, such as prices of a country, your visitor sees it too. And his browser learns that address when it is
   [connected straight to the Mac](#the-direct-way).

4. Give the whole `url` to whom you want. **It is shown once.** The part after `#` is the key: who has it can use the
   app, at your cost. We keep only a hash of it, so a lost link is replaced by a new one.

| Request | What it does |
|---|---|
| `POST /v1/builds/{id}/demo-links` | makes a link: `201` with the fields above |
| `GET /v1/builds/{id}/demo-links` | the links of a build with the limits that you have set, without their `url`. `ended_why: "app_does_not_start"`: see below |
| `PUT /v1/builds/{id}/demo-links/{link}` | gives a link other limits, all of them at once: what you leave out has none any more. `200` with the link; `404` when it is over |
| `DELETE /v1/builds/{id}/demo-links/{link}` | ends a link at once, and the demo that runs with it: `204` |
| `GET /v1/demos` | the phones of your links that run now, whoever has started them: `{"demos": [{"id", "link_id", "build_id", "app", "platform", "state", "created_at", "picture_at"}]}` |
| `DELETE /v1/demos/{id}` | ends one of them: `204`, also when it has ended already |

| Answer | Why |
|---|---|
| `404 not_found` | the build is not one of yours |
| `400 wrong_limit` | a limit of yours is outside of the numbers above, or the last day is over |
| `409 build_not_ready` | it has not succeeded |
| `409 too_many_links` | it has five links that work; end one |
| `429 one_at_a_time` | another link of yours is being made; try again when it is there |
| `410 app_gone` | its results are deleted already (3 days after the end) |
| `422 no_app` | no result is an app for the simulator, or there is more than one |
| `422 app_too_large` | the app has more than 250 MB, packed |

**When your app does not start,** three times in a row and on a Mac, its link ends by itself, because each try takes a Mac for
minutes. The list of the links says so, and the next visitor reads that he should tell you. Each start is one of your builds,
and `iogrid build --attach BUILD_ID` shows its log. Two reasons are common: the app is not built for `arm64`, or it needs a
newer iOS than that of the default Xcode. Your app is kept for another week: when it was not the app, just make
a new link.

## What your visitor sees

A page that tells what happens. Nothing starts before he presses **Open**. Then he waits for a
Mac, and reads how many visitors and builds are before him: while we have one Mac, builds go
first. In the line he also reads for how long he has waited, and how long the start can take: up
to 4 minutes today, and less by itself when the last starts were faster. Nobody knows how long the
line takes, so there is no time for it. As soon as a Mac works for him, a bar fills: it names the
steps (fresh machine, phone starts, app installs, app opens) and says about how long the rest takes.
Then he taps and swipes with
the mouse or a finger, types, turns the phone, and starts the app again. The page
works with a keyboard alone: after **Tap with keys** in the menu the arrow keys move a point over the
picture, Enter taps there, and Shift with an arrow swipes. What is *inside* the picture cannot
be read by a screen reader: it is a film of your app, so describe the app to a visitor who does
not see.

Whatever he can do besides are signs with one or two words: **Back** (Android), **Turn**, **Paste**, **Open link**, **Full
screen** where his browser has that, **Restart app**, and **End the demo**. On a computer they stand above the phone; on a mobile
they lie in **the menu**, behind one half-transparent dot at the edge, which he can move, with **Keyboard** for his own one. A
sentence about each is its tooltip, and is read by a screen reader. **More** has what few need, and which way the picture takes.

### On a computer

The phone has a window of its own, as high as his screen, with nothing in it but the phone and a slim bar above it. The picture
lies in a drawn body, one for an iPhone and one for an Android phone. When the phone is turned, by him or by your app, the window
turns with it; an app that stays upright on an Android phone leaves all as it is, and he reads that. He can make it smaller,
and the whole phone stays in it. The page that opened it says where the phone is, brings it to the front, and can end the demo
too. Where his browser opens no window of its own, the phone stands in the page, as high as that.

### On a phone

There the app has the whole screen, from the first tap on. He sees **Open** and one line about his internet address, then the
bar, then your app and nothing else: no website around it, no page that scrolls. His fingers belong to the app, two of them too.

- **Back on an Android phone:** his own back gesture goes to your app. While Chrome has hidden its bars, his first one may only bring
  them back, and the next one goes to the app.
- **The keyboard** is the one of the simulated phone. It comes with a tap on a field, as in any app.
- **Without the bars of the browser:** Chrome on Android hides them when he taps **Open**. Safari on an iPhone lets no page do
  that. Who puts the page on his Home Screen and opens it there has no bars.
- **When he turns his phone,** the simulated one turns too, if your app can. The picture is never stretched and never cut: where
  the shapes differ, the edges of the picture go on in its own colours.

### The direct way

The picture begins through our service. Meanwhile his browser and the machine on the Mac look for a direct way to each other
(WebRTC), and when there is one, picture and fingers take it: nothing makes a detour through our servers any more, so the app
answers sooner. He has to do nothing for it, and neither do you. The menu says which way it is:
`direct` or `through iogrid`. Where his network does not allow it, everything stays as it is, and when the direct way breaks in
the middle, the picture goes on through our service within two seconds. The limits of a demo are the same on both ways.

**What the two learn of each other:** the machine, and with it your app, can see your visitor's internet address (IP address),
and he can see the one of the line at which the Mac stands. The page tells him so before he starts. Whoever does not want it
ticks **Send everything through iogrid instead**. The owner of a Mac can switch the direct way off for his machine:
he clicks the ioGrid icon at the top of the screen, opens the page "What this Mac does" and switches off **Let visitors connect
straight to this Mac**. It counts from the next phone on. Your app then still reaches the internet from his line, see [below](#what-is-kept-and-what-your-app-can-see).

On a phone the page keeps the screen on. Whoever leaves the page while he waits finds his place in the line again for 5 minutes.

**A demo has no time limit.** It runs until the visitor presses **End the demo**, or you end it. **A closed page or window does not end
it:** the phone runs on, and so do your minutes. He opens the same link in the same browser, also hours later, and finds the phone as
he left it. Another browser, or a private window that was closed, knows nothing of it: there he reads that someone is using the link.

`GET /v1/demos` shows what runs, `DELETE /v1/demos/{id}` ends it, and `idle_seconds` does it by itself. It also ends when your balance
is used up: `GET /v1/builds/credit` shows what is left, and the page says so about 5 minutes ahead.

**When a connection breaks, the phone runs on,** with everything in it. The page says that it is being restored, and takes no touch until then. An update
of our service is a still picture for a moment. When the Mac has lost its internet connection, for example because a router starts anew, the phone comes back
by itself as soon as the connection does. You do not pay for the time in between, and `max_minutes`
does not count it, up to 20 minutes for each phone and 3 more for each hour that it runs. All phones of a workspace
together have an hour of such free minutes in 24 hours, beside those 3. After that the time counts again, and the phone still goes on. After two minutes the page says so, and has a button to end the demo. Whoever ends it then reads that it has not ended
yet, and it does as soon as we reach the Mac or have written it down. What does end a phone: its Mac is switched off, or was without internet for 15 minutes.

A simulated iPhone has no camera, no push messages, no VPN and no phone calls.

## Limits and cost

| | At most |
|---|---|
| a link | one visitor at a time |
| links of one build | 5 |
| your demos at a time | 2: in all your workspaces together, and in one workspace for all its people together |
| the app, packed | 250 MB |

A demo of a link runs as a build of your workspace: it is in `GET /v1/builds`, its minutes count like
those of a build, and its log is yours to read. It costs 0.5 GRID for each minute that has begun, however long it is open: only a phone of "My phones" gets
cheaper after 20 minutes. **You pay from the moment in which the phone is there** (its first picture) to the end, without the time in
which its connection was broken. The start of the machine costs nothing, and neither does a phone that never comes. For that a Mac works without pay, so
in 24 hours the starts of your phones may take an hour longer than you and your visitors had them. After that a start is refused
(`429 too_many_starts`) until a day has passed. Only who opens phones again and again and hardly uses one gets there. A start that fails
counts for five minutes at most. Your own phones and your links have such an hour each. Whoever has one of your links can use up that of your links
by opening it again and again: it costs you nothing, and your own phones go on.
When you have set a number of starts, one is given back when no Mac was free or our service was interrupted before the first picture. Any
other start counts, also when the visitor only waited or the app did not start. The results of the build are kept as long as a link to it
works, and count into [what we keep for you](./submit-ios-build.md#limits) until then: end a link that you do not need any more. One that was
opened as often as you allowed ends by itself a week after its last visitor.

A phone whose visitor has never been there, because the answer to his start was lost, ends by itself 5 minutes after the start.

## What is kept, and what your app can see

- We store no picture, no touch and no text of a visitor, and write none into a log.
- **Your app sees what he types**, as on any phone. It may send it anywhere. The page tells
  the visitor not to type a real password. Give demos test accounts and test data only.
- The app starts empty each time. What it needs, such as a login for a demo, has to be in it.
- **A visitor can use your app only.** Links to Safari, Settings and other apps show a short sign, and then your app again.
  A page of the web that your app opens inside itself stays. Open only pages there whose links you know.
- **Your app reaches the internet from the line of the Mac that shows it,** as during a build. Every server
  that your app calls sees the address of that line, and so its region, and so does who sees your app, if your app shows it.
  An app that asks the phone itself where it is hears a made-up place, the same for each demo. Through our
  service a visitor learns nothing about where the Mac is; over [the direct way](#the-direct-way) his browser learns its address.
