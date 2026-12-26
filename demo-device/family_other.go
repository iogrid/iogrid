//go:build !darwin

package main

import "context"

// family is for the made-up iPhone of the tests.
func family(ctx context.Context) ([]process, error) { return processes(ctx) }
