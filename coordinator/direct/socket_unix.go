//go:build !windows

package direct

import (
	"errors"
	"syscall"
)

func isForQUIC(err error) bool {
	return errors.Is(err, syscall.EMSGSIZE) || errors.Is(err, syscall.EIO)
}
