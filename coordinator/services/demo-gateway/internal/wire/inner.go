//go:build demo_inner

package wire

// Both ends of the direct way are on one machine: a test in a browser on a build host. No image and no kit
// is built with this tag.
func init() { InnerToo = true }
