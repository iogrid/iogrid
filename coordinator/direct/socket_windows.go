package direct

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isForQUIC(err error) bool { return errors.Is(err, windows.WSAEMSGSIZE) }
