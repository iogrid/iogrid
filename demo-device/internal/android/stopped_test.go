package android

import "testing"

// The lists are Android's own, as grep leaves them.
func TestStopped(t *testing.T) {
	record := func(space, who, state string) string {
		return space + "* Hist  #0: ActivityRecord{4c077b8 u0 " + who + " t11}\n" + space + "  state=" + state + " delayedResume=false finishing=false\n"
	}
	front, app := record("      ", "org.iogrid.phone/.Home", "RESUMED"), "org.example.shop/.Main"
	for name, one := range map[string]struct {
		list string
		want bool
	}{
		"stopped":                {front + record("    ", app, "STOPPED"), true},
		"on its way":             {front + record("    ", app, "PAUSED"), false},
		"nearly":                 {front + record("    ", app, "STOPPING"), false},
		"the second one is not":  {front + record("    ", app, "STOPPED") + record("    ", "org.example.other/org.example.other.Page", "PAUSED"), false},
		"it has ended":           {front, true},
		"it was never shown":     {front + record("    ", app, "INITIALIZING"), true},
		"home is not there yet":  {record("    ", "org.iogrid.phone/.Home", "STOPPED") + record("    ", app, "RESUMED"), false},
		"home is not in front":   {record("    ", "org.iogrid.phone/.Home", "INITIALIZING"), false},
		"Android says nothing":   {"", false},
		"Android says something": {"Can't find service: activity", false},
	} {
		if is := stopped(one.list, home); is != one.want {
			t.Errorf("%s: %v", name, is)
		}
	}
}
