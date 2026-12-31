package providerauth

import "slices"

// The kinds of work a limit can name.
const (
	KindBandwidth    = "bandwidth"
	KindDocker       = "docker"
	KindGPU          = "gpu"
	KindIOSBuild     = "ios_build"
	KindAndroidBuild = "android_build"
	// KindProgram is a customer's program, and the AI and the sign-in help, which use the same line.
	KindProgram = "program"
)

// AllKinds is each of them.
var AllKinds = []string{KindIOSBuild, KindAndroidBuild, KindProgram, KindBandwidth, KindDocker, KindGPU}

// Limit is the kinds of work that a provider may do, whatever its program reports. nil is no
// limit, an empty one allows nothing.
//
// providers-svc keeps it, and it comes with the provider's key: whoever can check the credential
// of a provider knows its limit.
type Limit []string

// Allows says if the provider may do this kind of work.
func (l Limit) Allows(kind string) bool { return l == nil || slices.Contains(l, kind) }

// And is what both limits allow.
func (l Limit) And(other Limit) Limit {
	if l == nil {
		return other
	}
	both := Limit{}
	for _, kind := range l {
		if other.Allows(kind) {
			both = append(both, kind)
		}
	}
	return both
}
