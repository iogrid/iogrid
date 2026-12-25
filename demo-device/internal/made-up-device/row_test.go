package main

import (
	"context"
	"testing"
)

// Two put a step in at once. The word of the second can come when the loop has done both.
func TestAWordThatComesLateDoesNothing(t *testing.T) {
	r := newRow()
	done := make(chan struct{}, 2)
	step := func(context.Context) error {
		done <- struct{}{}
		return nil
	}
	for range 100_000 {
		go r.put(step)
		go r.put(step)
		for did := 0; did < 2; {
			select {
			case <-r.more:
				if err := r.do(t.Context()); err != nil {
					t.Fatal(err)
				}
			case <-done:
				did++
			}
		}
	}
}
