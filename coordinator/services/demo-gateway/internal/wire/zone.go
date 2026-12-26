package wire

import "regexp"

// Zone is the time zone of the visitor, as his browser names it: the phone shows his time. It says roughly where he is, so it stands in no log.
const Zone Kind = "zone"

const maxZone = 64 // characters

// The names of the time zone database. Whether there is such a zone is for the device to say, which has its files.
var isZone = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*([/_+-][A-Za-z0-9]+)*$`).MatchString

func (f fields) zone() (*Short, error) {
	m := struct {
		T    Kind   `json:"t"`
		Name string `json:"name"`
	}{T: Zone}
	if !f.get("name", &m.Name) {
		return nil, ErrBroken
	}
	if len(m.Name) > maxZone || !isZone(m.Name) {
		return nil, nil
	}
	return &Short{Kind: Zone, Out: encode(m)}, nil
}
