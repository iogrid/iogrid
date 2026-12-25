package install

import (
	"reflect"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
)

// An .entitlements file does not say whose it is. A name that fits is the only thing that
// makes it one of this app, and one that does not fit never means "needs nothing".
func TestRightsOf(t *testing.T) {
	app := archive.Program{BundleID: "org.example.demo", Name: "My Demo"}
	widget := archive.Program{BundleID: "org.example.demo.widget", Name: "Widget"}
	twin := archive.Program{BundleID: "org.example.demo.twin", Name: "Widget"}
	push := []string{"aps-environment"}
	list := func(p archive.Program, names ...string) ProgramRights {
		r := ProgramRights{p.BundleID, []Right{}}
		for _, n := range names {
			r.List = append(r.List, Right{Name: n, FreeAccount: n == "get-task-allow"})
		}
		return r
	}
	for what, c := range map[string]struct {
		programs []archive.Program
		files    map[string][]string
		known    bool
		want     []ProgramRights
	}{
		"nothing":                {[]archive.Program{app}, nil, false, nil},
		"by the identifier":      {[]archive.Program{app}, map[string][]string{"org.example.demo": push}, true, []ProgramRights{list(app, "aps-environment")}},
		"by the program":         {[]archive.Program{app}, map[string][]string{"My_Demo": {"get-task-allow"}}, true, []ProgramRights{list(app, "get-task-allow")}},
		"both":                   {[]archive.Program{app}, map[string][]string{"org.example.demo": {}, "My_Demo": push}, true, []ProgramRights{list(app)}},
		"none, by itself":        {[]archive.Program{app}, map[string][]string{"My_Demo": {}}, true, []ProgramRights{list(app)}},
		"of something else":      {[]archive.Program{app}, map[string][]string{"DemoDebug": {}, "org.example": {}, "my_demo": {}}, false, nil},
		"cannot be read":         {[]archive.Program{app}, map[string][]string{"org.example.demo": nil, "My_Demo": push}, false, nil},
		"two of one name":        {[]archive.Program{app}, map[string][]string{"My_Demo": push, "2-My_Demo": {}}, false, nil},
		"not for the widget":     {[]archive.Program{app, widget}, map[string][]string{"My_Demo": push}, false, []ProgramRights{list(app, "aps-environment")}},
		"only for the widget":    {[]archive.Program{app, widget}, map[string][]string{"Widget": {}}, false, []ProgramRights{list(widget)}},
		"for each":               {[]archive.Program{app, widget}, map[string][]string{"My_Demo": push, "Widget": {}}, true, []ProgramRights{list(app, "aps-environment"), list(widget)}},
		"two of one program":     {[]archive.Program{widget, twin}, map[string][]string{"Widget": push}, false, nil},
		"which of the two":       {[]archive.Program{widget, twin}, map[string][]string{"Widget": push, "org.example.demo.twin": {}}, false, []ProgramRights{list(twin)}},
		"called like the widget": {[]archive.Program{{BundleID: "org.example.demo", Name: "org.example.demo.widget"}, widget}, map[string][]string{"org.example.demo.widget": push}, false, []ProgramRights{list(widget, "aps-environment")}},
		"beside what is foreign": {[]archive.Program{app}, map[string][]string{"My_Demo": push, "Other": {"get-task-allow"}}, true, []ProgramRights{list(app, "aps-environment")}},
	} {
		want := Rights{Known: c.known, Programs: append([]ProgramRights{}, c.want...)}
		if got := rightsOf(c.programs, c.files); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
}
