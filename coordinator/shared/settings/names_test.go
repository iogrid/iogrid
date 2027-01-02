package settings

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// services is where the code of the coordinator services lies, seen from here.
const services = "../../services"

// noSecret has the settings that are only named like a secret.
var noSecret = map[string]string{
	"ACCESS_TOKEN_TTL":              "a duration",
	"AUTHED_BURST":                  "a number",
	"AUTHED_RATE_PER_SEC":           "a number",
	"BUILD_GATEWAY_STATIC_USER":     "the id of a user",
	"DEMO_DEVICE_KEY":               "no setting: the name under which an order carries it, sealed",
	"GRID_TOKEN_PROGRAM_ID":         "a public address",
	"IOGRID_NOTICE_TOKEN_PATH":      "a file already",
	"IOGRID_PAYOUT_KEY_PATH":        "a file already",
	"IOGRID_PRIVATE_BETA":           "a switch",
	"JWT_KEYPAIR_AUTOGEN":           "a switch",
	"JWT_KEY_ID":                    "the public name of a key",
	"JWT_PRIVATE_KEY_PATH":          "a file already",
	"JWT_PUBLIC_KEY_PATH":           "a file already",
	"JWT_VERIFIER_PUBLIC_KEY_PATHS": "public keys",
	"PHONE_KEY":                     "no setting: the name under which an order carries it, sealed",
	"PROGRAM_GATEWAY_DIRECT_KEYS":   "a folder of files already",
	"REFRESH_TOKEN_TTL":             "a duration",
	"SERVER_PUBLIC_KEY_B64":         "a public key",
	"SIGN_IN_HELP_FIND_PASS_KEYS":   "public keys",
	"TLS_KEY_PATH":                  "a file already",
	"USER_ROLE_ADMIN":               "no setting: a value of an enum",
	"USER_ROLE_PROVIDER":            "no setting: a value of an enum",
	"VPN_KEY_PATH":                  "a file already",
	"VPN_WAY_PASS_KEYS":             "the address of public keys",
}

var (
	settingName = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)+$`)
	secretName  = regexp.MustCompile(`SECRET|TOKEN|PASS|KEY|CREDENTIAL|AUTH|DSN|USER|LOGIN|SEED|MNEMONIC|PRIVATE|SALT|DATABASE_URL|REDIS_URL|NATS_URL|RPC_URL`)
	envTag      = regexp.MustCompile(`env:"([A-Z0-9_]+)`)
)

// Every name of a setting in the code is a string or an env tag. One that is
// named like a secret must have a file form, or a reason why it is none.
func TestEverySecretInTheCodeHasAFileForm(t *testing.T) {
	seen := map[string]bool{}
	files := 0
	for _, root := range []string{services, ".."} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path == filepath.Join("..", "settings") {
				return filepath.SkipDir
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			files++
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				if tag := envTag.FindStringSubmatch(s); tag != nil {
					s = tag[1]
				}
				if !settingName.MatchString(s) || !secretName.MatchString(s) {
					return true
				}
				seen[s] = true
				s = strings.TrimSuffix(s, fileSuffix)
				if _, ok := fileForm[s]; !ok && noSecret[s] == "" {
					t.Errorf("%s reads %s: add it to fileForm in settings.go, or to noSecret here with the reason", path, s)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 || !seen["IOGRID_SERVICE_TOKEN"] || !seen["GOOGLE_CLIENT_SECRET"] {
		t.Fatalf("the search does not work: %d files, %d names", files, len(seen))
	}
	for name := range noSecret {
		if !seen[name] {
			t.Errorf("%s is in noSecret, but nothing reads it", name)
		}
	}
	for name := range fileForm {
		if secretName.MatchString(name) && !seen[name] {
			t.Errorf("%s is in fileForm, but nothing reads it", name)
		}
	}
}

// withoutFiles has the programs that need no file, with all that they read from their environment.
// image-roller may change the workloads, so it has no package of ours or of others that it can do
// without. A setting that is not named here has to come through LoadOrExit.
var withoutFiles = map[string][]string{
	"image-roller": {"IOGRID_KUBERNETES_DIR", "KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT", "POD_IMAGE", "POD_NAME"},
}

var (
	environment = regexp.MustCompile(`\b(?:os|syscall)\.(?:Getenv|LookupEnv|Environ|ExpandEnv)\b`)
	oneSetting  = regexp.MustCompile(`\bos\.Getenv\("([A-Z0-9_]+)"\)`)
)

func TestProgramsWithoutFiles(t *testing.T) {
	for service, names := range withoutFiles {
		seen := map[string]bool{}
		err := filepath.WalkDir(filepath.Join(services, service), func(path string, d fs.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			plain := oneSetting.FindAllSubmatch(src, -1)
			if len(plain) != len(environment.FindAll(src, -1)) {
				t.Errorf("%s reads its environment in another way than os.Getenv(\"NAME\")", path)
			}
			for _, name := range plain {
				seen[string(name[1])] = true
				if !slices.Contains(names, string(name[1])) {
					t.Errorf("%s reads %s: %s needs settings.LoadOrExit(logger) now", path, name[1], service)
				}
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) < len(names) {
			t.Errorf("%s reads only %v of %v", service, seen, names)
		}
	}
}

// Without this call a service would ignore the files without a word.
func TestEveryServiceLoadsTheFilesFirst(t *testing.T) {
	mains, err := filepath.Glob(services + "/*/cmd/*/main.go")
	if err != nil || len(mains) < 12 {
		t.Fatalf("found only %v (%v)", mains, err)
	}
	first := regexp.MustCompile(`func main\(\) \{\n\tlogger := \w+\.Setup\(serviceName\)\n\tsettings\.LoadOrExit\(logger\)\n`)
	for _, path := range mains {
		if _, ok := withoutFiles[strings.Split(filepath.ToSlash(path), "/")[3]]; ok {
			continue // see TestProgramsWithoutFiles
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !first.Match(src) {
			t.Errorf("%s: main must begin with the logger and settings.LoadOrExit(logger)", path)
		}
	}
}

// A login file is only used by package natsconn, and a stream has one definition:
// a service with its own took the subjects of the others out of it.
func TestEveryNATSConnectionGoesThroughNatsconn(t *testing.T) {
	err := filepath.WalkDir(services, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		for _, own := range []string{"nats.Connect(", "natsconn.Connect(", "StreamConfig{", "DeleteStream("} {
			if err == nil && strings.Contains(string(src), own) {
				t.Errorf("%s has %s: use natsconn.Open and the streams of natsconn", path, own)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
