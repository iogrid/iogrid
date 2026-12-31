package main

import "testing"

func TestReadable(t *testing.T) {
	for text, want := range map[string]string{
		// Versions.
		"It is v0.1.16.":                          "It is version 0 point 1 point 16.",
		"Go 1.26.12 is out, version v2.1 too":     "Go 1 point 26 point 12 is out, version 2 point 1 too",
		"Take (v3) or v0.1.0-rc.2, or 1.2.3-poc4": "Take (version 3) or version 0 point 1 point 0 R C 2, or 1 point 2 point 3 P O C 4",
		// Days.
		"on 30 December at 18:21":             "on December 30 at 18:21",
		"It was the 3rd May 2026.":            "It was the May 3, 2026.",
		"from 28-30 Dec 2026, or 1 Sept.":     "from December 28 to 30, 2026, or September 1.",
		"on 30/12/2026, 12/30/2026, 5/5/2026": "on December 30, 2026, December 30, 2026, May 5, 2026",
		"on 3/4/2026":                         "on 3 slash 4 slash 2026",
		"on 30.12.2026 and 2026.12.30":        "on December 30, 2026 and December 30, 2026",
		"at 2026-12-30T18:21:07Z":             "at 2026-12-30 at 18:21 UTC",
		"in the 1990s and 2010s":              "in the 19 nineties and 20 tens",
		// Numbers with a sign.
		"See #1097, number #12.":                "See number 1097, number 12.",
		"in 3-4 days, 10–20% or $5-$10":         "in 3 to 4 days, 10 to 20% or $5 to $10",
		"18:00-19:30, ~30 s, ≈5%, 5+ hours":     "18:00 to 19:30, about 30 s, about 5%, 5 plus hours",
		"2x faster, 4.1× and 1920x1080":         "2 times faster, 4.1 times and 1920 by 1080",
		"1.5M users & 3k files":                 "1.5 million users and 3 thousand files",
		"100 Mbit/s, 5 GB/s, 1.35 USD/h, $5/mo": "100 megabits per second, 5 GB per second, 1.35 USD per hour, $5 per month",
		"10Gbps and 50 Mbps":                    "10 gigabits per second and 50 megabits per second",
		"~2-3x":                                 "~2-3x",
		// Addresses and files.
		"at 192.168.1.10, 10.0.0.1:8080":           "at 192 dot 168 dot 1 dot 10, 10 dot 0 dot 0 dot 1, port 8080",
		"call +968 1234 5678 or +14155550123":      "call plus 9 6 8, 1 2 3 4, 5 6 7 8 or plus 1 4 1 5 5 5 5 0 1 2 3",
		"Open speak.go:120, docs/PROTOCOL.md.":     "Open speak dot go line 120, docs slash PROTOCOL dot M D.",
		"\"main_test.go\" and `config.yaml`":       "\"main test dot go\" and `config dot yaml`",
		"on https://iogrid.org/vpn/ or iogrid.org": "on iogrid dot org slash vpn or iogrid dot org",
		"hello@example.com, build.example.io:8443": "hello at example dot com, build dot example dot I O port 8443",
		"a song.mp3": "a song dot M P 3",
	} {
		if got := readable(text); got != want {
			t.Errorf("%q\n got %q\nwant %q", text, got, want)
		}
	}
}

// What the engine reads by itself, and what has two meanings or none, is given to it as it was written.
func TestReadableLeavesTheRest(t *testing.T) {
	for _, text := range []string{
		"",
		"There is no wrong answer here, I only want to understand how you think.",
		"Agent 7 built version 0.1 at 15:13:20, and it costs $3.75, or 12 €, or $1,234.50.",
		"It is 45%, 99.9 %, 3.14, 1/2, 24/7, 50-50, -4 degrees, 16 GB, 200 ms, 80 kilometers.",
		"On December 30, 2026, on 2026-12-30, on Dec. 3rd, the 21st.",
		"Call 555-1234, agent 007-008, and/or his/her, e.g. this, i.e. that, at 5 p.m. in the U.S.",
		"GPT-4, H264, M1, A100, 4K, V8, R2-D2, 1.234.567, 99/99/2026, state-of-the-art.",
		"He did it.She saw it. Well... yes; a.b.c, x.y",
		"May 3 people come? 40 March past.",
		"C'est très  bien : 東京。 “So” — it is – fine…",
		"+5 and +12 34", "/", "...", "()", "~", "#", "v", "-", "#abc", "~soon",
	} {
		if got := readable(text); got != text {
			t.Errorf("%q\n is %q", text, got)
		}
	}
}
