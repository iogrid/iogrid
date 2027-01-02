//go:build !windows

package computer

import "path/filepath"

func socketIn(folder string) string { return filepath.Join(folder, "s") }
