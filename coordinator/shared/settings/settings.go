// Package settings lets a coordinator service take its secrets from mounted
// files instead of environment variables. The operator's side of it is
// docs/RUNBOOKS.md §5, "Secrets as files".
//
//	X_FILE                  a file with the value of the setting X, for every X in fileForm
//	SETTINGS_FILES          many of them in one variable: X=<path> Y=<path>. For clusters whose
//	                        policy refuses a variable that is named like a secret, whatever it holds
//	DATABASE_BINDING_DIR    a folder with the files of the platform's postgres contract v1
//	OBJECT_STORAGE_BINDING_DIR
//	                        a folder with the files of the platform's object-storage contract v1
//	REDIS_PASSWORD_FILE     the password that goes with REDIS_URL
//	NATS_CREDENTIALS_FILE   the login that goes with NATS_URL: the password of the user named
//	                        there, or a NATS credentials file (user JWT and seed)
//
// LoadOrExit is the first thing main does after setting up its logger. It puts
// the values into the environment of the process itself, where the code reads
// them as before, so nothing else in a service has to know about files. Plain
// variables work as they always did; one that is set twice stops the service.
package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	bindingDir      = "DATABASE_BINDING_DIR"
	storageDir      = "OBJECT_STORAGE_BINDING_DIR"
	storageCA       = "BUILD_GATEWAY_S3_CA_FILE"
	redisPassword   = "REDIS_PASSWORD_FILE"
	natsCredentials = "NATS_CREDENTIALS_FILE"
	settingsFiles   = "SETTINGS_FILES"
	fileSuffix      = "_FILE"
)

// databaseSettings are the names under which services read their database
// address. antiabuse-svc has the second one.
var databaseSettings = []string{"DATABASE_URL", "AUDIT_POSTGRES_DSN"}

// storageSettings are the settings of the object store, with the file of the
// binding that each is read from. Only build-gateway has one.
var storageSettings = map[string]string{
	"BUILD_GATEWAY_S3_ENDPOINT":          "endpoint",
	"BUILD_GATEWAY_S3_REGION":            "region",
	"BUILD_GATEWAY_S3_BUCKET":            "bucket",
	"BUILD_GATEWAY_S3_PATH_STYLE":        "path-style",
	"BUILD_GATEWAY_S3_ACCESS_KEY_ID":     "access-key-id",
	"BUILD_GATEWAY_S3_SECRET_ACCESS_KEY": "secret-access-key",
}

// kind says what the value of a setting is, and so what of it Writer hides.
type kind int

const (
	secret  kind = iota // all of it
	address             // a URL: only the password in it
	servers             // URLs with a comma between them: the password, or a user without one, which is a token
	keyed               // a URL that carries an API key somewhere: all but the host
	open                // no secret, but kept in the same place as one
)

// fileForm holds every setting X that can also be given as X_FILE. A new
// setting that is named like a secret must be added here: names_test.go fails
// until it is.
var fileForm = map[string]kind{
	"ADMIN_TOKEN":                        secret,
	"AUDIT_POSTGRES_DSN":                 address,
	"BUILD_GATEWAY_DISPATCH_TOKEN":       secret,
	"BUILD_GATEWAY_PHONES_KEY":           secret,
	"BUILD_GATEWAY_PHONES_S3_ACCESS_KEY_ID": open,
	"BUILD_GATEWAY_PHONES_S3_SECRET_ACCESS_KEY": secret,
	"BUILD_GATEWAY_S3_ACCESS_KEY_ID":     open,
	"BUILD_GATEWAY_S3_SECRET_ACCESS_KEY": secret,
	"BUILD_GATEWAY_SECRETS_KEY":          secret,
	"BUILD_GATEWAY_STATIC_API_KEY":       secret,
	"BUILD_GATEWAY_STATIC_API_KEYS":      secret,
	"CASH_WEBHOOK_SECRET":                secret,
	"DATABASE_URL":                       address,
	"DEMO_GATEWAY_TOKEN":                 secret,
	"DEV_API_KEYS":                       secret,
	"GOOGLE_CLIENT_ID":                   open,
	"GOOGLE_CLIENT_SECRET":               secret,
	"GRID_TOKEN_MINT_ADDRESS":            open,
	"GSB_API_KEY":                        secret,
	"IOGRID_SERVICE_TOKEN":               secret,
	"JWT_PREVIOUS_SIGNING_SECRET":        secret,
	"JWT_SIGNING_SECRET":                 secret,
	"LOKI_BASIC_AUTH":                    secret,
	"MIMIR_BASIC_AUTH":                   secret,
	"MOONPAY_API_KEY":                    secret,
	"MOONPAY_WEBHOOK_SECRET":             secret,
	"NATS_URL":                           servers,
	"PHISHTANK_API_KEY":                  secret,
	"PHOTODNA_API_KEY":                   secret,
	"REDIS_URL":                          address,
	"SMTP_PASSWORD":                      secret,
	"SMTP_USERNAME":                      open,
	"SOLANA_RPC_URL":                     keyed,
	"STRIPE_SECRET_KEY":                  secret,
	"STRIPE_WEBHOOK_SECRET":              secret,
	"TRANSPARENCY_PUBLISH_TOKEN":         secret,
}

