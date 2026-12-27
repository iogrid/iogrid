package android

import (
	"encoding/xml"
	"os"
	"strings"
	"testing"
)

// A new phone has the row below its pages from the files of its look, and one that is older than its look gets it from here. They are the same four,
// on a tablet in the middle of its six places.
func TestRowOfANewPhone(t *testing.T) {
	for file, first := range map[string]int{"default_workspace_4x4.xml": 0, "default_workspace_6x5.xml": 1} {
		raw, err := os.ReadFile("../../android/look/home/res/xml/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var is struct {
			All []struct {
				Class     string `xml:"className,attr"`
				Package   string `xml:"packageName,attr"`
				Container int    `xml:"container,attr"`
				Screen    int    `xml:"screen,attr"`
				X         int    `xml:"x,attr"`
				Y         int    `xml:"y,attr"`
			} `xml:"favorite"`
		}
		if err := xml.Unmarshal(raw, &is); err != nil {
			t.Fatal(file, err)
		}
		if len(is.All) != len(dock) {
			t.Fatalf("%s has %d", file, len(is.All))
		}
		for i, one := range is.All {
			start := one.Package + "/" + strings.TrimPrefix(one.Class, one.Package)
			if start != dock[i] || one.Container != below || one.Screen != first+i || one.X != first+i || one.Y != 0 {
				t.Errorf("%s has %+v where an older phone gets %s", file, one, dock[i])
			}
		}
	}
}
