// Package natsconn opens the NATS connection of a coordinator service.
package natsconn

import (
	"errors"
	"net/url"
	"strings"

	"github.com/nats-io/nats.go"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// Connect is nats.Connect, signed in with the credentials file when there is one.
func Connect(servers string, opts ...nats.Option) (*nats.Conn, error) {
	errAddress := errors.New("NATS_URL is not a valid address")
	list := strings.Split(servers, ",")
	for _, one := range list {
		// The library would take a part of the password for a host.
		if settings.Misread(one) || len(list) > 1 && bareLogin(one) {
			return nil, errAddress
		}
	}
	if file := settings.NATSUserFile(); file != "" {
		opts = append(opts,
			// The library reads the file again for every connection it makes, so
			// a replaced file is used from the next one on.
			nats.UserCredentials(file),
			// Without this it gives up for good after two refusals, which is all
			// it takes when the old login ends before the new file has arrived.
			nats.IgnoreAuthErrorAbort(),
		)
	}
	nc, err := nats.Connect(servers, opts...)
	var invalid *url.Error
	if errors.As(err, &invalid) {
		// Its text is the whole address, which can hold a password.
		return nil, errAddress
	}
	return nc, err
}

// bareLogin reports whether a server has a login, but no scheme in front of it.
// In a list that is also what the rest of a password looks like when it has a
// comma that is not percent-encoded, so there a login needs its scheme.
func bareLogin(server string) bool {
	if !strings.Contains(server, "@") {
		return false
	}
	scheme, _, _ := strings.Cut(strings.TrimSpace(server), "://")
	switch strings.ToLower(scheme) {
	case "nats", "tls", "ws", "wss":
		return false
	}
	return true
}
