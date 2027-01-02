package computer

import (
	"cmp"
	"context"
	"log"
	"strings"
	"time"
)

// What is different for the engine in a container whose network others use (docs/adr/0037-the-vpn-as-a-container.md): nobody
// sits there. What is wanted stands in the command that has made the container, and without the tunnel nothing gets out.

// contained has no updates: the first process there brings the next versions (vpn/keeper), and keeps them in the same folder.
func contained(s system, server, folder, version, place string, out *log.Logger) (*Engine, error) {
	e, err := newEngine(s, nil, server, folder, version, out)
	if err != nil {
		return nil, err
	}
	e.contain(place)
	return e, nil
}

// contain goes on as it was before the restart, unless the command names another place than the last time.
func (e *Engine) contain(place string) {
	e.isContainer, e.status.Closed = true, true
	if told := cmp.Or(place, "nearest"); e.memory.Told != told {
		e.memory.Told, e.memory.Place, e.memory.On = told, place, true
	}
	e.status.Place = e.memory.Place
	if e.memory.Month == "" && e.memory.MonthReason != TakenOff {
		e.stands(0, "") // that was about a file, and the one of now may be another
	}
}

// MonthOfFile uses the code that the container got as a file. Another code in it than the last time counts; the same one
// has been used already, and somebody may have taken this container off that month since. One whose month is over counts as
// used when it is kept: the next month can be paid with it.
func (e *Engine) MonthOfFile(ctx context.Context, code string) {
	code = strings.TrimSpace(code)
	same := fingerprint("file", code)
	e.mu.Lock()
	isKnown := e.memory.File == same
	e.mu.Unlock()
	for pause := 5 * time.Second; !isKnown; pause = min(2*pause, 5*time.Minute) {
		_, err := e.useMonth(ctx, code)
		why := problem(err)
		switch {
		case err == nil, why == MonthOver:
			if err != nil {
				e.log.Print("the code in the file: ", why.Error())
			}
			e.mu.Lock()
			if used, _ := monthCode(code); e.memory.Month == used {
				e.memory.File = same
				e.keep()
			}
			e.mu.Unlock()
			return
		case why == NoMonth, why == MonthFull, why == MonthWornOut:
			e.log.Print("the code in the file: ", why.Error())
			e.mu.Lock()
			if e.memory.Month == "" {
				e.stands(0, why)
			}
			e.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// IsPlace: that is how a place is called, "de-frankfurt", or a country alone, "de".
func IsPlace(name string) bool { return placeName.MatchString(name) }

// isCountry: any place there will do.
func isCountry(place string) bool { return len(place) == 2 }

// in are those of a country.
func in(there map[string]int, country string) map[string]int {
	some := map[string]int{}
	for id, n := range there {
		if id == country || strings.HasPrefix(id, country+"-") {
			some[id] = n
		}
	}
	return some
}

// IsAt: it goes out at the place that somebody has asked for, or in that country.
func (s Status) IsAt(place string) bool {
	return place == "" || s.Place == place || isCountry(place) && strings.HasPrefix(s.Place, place+"-")
}
