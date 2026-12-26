package keep

import (
	"context"
	"io"
)

// For the tests, which are outside.
var (
	Put          = put
	AttributesOf = attributesOf
)

// Puts is one try to send a package, without its headers.
func (s *Service) Puts(ctx context.Context, body io.Reader, size int64) error {
	_, err := s.call(ctx, "PUT", "/data", s.own, nil, body, size, nil)
	return err
}

// SaysNothing is a system on which a write into memory changes no time of the file.
func SaysNothing(yes bool) { tells = !yes }
