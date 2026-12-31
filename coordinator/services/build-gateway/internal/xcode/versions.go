// Package xcode lists the Xcode versions a build may ask for, and the Tart image
// that has each of them.
//
// The images are the public ones of github.com/cirruslabs/macos-image-templates.
// Only tags that exist are listed: read them with
//
//	https://ghcr.io/v2/cirruslabs/macos-<name>-xcode/tags/list
//
// (an anonymous token is enough). Each one is pinned to the manifest that its tag led to
// on 2026-12-24: a tag can lead to another image at any time, and a Mac would then build
// with something that nobody has looked at. daemon/crates/workload-ios/src/images.rs has
// the same list with the size of each one, and a test of that crate compares the two.
//
// Where more than one macOS has a version, the oldest one is taken, because a Mac can run
// only images of its own macOS or an older one (ADR 0001, addendum 10).
//
// Only what a VM on a Mac can build is listed. The public images of Xcode 15.1 to 15.3
// were last uploaded in April 2025, before the guest agent that `tart exec` needs was
// part of them, so nothing answers in their VMs.
//
// The name is also the word for "a build with this version": a Mac that has made its own
// image for it says so with the name that is here, because no other Mac could fetch that
// one.
package xcode

import "strings"

const (
	sonoma     = "ghcr.io/cirruslabs/macos-sonoma-xcode@"
	sequoia    = "ghcr.io/cirruslabs/macos-sequoia-xcode@"
	tahoe      = "ghcr.io/cirruslabs/macos-tahoe-xcode@"
	goldenGate = "ghcr.io/cirruslabs/macos-golden-gate-xcode@"
)

// approved is what the gateway dispatches, newest first.
var approved = []struct{ version, image string }{
	{"27.3", goldenGate + "sha256:94b7a957fc748b3e0a8c70a13f51bd81500cd7114b08669525b50446275fc896"},
	{"27.2", tahoe + "sha256:f8315a2f627daf64ab2c4e11d29a4d267953902a16151ee28fcdd7185927c317"},
	{"27.1", tahoe + "sha256:2e0dce09b0e0f18a1666c399a9bd333dbab38fad3fd40dd280aaad4be925c9d7"},
	{"27", tahoe + "sha256:71d9dc1d6c4614b7ecbb328753124912b43425fc8cf1c4085d7f352026df6601"},
	{"26.6", sequoia + "sha256:985623eba2a05fd455527464229f41ddccf7875b8fcd7a9f04712cbbc19acc2d"},
	{"26.5", tahoe + "sha256:923c98d32e40ffadb6e6815a9722124b7a57bdf7d7763a708a2b28d1970831bd"},
	{"26.4.1", sequoia + "sha256:31413f28df83c37b94e76f8feea8046fb1950b3ed42195523408477189a3f76d"},
	{"26.4", sequoia + "sha256:1cb3a442505d759f760dedd66f8dd4ae763d596a8a5f6ebd3b7313c08b475988"},
	{"26.3", sequoia + "sha256:76122670c984f52fbbcb44cf3356001920c4dd881249b52afbd01a837553d22b"},
	{"26.2", sequoia + "sha256:424c4df3b4cd2d2132d6226adde9410d624dc564b59373d61b1c166fae19ef20"},
	{"26.1.1", sequoia + "sha256:d2f7c8de8651e0572ef316544f0fa05429781c9fc8b0117ac0d7f16435900fc5"},
	{"26.1", sequoia + "sha256:cb58e9946d6dff976d7db225d10cdfe8cb68b9da15104d9be3cf2f85e8f4f887"},
	{"26.0.1", tahoe + "sha256:65babda876eef85a1d5cf13e3da06b680e1ac0716143f50a21bfad6bda687f03"},
	{"26", sequoia + "sha256:9245e9da333de523a32309312e768f5eaa0cf546284c8faa67d58d8170a1ab9e"},
	{"16.4", sequoia + "sha256:d25b1ba480166790c90326c33f9add68c745f38bad443db0bf803ddb50931f72"},
	{"16.3", sequoia + "sha256:ea240f0ec17ab959ad6edff926e6118d9517300397a06a4f40de2925119994a9"},
	{"16.2", sequoia + "sha256:2686c2cbbfcac1b392424fb4ecc5e2373e6e07217136a86d4cdd002af2a3d5d3"},
	{"16.1", sequoia + "sha256:9e4e2883673c0fe3e67cefd422cab273cfb7c2603a20546955b849cdd690290a"},
	{"16", sequoia + "sha256:f450c1ab5c96a37acf180130b295a4bca0d305739d5f2161deac990b85c1c4d3"},
	{"15.4", sonoma + "sha256:1bd3978c8d73206d0b21a7cd6a941e11e37a005309dd1131524d712cb6acaf8d"},
}

// DefaultVersion is what a build gets that names no version. It stands for
// Latest and is not a version of the list itself.
const DefaultVersion = "latest"

// Latest is the version behind DefaultVersion: the one that our own Macs can build with,
// so that a build which names none does not wait for a Mac that nobody has. The registry's
// own tag "latest" is no help: on Sequoia it is still Xcode 16.4.
const Latest = "26.5"

// others are taken for a build that names no version by a Mac that cannot have Latest, for
// example because its macOS is older than that of the image. Each has the same iOS as Latest: what a kept phone has
// saved goes back into the same iOS or a newer one, and a phone is opened with any of these.
var others = []string{"26.6"}

// Image is a version with its Tart image.
type Image struct {
	Version string `json:"version"`
	Image   string `json:"image"`
}

// Named reports whether v is one version, and not a word for whichever we take.
func Named(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v != "" && v != DefaultVersion
}

// ForNone returns what a build that names no version may run with: Latest first.
func ForNone() []Image {
	out := make([]Image, 0, 1+len(others))
	for _, v := range append([]string{Latest}, others...) {
		if version, image, ok := Resolve(v); ok {
			out = append(out, Image{version, image})
		}
	}
	return out
}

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
