// Package secret keeps what nobody but one account of this computer may read.
package secret

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Seals: Windows can seal something so that only the account that has done it opens it again, and only on this computer. A
// copy of the file alone is of no use.
const Seals = true

func Seal(open []byte) ([]byte, error) {
	var out windows.DataBlob
	in := blob(open)
	if in.Data == nil {
		in.Data = new(byte) // Windows wants an address, also of nothing
	}
	err := windows.CryptProtectData(in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	return taken(out, err)
}

func Open(sealed []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptUnprotectData(blob(sealed), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	return taken(out, err)
}

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

// taken copies what Windows has made, and gives its memory back.
func taken(out windows.DataBlob, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data))) }()
	return append([]byte{}, unsafe.Slice(out.Data, out.Size)...), nil
}
