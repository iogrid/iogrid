//go:build !linux

package earn

import "context"

// On the other systems the contract says who proves the program, and the program for it comes next.

// Socket is where iogridd answers on a Mac.
const Socket = "/Library/Application Support/iogrid/run/iogridd.sock"

// Here says why this system can have no part.
func Here() Problem { return NotHere }

// Parts are those that this system can have.
func Parts() []string { return nil }

// IsReady: a switch is enough.
func IsReady(string) bool { return false }

// IsAwaited: it is on and may be starting.
func IsAwaited() bool { return false }

// Offered is nil when the part may be switched on now.
func Offered(context.Context, string) error { return NotHere }

// Off switches a part off.
func Off(context.Context, string) (Modules, error) { return Modules{}, NotHere }

// Settled is how it is when a change has had its effect.
func Settled(context.Context, string) (Modules, error) { return Modules{}, NotHere }

// IsRemovable: something was added here.
func IsRemovable() bool { return false }

// Add would fetch the part.
func Add(context.Context, string, int, func(Step)) (Modules, error) { return Modules{}, NotHere }

// Remove would take away what was added.
func Remove(context.Context, int, func(Step)) error { return NotHere }

// Caller is the person who has asked for the administrator.
func Caller() int { return 0 }
