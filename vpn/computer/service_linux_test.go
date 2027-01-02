package computer

import (
	"os"
	"testing"
)

// Root asks the file whose key is here, before it takes the VPN away.
func TestOwner(t *testing.T) {
	folder := t.TempDir()
	m, err := remember(memoryOf(folder))
	if err != nil {
		t.Fatal(err)
	}
	if who, device := ownerIn(folder); who != "" || device != "" {
		t.Errorf("nobody has signed in: %q %q", who, device)
	}
	m.Account = &account{Device: "0b9c0000-0000-4000-8000-000000000001", For: "1000"}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	if who, device := ownerIn(folder); who != "1000" || device != m.Account.Device {
		t.Errorf("%q %q", who, device)
	}
	if err := os.WriteFile(memoryOf(folder), []byte(`{"account`), 0o600); err != nil {
		t.Fatal(err)
	}
	if who, device := ownerIn(folder); who != "" || device != "" {
		t.Errorf("half a file: %q %q", who, device)
	}
}
