// Package natsconn opens the NATS connection of a coordinator service.
package natsconn

import (
	"errors"
	"net/url"

	"github.com/nats-io/nats.go"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// Connect is nats.Connect, signed in with the credentials file when there is one.
func Connect(servers string, opts ...nats.Option) (*nats.Conn, error) {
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
		return nil, errors.New("NATS_URL is not a valid address")
	}
	return nc, err
}
