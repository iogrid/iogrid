package install

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// Rights are what an app was built for, as its build says it. An app without a signature does
// not contain them, so they come from the .entitlements files that the build returned beside it:
// we check whose they are, and not whether they are true.
//
// The list comes from a build and is read back for a caller without an account, so it has a
// limit, and it is no part of a File: only who shows it reads it.
type Rights struct {
	// Known is true if the build has returned the .entitlements of every program in the app.
	// Else nobody can say what else it needs.
	Known bool `json:"known"`
	// Programs has those whose .entitlements the build returned, and each of them only its own
	// rights: a widget must not ask for what the app needs.
	Programs []ProgramRights `json:"programs"`
}

// ProgramRights are those of the app itself or of one of its extensions, such as a widget.
type ProgramRights struct {
	BundleID string  `json:"bundle_id"`
	List     []Right `json:"list"`
}

// Right is one of them, by the name that Apple gives it.
type Right struct {
	Name string `json:"name"`
	// FreeAccount: also a person without a paid membership gets it from Apple. Without a
	// right the app starts, and what needs the right does not work.
	FreeAccount bool `json:"free_account"`
}

// The limits hold for all .entitlements of a build together, whether they belong to the app or
// not. An app with twenty extensions has perhaps 100.
const (
	mostRights      = 500
	mostRightsNames = 64 << 10 // bytes of the names
	mostRightsFiles = 1 << 20  // bytes of the files
)

const entitlements = ".entitlements"

// freeRights are those that Apple gives to an account without a paid membership.
var freeRights = []string{
	// These three are in every profile.
	"application-identifier", "com.apple.developer.team-identifier", "get-task-allow",
	"com.apple.developer.default-data-protection", "com.apple.developer.healthkit", "com.apple.developer.healthkit.access",
	"com.apple.developer.healthkit.background-delivery", "com.apple.developer.homekit", "com.apple.developer.maps",
	"com.apple.external-accessory.wireless-configuration", "com.apple.security.application-groups", "inter-app-audio",
	"keychain-access-groups",
}

// rightName is what the name of a right looks like. A file with another one is no list of rights.
var rightName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// lists reads the .entitlements that the build returned: the names in each of them by the name
// of the file, and nil for a file that is no list of rights.
func (s *Service) lists(ctx context.Context, b *builds.Build) (map[string][]string, error) {
	tooMany := func(what string) error {
		return &archive.Problem{Code: archive.TooManyRights, Detail: what + " in all of them together"}
	}
	lists := map[string][]string{}
	var bytes int64
	for _, a := range b.Artifacts {
		if strings.HasSuffix(a.Name, entitlements) {
			lists[strings.TrimSuffix(a.Name, entitlements)] = nil
			bytes += a.SizeBytes
		}
	}
	if bytes > mostRightsFiles {
		return nil, tooMany("more than 1 MB")
	}
	rights, letters := 0, 0
	for name := range lists {
		names, ok, err := s.names(ctx, b, name+entitlements)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			rights, letters = rights+1, letters+len(n)
		}
		switch {
		case rights > mostRights:
			return nil, tooMany(fmt.Sprintf("more than %d", mostRights))
		case letters > mostRightsNames:
			return nil, tooMany(fmt.Sprintf("more than %d KB of names", mostRightsNames>>10))
		case !ok || slices.ContainsFunc(names, func(n string) bool { return !rightName.MatchString(n) }):
			s.Logger.Info("an .entitlements file cannot be read", slog.String("build_id", b.ID))
		default:
			lists[name] = append([]string{}, names...) // not nil, also without any
		}
	}
	return lists, nil
}

func (s *Service) names(ctx context.Context, b *builds.Build, result string) ([]string, bool, error) {
	_, f, err := s.Builds.OpenResult(ctx, b.WorkspaceID, b.ID, result)
	if err != nil {
		return nil, false, fmt.Errorf("open the rights: %w", err)
	}
	defer func() { _ = f.Close() }()
	return archive.Names(f)
}

// notInAName is what a Mac replaces in the name of a file that it returns.
var notInAName = regexp.MustCompile(`[^A-Za-z0-9._+-]`)

// rightsOf gives each program its list. An .entitlements does not say whose it is, so its name
// has to: it is the bundle identifier or, as Xcode calls it, the name of the program. A file
// with another name says nothing about this app.
func rightsOf(programs []archive.Program, lists map[string][]string) Rights {
	r := Rights{Known: true, Programs: []ProgramRights{}}
	called := map[string]int{}
	fileName := func(p archive.Program) string { return notInAName.ReplaceAllString(p.Name, "_") }
	for _, p := range programs {
		called[fileName(p)]++
		if p.BundleID != fileName(p) {
			called[p.BundleID]++ // a file with this name is not of another program with it
		}
	}
	// The Mac calls the second file of one name "2-<name>", and then nobody knows which is which.
	named := func(name string) (names []string, ok bool) {
		if _, again := lists["2-"+name]; again {
			return nil, true
		}
		names, ok = lists[name]
		return names, ok
	}
	for _, p := range programs {
		names, ok := named(p.BundleID)
		if name := fileName(p); !ok && called[name] == 1 {
			names, _ = named(name)
		}
		if names == nil {
			r.Known = false
			continue
		}
		list := make([]Right, len(names))
		for i, n := range names {
			list[i] = Right{Name: n, FreeAccount: slices.Contains(freeRights, n)}
		}
		r.Programs = append(r.Programs, ProgramRights{p.BundleID, list})
	}
	return r
}
