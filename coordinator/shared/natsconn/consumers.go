package natsconn

import "time"

// Consumer is a durable consumer of a stream. This file is the only place that
// defines one, and states for each how often an event is tried, and why.
//
// The server knows no limit of its own (MaxDeliver): at that limit it would only
// stop to deliver, and nobody would hear of the event again. Client.Consume counts
// instead, and puts the event aside as a dead letter.
type Consumer struct {
	Name    string
	Stream  Stream
	Subject string
	// Tries is after how many an event is a dead letter although every one failed
	// for a reason that passes. 0: as long as the stream keeps it.
	Tries int
	Pause time.Duration // between two tries
}

var (
	// Metering stores usage in billing-svc.
	//
	// No limit: whoever sent the event has marked the usage as billed, so this is
	// the only record of it, and it has to outlast any time that the database is
	// away. Its end is that of the stream, 14 days.
	Metering = Consumer{
		Name:    "billing-svc-metering",
		Stream:  Billing,
		Subject: "BILLING.metering.>",
		Pause:   10 * time.Second,
	}

	// AbuseFeed shows the blocks of proxy-gateway in the activity feed of the
	// provider, in providers-svc.
	//
	// 8640 tries, which take a day or more: AUDIT keeps the block itself for 90 days, the
	// feed is a view of it. A database that is repaired within a day loses nothing,
	// and after that somebody should hear of it.
	AbuseFeed = Consumer{
		Name:    "providers-svc-abuse-bridge",
		Stream:  Audit,
		Subject: "iogrid.audit.proxy.abuse_flagged",
		Tries:   8640,
		Pause:   10 * time.Second,
	}

	// DeadLetterAlarm tells the operators, in billing-svc, which has their alarms.
	//
	// No limit: it is itself what happens at a limit. It never puts a letter aside.
	DeadLetterAlarm = Consumer{
		Name:    "billing-svc-dead-letters",
		Stream:  DeadLetters,
		Subject: deadLetterSubject + ">",
		Pause:   10 * time.Second,
	}
)
