package auth

// Refusal is an error that the caller has to mend: a link that was used, a
// signature that does not fit. Its text is for them. Every other error of this
// package is a fault of ours, or of somebody we ask: the same call can work a
// moment later, and its text is for the log.
//
// Inside Store.WithTx a fault has to come back as it is, or with %w: it is by
// the cause that WithTx sees what it has to run again.
type Refusal struct{ error }

func (r Refusal) Unwrap() error { return r.error }
