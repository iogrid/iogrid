package wireguard

import (
	"errors"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

func TestCustomerControl(t *testing.T) {
	for dst, want := range map[string]error{
		"8.8.8.8:25":          errMail,
		"[::ffff:8.8.8.8]:25": errMail,
		"[2606:4700::1]:25":   errMail,
		"8.8.8.8:587":         nil,
		"8.8.8.8:2525":        nil,
		"10.0.0.1:443":        publicnet.ErrNotPublic,
		"8.8.8.8:5060":        publicnet.ErrRefusedPort,
	} {
		if got := customerControl("tcp", dst, nil); !errors.Is(got, want) {
			t.Errorf("%s: %v, want %v", dst, got, want)
		}
	}
}
