//go:build linux

package entry

import (
	"runtime"
	"syscall"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
)

// The app for Android (mobile/android/engine) leaves a descriptor that is no tunnel to Go. Closed by both, the second
// time could hit somebody else's.
func TestGoClosesWhatIsNoTunnel(t *testing.T) {
	fd, err := syscall.Open("/dev/null", syscall.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var was, now syscall.Stat_t
	if err := syscall.Fstat(fd, &was); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tun.CreateUnmonitoredTUNFromFD(fd); err == nil {
		t.Fatal("it took /dev/null for a tunnel")
	}
	for i := 0; i < 100; i++ {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		if syscall.Fstat(fd, &now) != nil || now.Rdev != was.Rdev {
			return
		}
	}
	t.Error("it stays open")
}
