// Package programprice is what a minute of a customer's program costs (docs/contracts/programs-v1.md,
// section 7). billing-svc charges by it and build-gateway says it beforehand, so that nobody is promised
// another price than the ledger books.
package programprice

// Prices are the rows of the table price for programs, in whole numbers of 0.000000001 GRID.
type Prices struct {
	Ends  int64 // a size and minute of a program that ends
	Stays int64 // a size and minute of a program that stays, without a card
	Card  int64 // a minute for each 16 GB of card memory that are begun
}

// Size is what a program was ordered with.
type Size struct {
	CPUs, MemoryMiB int
	CardMemoryMiB   int // 0: without a card
	Stays           bool
}

// With a card so much of the computer is in its price.
const (
	cardCPUs      = 4
	cardMemoryMiB = 8 << 10
	cardMiB       = 16 << 10
	sizeMiB       = 2 << 10
)

// Sizes are processors, or halves of the memory in GB, whichever is more.
func Sizes(cpus, memoryMiB int) int64 { return int64(max(cpus, started(memoryMiB, sizeMiB), 0)) }

// Minute is the price of one minute of one copy, 0 when a price that it needs is not there.
func (p Prices) Minute(s Size) int64 {
	switch {
	case s.CardMemoryMiB > 0:
		more := Sizes(s.CPUs-cardCPUs, s.MemoryMiB-cardMemoryMiB)
		if p.Card <= 0 || more > 0 && p.Ends <= 0 {
			return 0
		}
		return int64(started(s.CardMemoryMiB, cardMiB))*p.Card + more*p.Ends
	case s.Stays:
		return Sizes(s.CPUs, s.MemoryMiB) * max(p.Stays, 0)
	}
	return Sizes(s.CPUs, s.MemoryMiB) * max(p.Ends, 0)
}

func started(n, each int) int { return max(0, n+each-1) / each }
