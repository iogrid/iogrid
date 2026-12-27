package programprice

import "testing"

func TestTheMinuteOfAProgram(t *testing.T) {
	p := Prices{Ends: 20_000_000, Stays: 2_000_000, Card: 30_000_000}
	for _, c := range []struct {
		what string
		size Size
		want int64
	}{
		{"one processor, ends", Size{CPUs: 1, MemoryMiB: 2048}, 20_000_000},
		{"the memory is more than the processors", Size{CPUs: 1, MemoryMiB: 6145}, 80_000_000},
		{"the processors are more than the memory", Size{CPUs: 4, MemoryMiB: 2048}, 80_000_000},
		{"stays", Size{CPUs: 2, MemoryMiB: 4096, Stays: true}, 4_000_000},
		{"a small card", Size{CPUs: 1, MemoryMiB: 2048, CardMemoryMiB: 4096, Stays: true}, 30_000_000},
		{"a whole card and what is in its price", Size{CPUs: 4, MemoryMiB: 8192, CardMemoryMiB: 16384}, 30_000_000},
		{"a card of 24 GB", Size{CPUs: 4, MemoryMiB: 8192, CardMemoryMiB: 24576}, 60_000_000},
		{"more processors than are in it", Size{CPUs: 6, MemoryMiB: 8192, CardMemoryMiB: 16384, Stays: true}, 70_000_000},
		{"more memory than is in it", Size{CPUs: 4, MemoryMiB: 16384, CardMemoryMiB: 16384}, 110_000_000},
	} {
		if got := p.Minute(c.size); got != c.want {
			t.Errorf("%s: %d, want %d", c.what, got, c.want)
		}
	}
	if got := (Prices{Ends: 1, Stays: 1}).Minute(Size{CPUs: 1, MemoryMiB: 2048, CardMemoryMiB: 1}); got != 0 {
		t.Errorf("a card without a price costs %d, want 0: nothing is given away by mistake", got)
	}
	if got := (Prices{Card: 1}).Minute(Size{CPUs: 5, MemoryMiB: 2048, CardMemoryMiB: 1}); got != 0 {
		t.Errorf("more than is in the price of a card, without a price for it, costs %d, want 0", got)
	}
}
