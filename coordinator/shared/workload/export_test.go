package workload

import "time"

// EndPause lets the next look at the API server happen at once.
func (rc *Receiver) EndPause() {
	rc.cluster.mu.Lock()
	defer rc.cluster.mu.Unlock()
	rc.cluster.next = time.Time{}
}
