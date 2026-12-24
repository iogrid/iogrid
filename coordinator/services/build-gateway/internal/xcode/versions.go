// Package xcode lists the Xcode versions a build may ask for, and the Tart image
// that has each of them.
//
// The images are the public ones of github.com/cirruslabs/macos-image-templates.
// Only tags that exist are listed: read them with
//
//	https://ghcr.io/v2/cirruslabs/macos-<name>-xcode/tags/list
//
// (an anonymous token is enough; last read on 2026-12-23). Where more than one
// macOS has a version, the oldest one is taken, because a Mac can run only
// images of its own macOS or an older one (ADR 0001, addendum 10).
//
// Only what a VM on a Mac can build is listed. The public images of Xcode 15.1 to 15.3
// were last uploaded in April 2025, before the guest agent that `tart exec` needs was
// part of them, so nothing answers in their VMs. An image that lies only on the Mac on
// which it was made has no name that another Mac could fetch.
package xcode

import "strings"

const (
	sonoma     = "ghcr.io/cirruslabs/macos-sonoma-xcode:"
	sequoia    = "ghcr.io/cirruslabs/macos-sequoia-xcode:"
	tahoe      = "ghcr.io/cirruslabs/macos-tahoe-xcode:"
	goldenGate = "ghcr.io/cirruslabs/macos-golden-gate-xcode:"
)

// approved is what the gateway dispatches, newest first.
var approved = []struct{ version, image string }{
	{"27.3", goldenGate + "27.3"},
	{"27.2", tahoe + "27.2"},
	{"27.1", tahoe + "27.1"},
	{"27", tahoe + "27"},
	{"26.6", sequoia + "26.6"},
	{"26.5", tahoe + "26.5"},
	{"26.4.1", sequoia + "26.4.1"},
	{"26.4", sequoia + "26.4"},
	{"26.3", sequoia + "26.3"},
	{"26.2", sequoia + "26.2"},
	{"26.1.1", sequoia + "26.1.1"},
	{"26.1", sequoia + "26.1"},
	{"26.0.1", tahoe + "26.0.1"},
	{"26", sequoia + "26"},
	{"16.4", sequoia + "16.4"},
	{"16.3", sequoia + "16.3"},
	{"16.2", sequoia + "16.2"},
	{"16.1", sequoia + "16.1"},
	{"16", sequoia + "16"},
	{"15.4", sonoma + "15.4"},
}

// DefaultVersion is what a build gets that names no version. It stands for
// Latest and is not a version of the list itself.
const DefaultVersion = "latest"

// Latest is the version behind DefaultVersion: the one that our own Macs can build with,
// so that a build which names none does not wait for a Mac that nobody has. The registry's
// own tag "latest" is no help: on Sequoia it is still Xcode 16.4.
const Latest = "26.5"

// Resolve returns the version that v stands for and its Tart image. ok is false
// for a version that is not in the list. Case and spaces around v do not matter.
func Resolve(v string) (version, image string, ok bool) {
	switch v = strings.ToLower(strings.TrimSpace(v)); v {
	case "", DefaultVersion:
		v = Latest
	case "16.0": // in the list until 2026-12, with a tag that never existed
		v = "16"
	}
	for _, a := range approved {
		if a.version == v {
			return a.version, a.image, true
		}
	}
	return "", "", false
}

// Approved returns the versions, newest first.
func Approved() []string {
	out := make([]string, len(approved))
	for i, a := range approved {
		out[i] = a.version
	}
	return out
}
