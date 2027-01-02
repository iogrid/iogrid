package app

import (
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// com is an object of Windows, as WebView2 gives them out. It begins with the list of what it can do, and each thing has
// its place there for good. The places below are those of Microsoft's own header, WebView2.h.
type com struct{ calls *[64]uintptr }

//go:uintptrescapes
func (c *com) call(place int, args ...uintptr) error {
	r, _, _ := syscall.SyscallN(c.calls[place], append([]uintptr{uintptr(unsafe.Pointer(c))}, args...)...)
	if int32(r) < 0 {
		return syscall.Errno(uint32(r))
	}
	return nil
}

func (c *com) hold() { _ = c.call(1) }

func (c *com) release() {
	if c != nil {
		_ = c.call(2)
	}
}

// get asks for another object. It has to be released.
func (c *com) get(place int) (other *com, err error) {
	err = c.call(place, uintptr(unsafe.Pointer(&other)))
	return other, err
}

// as is the same object with more that it can do, in newer versions.
func (c *com) as(id string) (other *com, err error) {
	g, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	err = c.call(0, uintptr(unsafe.Pointer(&g)), uintptr(unsafe.Pointer(&other)))
	return other, err
}

func (c *com) text(place int) (string, error) {
	var p *uint16
	if err := c.call(place, uintptr(unsafe.Pointer(&p))); err != nil {
		return "", err
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p), nil
}

// on hears what happens to an object, from now until the object is gone.
func (c *com) on(place int, id string, hear func(what *com)) error {
	l, err := newListener(id, func(_ int32, what *com) { hear(what) })
	if err != nil {
		return err
	}
	defer l.letGo()
	var number int64
	return c.call(place, uintptr(unsafe.Pointer(l)), uintptr(unsafe.Pointer(&number)))
}

// listener is an object of ours that Windows calls.
type listener struct {
	calls *[4]uintptr
	id    windows.GUID
	users atomic.Int32
	hear  func(code int32, what *com)
}

// listeners are those that Windows knows. Go would take their memory away otherwise.
var listeners sync.Map

var unknown = windows.GUID{Data4: [8]byte{0xC0, 7: 0x46}} // IUnknown, which every object is

var listenerCalls = sync.OnceValue(func() *[4]uintptr {
	return &[4]uintptr{
		windows.NewCallback(func(l *listener, id *windows.GUID, same **listener) uintptr {
			if *id != unknown && *id != l.id {
				*same = nil
				return uintptr(windows.E_NOINTERFACE)
			}
			l.users.Add(1)
			*same = l
			return 0
		}),
		windows.NewCallback(func(l *listener) uintptr { return uintptr(l.users.Add(1)) }),
		windows.NewCallback(func(l *listener) uintptr { return l.letGo() }),
		// Most come with the one who says it, where a few have a code.
		windows.NewCallback(func(l *listener, code uintptr, what *com) uintptr { l.hear(int32(code), what); return 0 }),
	}
})

func newListener(id string, hear func(code int32, what *com)) (*listener, error) {
	g, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	l := &listener{calls: listenerCalls(), id: g, hear: hear}
	l.users.Store(1)
	listeners.Store(l, nil)
	return l, nil
}

func (l *listener) letGo() uintptr {
	n := l.users.Add(-1)
	if n == 0 {
		listeners.Delete(l)
	}
	return uintptr(n)
}

// streamOf is a stream of Windows with these bytes in it.
func streamOf(b []byte) *com {
	var s *com
	if len(b) == 0 {
		return nil
	}
	p, _, _ := shCreateMemStream.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	*(*uintptr)(unsafe.Pointer(&s)) = p
	return s
}

// read takes at most so many bytes out of a stream.
func (c *com) read(most int) ([]byte, error) {
	b, n := make([]byte, most), 0
	for n < most {
		var got uint32
		if err := c.call(3, uintptr(unsafe.Pointer(&b[n])), uintptr(most-n), uintptr(unsafe.Pointer(&got))); err != nil {
			return nil, err
		}
		if got == 0 {
			break
		}
		n += int(got)
	}
	return b[:n], nil
}
