package geoip

import (
	"fmt"
	"net"
	"strings"

	"github.com/oschwald/geoip2-golang"
)

// networks adds to what another Lookuper finds the number of the network.
type networks struct {
	Lookuper
	db *geoip2.Reader
}

// WithNetworks makes l say also to which network (ASN) an address belongs. The file is db-ip.com's Lite IP-to-ASN feed
// (CC BY 4.0, no account), which comes with the other one.
func WithNetworks(l Lookuper, path string) (Lookuper, error) {
	db, err := geoip2.Open(path)
	if err != nil {
		return nil, fmt.Errorf("geoip: open %q: %w", path, err)
	}
	// The file of the countries opens as well, and has no networks.
	if _, err := db.ASN(net.IPv4(1, 1, 1, 1)); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("geoip: %q has no networks: %w", path, err)
	}
	return networks{Lookuper: l, db: db}, nil
}

// Lookup is the one of the other Lookuper. An address without a known network keeps its country.
func (n networks) Lookup(ip string) (Result, error) {
	res, err := n.Lookuper.Lookup(ip)
	if err != nil {
		return res, err
	}
	if found, err := n.db.ASN(net.ParseIP(strings.TrimSpace(ip))); err == nil {
		res.ASN = uint32(found.AutonomousSystemNumber)
	}
	return res, nil
}
