package settings

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// nasty has every character that means something in a URL, in a connection
// string or in JSON.
const nasty = `p@ss:w/o?r#d%41 &=+,;'"\$[é]`

// start clears every setting the package knows and what earlier tests left in it.
func start(t *testing.T) {
	t.Helper()
	for name := range fileForm {
		t.Setenv(name, "")
		t.Setenv(name+fileSuffix, "")
	}
	for _, name := range []string{bindingDir, storageDir, storageCA, redisPassword, natsCredentials, settingsFiles} {
		t.Setenv(name, "")
	}
	for name := range storageSettings {
		t.Setenv(name, "")
	}
	bindingURL, natsUserFile = "", ""
	hidden = map[string]string{}
	replacer.Store(nil)
}

func file(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a=b")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// binding writes the files of a postgres binding; "" leaves one out.
func binding(t *testing.T, change map[string]string) string {
	t.Helper()
	parts := map[string]string{
		"type": "postgresql", "provider": "bp-postgres",
		"host": "pg-rw.data.svc.cluster.local", "port": "5432", "database": "identity",
		"username": "identity", "password": nasty, "sslmode": "require",
	}
	for name, v := range change {
		parts[name] = v
	}
	dir := t.TempDir()
	for name, v := range parts {
		if v == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mustLoad(t *testing.T) {
	t.Helper()
	if err := Load(); err != nil {
		t.Fatal(err)
	}
}

// refused checks that Load fails with a message that has all the words, and
// nothing that must stay secret.
func refused(t *testing.T, words ...string) {
	t.Helper()
	err := Load()
	if err == nil {
		t.Fatal("Load accepted it")
	}
	for _, w := range words {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the message does not name %s: %v", w, err)
		}
	}
	for _, s := range []string{nasty, "sup3r-s3cret", url.QueryEscape(nasty), url.PathEscape(nasty)} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("the message has the secret in it: %v", err)
		}
	}
}

func TestEverySettingHasAFileForm(t *testing.T) {
	for name := range fileForm {
		t.Run(name, func(t *testing.T) {
			start(t)
			t.Setenv(name+fileSuffix, file(t, "from-a-file\n"))
			mustLoad(t)
			if got := os.Getenv(name); got != "from-a-file" {
				t.Errorf("%s = %q", name, got)
			}

			start(t)
			t.Setenv(name, "sup3r-s3cret")
			t.Setenv(name+fileSuffix, file(t, "from-a-file\n"))
			refused(t, name+" and "+name+"_FILE")
			if got := os.Getenv(name); got != "sup3r-s3cret" {
				t.Errorf("a refused start changed %s to %q", name, got)
			}

			start(t)
			t.Setenv(name, "plain")
			mustLoad(t)
			if got := os.Getenv(name); got != "plain" {
				t.Errorf("the plain variable became %q", got)
			}
		})
	}
}

