package direct

import (
	"slices"
	"testing"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

type madeUp struct{ did []string }

func (p *madeUp) Do(m wire.Message) { p.did = append(p.did, m.T+m.Phase+m.Key) }
func (p *madeUp) Say([]byte)        {}
func (p *madeUp) Way(Way)           {}
func (p *madeUp) KeyFrame()         {}
func (p *madeUp) Rate(int)          {}

func TestRelayed(t *testing.T) {
	p := &madeUp{}
	w := New(p, t.Logf)
	defer w.Close()
	for _, raw := range []string{
		`{"t":"key","key":"tab"}`,
		`{"t":"direct","try":1,"stun":["203.0.113.1:3478"]}`,
		`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
		`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0,"n":1}`,
		`{"t":"gone"}`,
	} {
		m, err := wire.Read([]byte(raw))
		if err != nil || !w.Relayed(m) {
			t.Errorf("%s: not taken, %v", raw, err)
		}
	}
	if want := []string{"keytab", "touchdown", "touchup"}; !slices.Equal(p.did, want) {
		t.Errorf("%v, want %v", p.did, want)
	}
	for _, own := range []string{"keyframe", "quality", "codec", "back", ""} {
		if w.Relayed(wire.Message{T: own}) {
			t.Errorf("%q belongs to the program", own)
		}
	}
}
