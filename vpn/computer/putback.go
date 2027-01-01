package computer

import "errors"

// PutBack gives the computer its own internet again when the service has ended and could not do that itself. With isOff
// the VPN is also off for the next service.
func PutBack(isOff bool) error {
	s, err := thisSystem(Folder)
	if err != nil {
		return err
	}
	err = s.release()
	if isOff {
		err = errors.Join(err, rest(Folder))
	}
	return err
}