func TestListOfFiles(t *testing.T) {
	start(t)
	t.Setenv("REDIS_URL", "redis://cache:6379")
	t.Setenv("NATS_URL", "nats://product@nats:4222")
	t.Setenv("ADMIN_TOKEN_FILE", file(t, "alone"))
	t.Setenv(settingsFiles, "IOGRID_SERVICE_TOKEN="+file(t, "a=b\n")+
		"\n  REDIS_PASSWORD="+file(t, "one")+" NATS_CREDENTIALS="+file(t, "two")+"\n")
	mustLoad(t)
	for name, want := range map[string]string{
		"IOGRID_SERVICE_TOKEN": "a=b",
		"ADMIN_TOKEN":          "alone",
		"REDIS_URL":            "redis://:one@cache:6379",
		"NATS_URL":             "nats://product:two@nats:4222",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestListOfFilesThatCannotBeUsed(t *testing.T) {
	good := "ADMIN_TOKEN=" + file(t, "x")
	for list, want := range map[string]string{
		good + " sup3r-s3cret":                 "entry 2",
		good + " LOG_LEVEL=/x":                 "entry 2",
		good + " ADMIN_TOKEN_FILE=/x":          "entry 2",
		"IOGRID_SERVICE_TOKEN=":                "entry 1",
		"=/x":                                  "entry 1",
		good + " " + good:                      "ADMIN_TOKEN_FILE is set twice",
		"IOGRID_SERVICE_TOKEN=/sup3r-s3cret":   "IOGRID_SERVICE_TOKEN_FILE: the file cannot be read",
		"DATABASE_URL=" + file(t, "postgres:"): "DATABASE_URL and DATABASE_URL_FILE are both set",
	} {
		start(t)
		t.Setenv("DATABASE_URL", "plain")
		t.Setenv(settingsFiles, list)
		refused(t, want)
	}
}

func TestOnlyTheLastNewlineIsRemoved(t *testing.T) {
	for content, want := range map[string]string{
		"value":            "value",
		"value\n":          "value",
		"value\n\n":        "value\n",
		"value\r\n":        "value\r",
		" value \t\n":      " value \t",
		"one=a\ntwo=b\n":   "one=a\ntwo=b",
		nasty + "\n":       nasty,
		"\n leading line ": "\n leading line ",
	} {
		start(t)
		t.Setenv("ADMIN_TOKEN_FILE", file(t, content))
		mustLoad(t)
		if got := os.Getenv("ADMIN_TOKEN"); got != want {
			t.Errorf("%q became %q, want %q", content, got, want)
		}
	}
}

func TestAFileThatCannotBeUsedStopsTheService(t *testing.T) {
	closed := file(t, "sup3r-s3cret")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing":                          filepath.Join(t.TempDir(), "gone"),
		"a folder":                         t.TempDir(),
		"empty":                            file(t, ""),
		"only a newline":                   file(t, "\n"),
		"NUL in the value":                 file(t, "sup3r-s3cret\x00"),
		"the secret instead of its path":   "sup3r-s3cret",
		"the secret, with a path in it":    "/sup3r-s3cret/and/more",
		"not readable for this user":       closed,
		"a path that is not a path at all": "sup3r-s3cret\nsecond line",
	} {
		if path == closed && os.Geteuid() == 0 {
			continue // root can read it
		}
		t.Run(name, func(t *testing.T) {
			for _, setting := range []string{"IOGRID_SERVICE_TOKEN_FILE", redisPassword, natsCredentials} {
				if name == "NUL in the value" && setting != "IOGRID_SERVICE_TOKEN_FILE" {
					continue
				}
				start(t)
				t.Setenv("REDIS_URL", "redis://cache:6379")
				t.Setenv("NATS_URL", "nats://nats:4222")
				t.Setenv(setting, path)
				refused(t, strings.TrimSuffix(setting, fileSuffix))
			}
		})
	}
}

func TestDatabaseBinding(t *testing.T) {
	for name, change := range map[string]map[string]string{
		"as the platform writes it": nil,
		"special characters everywhere": {
			"username": nasty, "database": "my@db/x?y#z%20", "host": "db.example.org",
		},
		"IPv6":             {"host": "fd00::1"},
		"another password": {"password": "%2F%zz"},
	} {
		t.Run(name, func(t *testing.T) {
			start(t)
			dir := binding(t, change)
			t.Setenv(bindingDir, dir)
			mustLoad(t)
			want := func(part string) string {
				b, err := os.ReadFile(filepath.Join(dir, part))
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSuffix(string(b), "\n")
			}
			for _, setting := range databaseSettings {
				cfg, err := pgx.ParseConfig(os.Getenv(setting))
				if err != nil || Misread(os.Getenv(setting)) {
					t.Fatalf("%s: it is refused", setting)
				}
				for part, got := range map[string]string{
					"host": cfg.Host, "database": cfg.Database, "username": cfg.User, "password": cfg.Password,
				} {
					if got != want(part) {
						t.Errorf("%s: %s is %q, want %q", setting, part, got, want(part))
					}
				}
				if cfg.Port != 5432 || cfg.TLSConfig == nil || len(cfg.Fallbacks) != 0 {
					t.Errorf("%s: port %d, TLS %v, %d fallbacks", setting, cfg.Port, cfg.TLSConfig != nil, len(cfg.Fallbacks))
				}
			}
		})
	}
}

func TestDatabaseBindingThatVerifiesTheServer(t *testing.T) {
	start(t)
	t.Setenv(bindingDir, binding(t, map[string]string{"sslmode": "verify-full", "ca.crt": string(testCA(t))}))
	mustLoad(t)
	cfg, err := pgx.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if tls := cfg.TLSConfig; tls == nil || tls.InsecureSkipVerify || tls.RootCAs == nil || tls.ServerName != cfg.Host {
		t.Errorf("verify-full does not verify: %+v", cfg.TLSConfig)
	}

	for _, mode := range []string{"verify-ca", "verify-full"} {
		start(t)
		t.Setenv(bindingDir, binding(t, map[string]string{"sslmode": mode}))
		refused(t, bindingDir, "ca.crt")
	}
}

func TestDatabaseBindingThatIsNotComplete(t *testing.T) {
	for _, part := range []string{"host", "port", "database", "username", "password", "sslmode"} {
		start(t)
		t.Setenv(bindingDir, binding(t, map[string]string{part: ""}))
		refused(t, bindingDir, "file "+part)
	}
	start(t)
	t.Setenv(bindingDir, binding(t, map[string]string{"port": "sup3r-s3cret"}))
	refused(t, bindingDir, "port")
	start(t)
	t.Setenv(bindingDir, "/no/such/folder")
	refused(t, bindingDir)
}

func TestDatabaseBindingBesideAnAddress(t *testing.T) {
	for _, other := range []string{"DATABASE_URL", "DATABASE_URL_FILE", "AUDIT_POSTGRES_DSN", "AUDIT_POSTGRES_DSN_FILE"} {
		start(t)
		t.Setenv(bindingDir, binding(t, nil))
		t.Setenv(other, "postgres://u:sup3r-s3cret@h/db")
		refused(t, other, bindingDir)
	}
}

func TestObjectStorageBinding(t *testing.T) {
	parts := map[string]string{
		"type": "s3", "provider": "bp-object-bucket", "endpoint": "http://s3.data.svc.cluster.local:8333",
		"region": "us-east-1", "bucket": "builds", "path-style": "true", "access-key-id": "id-1",
		"secret-access-key": nasty, "ca.crt": string(testCA(t)),
	}
	folder := func(without string) string {
		dir := t.TempDir()
		for name, v := range parts {
			if name == without {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for _, ca := range []bool{true, false} {
		start(t)
		dir, wantCA := folder(""), ""
		if ca {
			wantCA = filepath.Join(dir, "ca.crt")
		} else {
			dir = folder("ca.crt")
		}
		t.Setenv(storageDir, dir)
		mustLoad(t)
		for setting, part := range storageSettings {
			if got := os.Getenv(setting); got != parts[part] {
				t.Errorf("%s = %q, want %q", setting, got, parts[part])
			}
		}
		if got := os.Getenv(storageCA); got != wantCA {
			t.Errorf("CA file %q, want %q", got, wantCA)
		}
		if got := write(t, "key "+nasty); got != "key "+hiddenText {
			t.Errorf("in the log: %s", got)
		}
	}
	for setting, part := range storageSettings {
		start(t)
		t.Setenv(storageDir, folder(part))
		refused(t, storageDir, "file "+part)
		start(t)
		t.Setenv(storageDir, folder(""))
		t.Setenv(setting, "sup3r-s3cret")
		refused(t, storageDir, setting, "both")
	}
}

func TestDatabasePasswordIsReadAgain(t *testing.T) {
	start(t)
	dir := binding(t, nil)
	t.Setenv(bindingDir, dir)
	mustLoad(t)
	addr := os.Getenv("DATABASE_URL")
	if pw, ok, err := DatabasePassword(addr); pw != nasty || !ok || err != nil {
		t.Fatalf("%q %v %v", pw, ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "password"), []byte("the next one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pw, ok, err := DatabasePassword(addr); pw != "the next one" || !ok || err != nil {
		t.Fatalf("after the change: %q %v %v", pw, ok, err)
	}
	if got := write(t, "the next one"); got != hiddenText {
		t.Errorf("the new password is not hidden: %s", got)
	}
	if _, ok, _ := DatabasePassword("postgres://another@address/db"); ok {
		t.Error("another address got the password of the binding")
	}
	if err := os.Remove(filepath.Join(dir, "password")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := DatabasePassword(addr); !ok || err == nil || !strings.Contains(err.Error(), bindingDir) {
		t.Errorf("without the file: %v %v", ok, err)
	}
}

func TestRedisPassword(t *testing.T) {
	for plain, user := range map[string]string{
		"redis://cache:6379/2":      "",
		"rediss://iogrid@cache:639": "iogrid",
	} {
		start(t)
		t.Setenv("REDIS_URL", plain)
		t.Setenv(redisPassword, file(t, nasty+"\n"))
		mustLoad(t)
		got, err := url.Parse(os.Getenv("REDIS_URL"))
		if err != nil {
			t.Fatal("not a URL any more")
		}
		if pw, _ := got.User.Password(); pw != nasty || got.User.Username() != user {
			t.Errorf("%s: user %q, password %q", plain, got.User.Username(), pw)
		}
		got.User = nil
		if want := strings.Replace(plain, "iogrid@", "", 1); got.String() != want {
			t.Errorf("the rest of the address is %s, want %s", got, want)
		}
	}

	for _, c := range []struct {
		addr  string
		words []string
	}{
		{"", []string{redisPassword, "REDIS_URL"}},
		{"redis://:sup3r-s3cret@cache:6379", []string{"REDIS_URL", redisPassword, "both"}},
		{"redis://:sup3r-s3cret%zz@cache:6379", []string{"REDIS_URL"}},
		{"cache:6379", []string{"REDIS_URL"}},
	} {
		start(t)
		t.Setenv("REDIS_URL", c.addr)
		t.Setenv(redisPassword, file(t, nasty))
		refused(t, c.words...)
	}
}

const natsCreds = `-----BEGIN NATS USER JWT-----
eyJ0eXAiOiJKV1QifQ.sup3r-s3cret.sig
------END NATS USER JWT------

-----BEGIN USER NKEY SEED-----
SUAsup3r-s3cret
------END USER NKEY SEED------
`

func TestNATSCredentials(t *testing.T) {
	start(t)
	path := file(t, natsCreds)
	t.Setenv("NATS_URL", "nats://a:4222,nats://b:4222")
	t.Setenv(natsCredentials, path)
	mustLoad(t)
	if NATSUserFile() != path || os.Getenv("NATS_URL") != "nats://a:4222,nats://b:4222" {
		t.Errorf("credentials file %q, address %s", NATSUserFile(), os.Getenv("NATS_URL"))
	}

	start(t)
	t.Setenv("NATS_URL", "nats://product@a:4222, nats://product@b:4222")
	t.Setenv(natsCredentials, file(t, nasty+"\n"))
	mustLoad(t)
	servers := strings.Split(os.Getenv("NATS_URL"), ",") // as the library does it
	if len(servers) != 2 || NATSUserFile() != "" {
		t.Fatalf("%d servers, credentials file %q", len(servers), NATSUserFile())
	}
	for i, host := range []string{"a:4222", "b:4222"} {
		u, err := url.Parse(servers[i])
		if err != nil {
			t.Fatal("not a URL any more")
		}
		if pw, _ := u.User.Password(); pw != nasty || u.User.Username() != "product" || u.Host != host {
			t.Errorf("server %d: user %q, password %q, host %s", i, u.User.Username(), pw, u.Host)
		}
	}
	if got := write(t, os.Getenv("NATS_URL")); got != "nats://product:[hidden]@a:4222,nats://product:[hidden]@b:4222" {
		t.Errorf("in the log: %s", got)
	}

	for name, c := range map[string]struct {
		addr, content string
		words         []string
	}{
		"no address":             {"", natsCreds, []string{natsCredentials, "NATS_URL"}},
		"password beside it":     {"nats://u:sup3r-s3cret@a:4222", natsCreds, []string{"NATS_URL", natsCredentials, "both"}},
		"token in one of many":   {"nats://a:4222,nats://sup3r-s3cret@b:4222", natsCreds, []string{"NATS_URL", natsCredentials, "both"}},
		"user beside it":         {"nats://product@a:4222", natsCreds, []string{"NATS_URL", natsCredentials, "both"}},
		"two passwords":          {"nats://u:sup3r-s3cret@a:4222", nasty, []string{"NATS_URL", natsCredentials, "both"}},
		"password without user":  {"nats://a:4222", nasty, []string{"NATS_URL", natsCredentials, "must name its user"}},
		"address that is no URL": {"nats://product@a:42x22", nasty, []string{"NATS_URL"}},
		"no seed":                {"nats://a:4222", natsCreds[:80], []string{natsCredentials, "seed"}},
	} {
		t.Run(name, func(t *testing.T) {
			start(t)
			t.Setenv("NATS_URL", c.addr)
			t.Setenv(natsCredentials, file(t, c.content))
			refused(t, c.words...)
		})
	}
}

// write sends one message through a logger like the one of package log, and
// returns the message as it came out.
func write(t *testing.T, msg string) string {
	t.Helper()
	var out bytes.Buffer
	slog.New(slog.NewJSONHandler(Writer(&out), nil)).Info("", slog.String("m", msg))
	_, m, ok := strings.Cut(out.String(), `"m":"`)
	if !ok {
		t.Fatalf("not a log line: %s", out.String())
	}
	return strings.TrimSuffix(m, "\"}\n")
}

func TestWriterHidesWhatIsSecret(t *testing.T) {
	start(t)
	t.Setenv("STRIPE_SECRET_KEY", nasty)
	t.Setenv("GSB_API_KEY", "sup3r-s3cret")
	t.Setenv("PHOTODNA_API_KEY", "sup3r-s3cret-and-longer")
	t.Setenv("SMTP_USERNAME", "sender@example.org")
	t.Setenv("ADMIN_TOKEN", "short")
	t.Setenv("DATABASE_URL", "postgres://"+url.UserPassword("iogrid-user", nasty+"2").String()+"@db/x")
	t.Setenv("NATS_URL", "nats://u:nats-password@a:4222,nats://a-nats-token@b:4222")
	t.Setenv("SOLANA_RPC_URL", "https://rpc.example.org/v2/path-key?api-key=query-key")
	mustLoad(t)

	for in, want := range map[string]string{
		"key " + nasty + ".":                   "key [hidden].",
		"escaped " + url.QueryEscape(nasty):    "escaped [hidden]",
		"in a path " + url.PathEscape(nasty):   "in a path [hidden]",
		os.Getenv("DATABASE_URL"):              "postgres://iogrid-user:[hidden]@db/x",
		"db password " + nasty + "2":           "db password [hidden]",
		`Post "https://g/?key=sup3r-s3cret"`:   `Post \"https://g/?key=[hidden]\"`,
		"sup3r-s3cret-and-longer":              hiddenText,
		os.Getenv("NATS_URL"):                  "nats://u:[hidden]@a:4222,nats://[hidden]@b:4222",
		os.Getenv("SOLANA_RPC_URL") + ": gone": "https://rpc.example.org[hidden]: gone",
		"a short one":                          "a short one",
		"sender@example.org":                   "sender@example.org",
	} {
		if got := write(t, in); got != want {
			t.Errorf("%s\n came out as %s\n want %s", in, got, want)
		}
	}
}

// The RPC address can have its API key everywhere but in the host. What is
// checked is the address itself and the error that net/http makes of it.
func TestWriterHidesTheRPCAddress(t *testing.T) {
	for _, addr := range []string{
		"http://127.0.0.1:1?api-key=S3cret-key-1",
		"http://127.0.0.1:1/?api-key=S3cret-key-1",
		"http://127.0.0.1:1?S3cret-key-1",
		"http://127.0.0.1:1/v2/S3cret-key-1",
		"http://127.0.0.1:1/S3cret-key-1/?network=devnet&k=S3cret-key-2",
		"http://127.0.0.1:1?api-key=short",
		"http://rpcuser:S3cret-key-1@127.0.0.1:1",
		"http://rpcuser:S3cret%2Fkey-1@127.0.0.1:1/",
		"http://rpcuser:short@127.0.0.1:1",
		"http://rpcuser:S3cret-key-1@127.0.0.1:1/v2/S3cret-key-2",
		"http://S3cret-key-1@127.0.0.1:1",
		"http://S3cret-key-1:@127.0.0.1:1/",
		"http://S3cret-key-1:x@127.0.0.1:1/",
		// Not percent-encoded: the first three are not valid, the others are
		// and mean something else.
		"http://rpcuser:S3cret-key-1/S3cret-key-2@127.0.0.1:1",
		"http://rpcuser:S3cret-key-1%zz@127.0.0.1:1",
		`http://rpcuser:S3cret-"key"-1 /x@127.0.0.1:1/?k=S3cret-key-2`,
		"http://rpcuser:/S3cret-key-1@127.0.0.1:1/?api-key=S3cret-key-2",
		"http://rpcuser:1/S3cret-key-1@127.0.0.1:1",
		"http://rpcuser:1?S3cret-key-1@127.0.0.1:1",
		"http://rpcuser:1#S3cret-key-1@127.0.0.1:1",
		"http://rpcuser:S3cret-key-1@S3cret-key-2/x@127.0.0.1:1",
	} {
		start(t)
		t.Setenv("SOLANA_RPC_URL", addr)
		mustLoad(t)
		client := http.Client{Timeout: time.Second}
		_, err := client.Get(addr)
		if err == nil {
			t.Fatalf("%s: somebody answers", addr)
		}
		for what, text := range map[string]string{"the address": addr, "the error": err.Error()} {
			got := write(t, text)
			for _, s := range []string{"S3cret", "short", "key-1", "key-2"} {
				if strings.Contains(got, s) {
					t.Errorf("%s: %s in the log has the secret in it: %s", addr, what, got)
					break
				}
			}
			if !Misread(addr) && !strings.Contains(got, "127.0.0.1:1") {
				t.Errorf("%s: %s in the log has lost the host: %s", addr, what, got)
			}
		}
	}
}

// On a developer's machine the password is often a word that stands in every
// other line of the log.
func TestWriterLeavesOrdinaryWordsAlone(t *testing.T) {
	for _, word := range []string{"postgres", "identity-svc", "iogrid"} {
		start(t)
		t.Setenv("DATABASE_URL", "postgres://postgres:"+word+"@db/postgres")
		t.Setenv("REDIS_URL", "redis://:"+word+"@cache:6379")
		t.Setenv("NATS_URL", "nats://"+word+":"+word+"@a:4222,nats://"+word+"@b:4222")
		t.Setenv("SOLANA_RPC_URL", "https://"+word+":short@rpc.example.org/?cluster="+word)
		mustLoad(t)
		for in, want := range map[string]string{
			word + " build store ready":                  word + " build store ready",
			"incident store wired (" + word + ")":        "incident store wired (" + word + ")",
			"user=" + word + " database=" + word:         "user=" + word + " database=" + word,
			os.Getenv("DATABASE_URL"):                    "postgres://postgres:[hidden]@db/postgres",
			os.Getenv("REDIS_URL"):                       "redis://:[hidden]@cache:6379",
			os.Getenv("NATS_URL"):                        "nats://" + word + ":[hidden]@a:4222,nats://[hidden]@b:4222",
			os.Getenv("SOLANA_RPC_URL"):                  "https://[hidden]@rpc.example.org[hidden]",
			`dial "nats://x:` + word + `@a:4222" failed`: `dial \"nats://x:[hidden]@a:4222\" failed`,
		} {
			if got := write(t, in); got != want {
				t.Errorf("%s\n came out as %s\n want %s", in, got, want)
			}
		}
	}

	start(t)
	dir := binding(t, map[string]string{"password": "postgres"})
	t.Setenv(bindingDir, dir)
	mustLoad(t)
	if _, ok, err := DatabasePassword(os.Getenv("DATABASE_URL")); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := write(t, "vpn store ready: postgres"); got != "vpn store ready: postgres" {
		t.Errorf("with a binding: %s", got)
	}
}

func TestMisreadAndHost(t *testing.T) {
	for addr, host := range map[string]string{
		"postgres://u:p@db:5432/x":              "db:5432",
		"postgres://u:p@ss@db/x":                "db",
		"postgres://u:%2Fp%3F%23%40@db/a%40b":   "db",
		"postgres://db/x?user=u":                "db",
		"redis://cache:6379/0":                  "cache:6379",
		"redis://:p@[fd00::1]:6379":             "[fd00::1]:6379",
		"https://rpc.example.org?api-key=k":     "rpc.example.org",
		"https://user:p@rpc.example.org/v2/key": "rpc.example.org",
	} {
		if Misread(addr) || Host(addr) != host {
			t.Errorf("%s: misread %v, host %q, want %q", addr, Misread(addr), Host(addr), host)
		}
	}
	for _, password := range []string{"/p", "1/p", "a/b", "?p", "1?p", "#p", "1#p", "a@b/c", "a@b?c", "a@b#c", "a@1/b", "/", "/@"} {
		for _, rest := range []string{"db:5432/x", "db", "db:1?y=z"} {
			addr := "postgres://u:" + password + "@" + rest
			if !Misread(addr) || Host(addr) != "" {
				t.Errorf("%s: misread %v, host %q", addr, Misread(addr), Host(addr))
			}
		}
	}
	if got := Host("http://u:p%zz@h"); got != "" {
		t.Errorf("host of an address that is not valid: %q", got)
	}
}

func TestWriterWithoutSecretsChangesNothing(t *testing.T) {
	start(t)
	t.Setenv("DATABASE_URL", "postgres://postgres@localhost/identity")
	t.Setenv("SOLANA_RPC_URL", "https://api.devnet.solana.com")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	mustLoad(t)
	for _, in := range []string{"store ready: postgres", "https://api.devnet.solana.com", "redis://localhost:6379/0"} {
		if got := write(t, in); got != in {
			t.Errorf("%s came out as %s", in, got)
		}
	}
}

func testCA(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
