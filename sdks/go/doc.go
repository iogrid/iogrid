// Package iogrid is the Go SDK for the iogrid customer API.
//
// Quick start:
//
//	c, err := iogrid.NewClient(iogrid.Options{APIKey: key})
//	if err != nil { log.Fatal(err) }
//
//	s, err := c.RequestMobileSession(ctx, iogrid.RequestMobileSessionRequest{
//	    CustomerID:      customerID,
//	    Region:          "auto",
//	    ClientPublicKey: publicKey,
//	    APIKey:          key,
//	})
//
// This is the one call that works today. The server answers the others with 404:
//
//	CreateWorkload, GetWorkload, ListWorkloads, CancelWorkload,
//	StreamWorkloadEvents (channel-based),
//	CreateAPIKey, ListAPIKeys, DeleteAPIKey,
//	GetUsage, GetInvoices.
//
// All methods are context-aware; cancelling the context aborts the
// underlying HTTP request (and, for streams, closes the channel).
package iogrid
