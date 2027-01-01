package notice

import "time"

// Hurry leaves out the pause before a second try.
func (c *Client) Hurry() { c.again = time.Millisecond }