// bindingURL is the address that Load built from DATABASE_BINDING_DIR.
var bindingURL string

// LoadOrExit runs Load, and ends the process with the reason when it fails.
func LoadOrExit(log *slog.Logger) {
	if err := Load(); err != nil {
		log.Error("refusing to start: a setting cannot be used", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// Load reads the files that the environment names and sets the plain settings
// from them. Its errors name the setting, never a value or a path: whoever
// swaps X and X_FILE by mistake has the secret where the path should be.
func Load() error {
	if err := loadList(); err != nil {
		return err
	}
	if err := loadDatabase(); err != nil {
		return err
	}
	if err := loadStorage(); err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(fileForm))
	for _, name := range names {
		path := os.Getenv(name + fileSuffix)
		if path == "" {
			continue
		}
		if os.Getenv(name) != "" {
			return bothSet(name, name+fileSuffix)
		}
		value, err := read(name+fileSuffix, path)
		if err != nil {
			return err
		}
		if err := set(name, value); err != nil {
			return err
		}
	}
	if err := loadRedis(); err != nil {
		return err
	}
	if err := loadNATS(); err != nil {
		return err
	}
	for _, name := range names {
		hideSetting(fileForm[name], os.Getenv(name))
	}
	return nil
}

// loadList makes X_FILE=<path> of every X=<path> in SETTINGS_FILES.
func loadList() error {
	for i, entry := range strings.Fields(os.Getenv(settingsFiles)) {
		name, path, _ := strings.Cut(entry, "=")
		_, known := fileForm[name]
		name += fileSuffix
		if !known && name != redisPassword && name != natsCredentials || path == "" {
			return fmt.Errorf("%s: entry %d is not <setting>=<path> with a setting that can come from a file", settingsFiles, i+1)
		}
		if os.Getenv(name) != "" {
			return fmt.Errorf("%s is set twice: once in %s", name, settingsFiles)
		}
		if err := set(name, path); err != nil {
			return err
		}
	}
	return nil
}

func loadDatabase() error {
	dir := os.Getenv(bindingDir)
	if dir == "" {
		return nil
	}
	for _, name := range databaseSettings {
		for _, other := range []string{name, name + fileSuffix} {
			if os.Getenv(other) != "" {
				return bothSet(other, bindingDir)
			}
		}
	}
	addr, err := databaseURL(dir)
	if err != nil {
		return err
	}
	bindingURL = addr
	for _, name := range databaseSettings {
		if err := set(name, addr); err != nil {
			return err
		}
	}
	return nil
}

func loadStorage() error {
	dir := os.Getenv(storageDir)
	if dir == "" {
		return nil
	}
	for _, name := range append(slices.Sorted(maps.Keys(storageSettings)), storageCA) {
		for _, other := range []string{name, name + fileSuffix} {
			if os.Getenv(other) != "" {
				return bothSet(other, storageDir)
			}
		}
	}
	for name, file := range storageSettings {
		value, err := read(storageDir+", file "+file, filepath.Join(dir, file))
		if err != nil {
			return err
		}
		if err := set(name, value); err != nil {
			return err
		}
	}
	// Only there when the certificate of the endpoint is not publicly trusted.
	ca := filepath.Join(dir, "ca.crt")
	if _, err := os.Stat(ca); err != nil {
		return nil
	}
	return set(storageCA, ca)
}

// databaseURL builds the address from the files of the postgres contract v1.
func databaseURL(dir string) (string, error) {
	part := map[string]string{}
	for _, name := range []string{"host", "port", "database", "username", "password", "sslmode"} {
		v, err := readBinding(dir, name)
		if err != nil {
			return "", err
		}
		part[name] = v
	}
	if _, err := strconv.ParseUint(part["port"], 10, 16); err != nil {
		return "", fmt.Errorf("%s: the file port does not hold a port number", bindingDir)
	}
	query := url.Values{"sslmode": {part["sslmode"]}}
	if strings.HasPrefix(part["sslmode"], "verify-") {
		if _, err := readBinding(dir, "ca.crt"); err != nil {
			return "", err
		}
		query.Set("sslrootcert", filepath.Join(dir, "ca.crt"))
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(part["username"], part["password"]),
		Host:     net.JoinHostPort(part["host"], part["port"]),
		Path:     "/" + part["database"],
		RawPath:  "/" + strings.ReplaceAll(url.PathEscape(part["database"]), "@", "%40"), // see Misread
		RawQuery: query.Encode(),
	}
	return u.String(), nil
}

// DatabasePassword reads the password of the database binding again, for a new
// connection to addr: the platform replaces the file when it changes the
// password. ok is false when addr does not come from a binding.
func DatabasePassword(addr string) (password string, ok bool, err error) {
	if bindingURL == "" || addr != bindingURL {
		return "", false, nil
	}
	password, err = readBinding(os.Getenv(bindingDir), "password")
	if err != nil {
		return "", true, err
	}
	hideIn(":", password, "@")
	return password, true, nil
}

func loadRedis() error {
	path := os.Getenv(redisPassword)
	if path == "" {
		return nil
	}
	password, err := read(redisPassword, path)
	if err != nil {
		return err
	}
	if os.Getenv("REDIS_URL") == "" {
		return errors.New(redisPassword + " is set, but REDIS_URL is not")
	}
	u, err := url.Parse(os.Getenv("REDIS_URL"))
	if err != nil || u.Host == "" {
		return errors.New("REDIS_URL is not a valid address")
	}
	if _, has := u.User.Password(); has {
		return bothSet("a password in REDIS_URL", redisPassword)
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return set("REDIS_URL", u.String())
}

// natsUserFile is NATS_CREDENTIALS_FILE when it is a credentials file.
var natsUserFile string

// NATSUserFile returns the path of the NATS credentials file, or "". The NATS
// library reads it itself, for every new connection. A password is in NATS_URL
// after Load.
func NATSUserFile() string { return natsUserFile }

// loadNATS takes both forms in which NATS servers of the platform hand out a
// login: a password for a fixed user (a product's own instance) and a
// credentials file (accounts with signed users).
func loadNATS() error {
	path := os.Getenv(natsCredentials)
	if path == "" {
		return nil
	}
	login, err := read(natsCredentials, path)
	if err != nil {
		return err
	}
	if os.Getenv("NATS_URL") == "" {
		return errors.New(natsCredentials + " is set, but NATS_URL is not")
	}
	jwt := strings.Contains(login, "-----BEGIN NATS USER JWT-----")
	if jwt && !strings.Contains(login, "-----BEGIN USER NKEY SEED-----") {
		return errors.New(natsCredentials + ": the credentials file has no NKey seed")
	}
	servers := strings.Split(os.Getenv("NATS_URL"), ",")
	for i, one := range servers {
		u, err := url.Parse(strings.TrimSpace(one))
		if err != nil || u.Host == "" {
			return errors.New("NATS_URL is not a valid address")
		}
		if _, has := u.User.Password(); has || jwt && u.User != nil {
			return bothSet("a login in NATS_URL", natsCredentials)
		}
		if jwt {
			continue
		}
		if u.User.Username() == "" {
			return errors.New(natsCredentials + " holds a password, so NATS_URL must name its user: nats://<user>@<host>:4222")
		}
		u.User = url.UserPassword(u.User.Username(), login)
		servers[i] = strings.ReplaceAll(u.String(), ",", "%2C") // a comma separates servers
	}
	if jwt {
		natsUserFile = path
		return nil
	}
	return set("NATS_URL", strings.Join(servers, ","))
}

// read returns the content of a file without its last newline.
func read(setting, path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err // without the path
		}
		return "", fmt.Errorf("%s: the file cannot be read: %w", setting, err)
	}
	value := strings.TrimSuffix(string(b), "\n")
	if value == "" {
		return "", fmt.Errorf("%s: the file is empty", setting)
	}
	return value, nil
}

func readBinding(dir, name string) (string, error) {
	return read(bindingDir+", file "+name, filepath.Join(dir, name))
}

func set(name, value string) error {
	if err := os.Setenv(name, value); err != nil {
		return fmt.Errorf("%s: the value cannot be used: %w", name, err)
	}
	return nil
}

func bothSet(a, b string) error {
	return fmt.Errorf("%s and %s are both set: remove one of them", a, b)
}
