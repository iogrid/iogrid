//go:build !darwin

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// family is for the made-up iPhone of the tests.
func family(ctx context.Context) ([]process, error) { return processes(ctx) }

// moving are those of them of which a thread does not stand still, and has not ended either.
func moving(pids []int) (left []int, err error) {
	for _, pid := range pids {
		threads, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/stat", pid))
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(threads, func(stat string) bool {
			said, err := os.ReadFile(stat)
			_, state, _ := strings.Cut(string(said), ") ") // no program here has a bracket in its name
			return err == nil && !strings.ContainsAny(state[:min(1, len(state))], "TtZX")
		}) {
			left = append(left, pid)
		}
	}
	return left, nil
}
