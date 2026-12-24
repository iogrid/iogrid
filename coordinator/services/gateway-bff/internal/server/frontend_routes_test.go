package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

const (
	repository = "../../../../.."
	anyID      = "11111111-1111-4111-8111-111111111111"
)

// The two websites. A route.ts of theirs answers the browser and sends the call
// on to this service, with the same method and path (src/lib/bff-proxy.ts). A few
// call this service themselves, with the address in IOGRID_GATEWAY_BFF_URL.
var (
	exportedMethod = regexp.MustCompile(`(?m)^export async function (GET|POST|PUT|PATCH|DELETE)\b`)
	folderParam    = regexp.MustCompile(`\[[^\]]+\]`)
	comment        = regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^\s*//.*$)`)
	apiPath        = regexp.MustCompile("/api/(?:v1|customer|onboard)(?:/(?:\\$\\{[^}]*\\}|[\\w-]+))+/?")
	pathExpression = regexp.MustCompile(`\$\{[^}]*\}`)
	// A path of this service: "/status/posture", `${upstream}/api/v1/onboard/start`.
	upstreamPath = regexp.MustCompile("[\"`](?:\\$\\{[^}]*\\})?((?:/(?:\\$\\{[^}]*\\}|[\\w-]+))+)")
	// A call that names its method: browserApi().get("/api/…").
	apiCall = regexp.MustCompile("\\.(get|post|put|del)\\b(?:<[^()]*>)?\\(\\s*[\"`](/api/[^\"`?]*)")
)

func readFiles(t *testing.T, dir string, use func(path, source string)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.TrimSuffix(path, "x"), ".ts") {
			return err
		}
		source, err := os.ReadFile(path)
		use(path, comment.ReplaceAllString(string(source), ""))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEveryCallOfTheWebsitesHasARoute reads the source of web and admin: every
// path a page asks for has a route.ts, and every route.ts that sends the call on
// has a route in this service. Otherwise a page is broken with a 404.
func TestEveryCallOfTheWebsitesHasARoute(t *testing.T) {
	bff := startBFF("s3cret")
	for _, site := range []struct {
		name            string
		handlers, calls int // at least so many must be found, or the test is blind
	}{{"web", 40, 30}, {"admin", 3, 4}} {
		src := filepath.Join(repository, site.name, "src")
		handlers, sentOn, calls := chi.NewRouter(), 0, 0

		readFiles(t, filepath.Join(src, "app"), func(path, source string) {
			folder, isRoute := strings.CutSuffix(filepath.ToSlash(path), "/route.ts")
			if !isRoute {
				return
			}
			if strings.Contains(source, "IOGRID_GATEWAY_BFF_URL") {
				paths := upstreamPath.FindAllStringSubmatch(source, -1)
				if len(paths) == 0 {
					t.Errorf("%s calls gateway-bff, and this test does not see which path", path)
				}
				for _, p := range paths {
					asked := pathExpression.ReplaceAllString(p[1], anyID)
					for _, m := range exportedMethod.FindAllStringSubmatch(source, -1) {
						if !hasRoute(bff, m[1], asked) {
							t.Errorf("%s calls %s %s, and gateway-bff has no such route", path, m[1], asked)
						}
					}
				}
			}
			_, folderRoute, isAPI := strings.Cut(folder, "/src/app/api/")
			if !isAPI || strings.HasPrefix(folderRoute, "auth/") {
				return
			}
			route := "/api/" + folderParam.ReplaceAllString(folderRoute, anyID)
			for _, m := range exportedMethod.FindAllStringSubmatch(source, -1) {
				// chi wants another name for each parameter.
				pattern := folderParam.ReplaceAllStringFunc(folderRoute, func(name string) string {
					return "{" + strings.Trim(name, "[].") + "}"
				})
				handlers.MethodFunc(m[1], "/api/"+pattern, nil)
				if !strings.Contains(source, "proxyToBff(") {
					continue
				}
				sentOn++
				if !hasRoute(bff, m[1], route) {
					t.Errorf("%s sends %s %s on, and gateway-bff has no such route", path, m[1], route)
				}
			}
		})

		readFiles(t, src, func(path, source string) {
			path = filepath.ToSlash(path)
			if strings.Contains(path, "/src/app/api/") || strings.Contains(path, "/src/test/") || strings.Contains(path, "/lib/pb/") {
				return
			}
			for _, m := range apiCall.FindAllStringSubmatch(source, -1) {
				method := map[string]string{"get": "GET", "post": "POST", "put": "PUT", "del": "DELETE"}[m[1]]
				asked := pathExpression.ReplaceAllString(m[2], anyID)
				if !hasRoute(handlers, method, asked) {
					t.Errorf("%s asks for %s %s, and %s has no such route", path, method, asked, site.name)
				}
			}
			for _, asked := range apiPath.FindAllString(source, -1) {
				calls++
				asked = pathExpression.ReplaceAllString(asked, anyID)
				if !slices.ContainsFunc([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, func(method string) bool {
					return hasRoute(handlers, method, asked)
				}) {
					t.Errorf("%s asks for %s, and %s has no such route", path, asked, site.name)
				}
			}
		})
		if sentOn < site.handlers || calls < site.calls {
			t.Errorf("%s: only %d routes and %d calls found", site.name, sentOn, calls)
		}
	}
}

func hasRoute(r chi.Router, method, path string) bool {
	path = strings.TrimSuffix(path, "/")
	return r.Match(chi.NewRouteContext(), method, path) || r.Match(chi.NewRouteContext(), method, path+"/")
}
