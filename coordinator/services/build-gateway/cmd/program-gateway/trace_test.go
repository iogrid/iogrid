package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/directly"
)

// The address of an end is written down nowhere, and a trace has that of whoever comes.
func TestNoTraceHasTheAddressOfAnEnd(t *testing.T) {
	for _, path := range []string{directly.ProgramPath, directly.AIPath} {
		if !slices.ContainsFunc(inNoTrace, func(begin string) bool { return strings.HasPrefix(path, begin) }) {
			t.Errorf("%s is traced", path)
		}
	}
}
