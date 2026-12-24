//go:build integration

package startup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nkeys"
	"github.com/redis/go-redis/v9"
)

// newSecret returns a secret and the part of it that no escaping changes. The
// part is what the tests look for in the output of a service.
func newSecret(before, after string) (value, mark string) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	mark = hex.EncodeToString(b)
	return before + mark + after, mark
}

// nasty is a password with every character that means something in an address.
func nasty() (value, mark string) { return newSecret(`p@:/?#%41 `, ` &=+,;'"\$`) }

func writeFile(t testing.TB, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// --- Postgres ---------------------------------------------------------------

// postgres is the throwaway server of scripts/go-integration.sh, made as strict
// as the platform's: it takes these logins only over TLS and with a password.
type postgres struct {
	mu         sync.Mutex
	admin      *pgx.Conn // one statement at a time
	databases  atomic.Int64
	host, port string
	ca         string
}

func sqlString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func startPostgres(t testing.TB) *postgres {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("DATABASE_URL must be the superuser of a throwaway Postgres: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	p := &postgres{admin: admin, host: admin.Config().Host, port: fmt.Sprint(admin.Config().Port)}

	ca, cert, key := serverCertificate(t, p.host)
	p.ca = ca
	p.serverFile(t, "startup-test.crt", cert)
	p.serverFile(t, "startup-test.key", key)
	var hba string
	p.scan(t, &hba, "SHOW hba_file")
	p.shell(t, `cp "`+hba+`" startup-test.hba`)
	p.serverFile(t, "startup-test.rules", `hostssl all "/^startup_" all scram-sha-256
host all "/^startup_" all reject
`)
	p.shell(t, `cat startup-test.rules startup-test.hba > "`+hba+`"`)
	t.Cleanup(func() {
		p.shell(t, `cat startup-test.hba > "`+hba+`" && rm startup-test.*`)
		for _, s := range []string{"ssl", "ssl_cert_file", "ssl_key_file"} {
			p.exec(t, "ALTER SYSTEM RESET "+s)
		}
		p.exec(t, "SELECT pg_reload_conf()")
	})
	p.exec(t, "ALTER SYSTEM SET ssl_cert_file = 'startup-test.crt'")
	p.exec(t, "ALTER SYSTEM SET ssl_key_file = 'startup-test.key'")
	p.exec(t, "ALTER SYSTEM SET ssl = on")
	p.exec(t, "SELECT pg_reload_conf()")
	eventually(t, "Postgres to turn TLS on", func() bool {
		var ssl string
		p.scan(t, &ssl, "SHOW ssl")
		return ssl == "on"
	})
	return p
}

func (p *postgres) exec(t testing.TB, sql string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.admin.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%.60s: %v", sql, err)
	}
}

func (p *postgres) scan(t testing.TB, into any, sql string, args ...any) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.admin.QueryRow(context.Background(), sql, args...).Scan(into); err != nil {
		t.Fatalf("%.60s: %v", sql, err)
	}
}

// shell runs a command where the server runs, in its data folder.
func (p *postgres) shell(t testing.TB, command string) {
	t.Helper()
	p.exec(t, "COPY (SELECT 1 WHERE false) TO PROGRAM "+sqlString(command))
}

func (p *postgres) serverFile(t testing.TB, name, content string) {
	t.Helper()
	p.exec(t, "COPY (SELECT unnest(string_to_array("+sqlString(strings.TrimSuffix(content, "\n"))+", E'\\n'))) TO PROGRAM "+
		sqlString("umask 077 && cat > "+name))
}

// login is one database with its owner, and the folder of its binding.
type login struct{ role, database, dir, mark string }

// newDatabase does what the platform does for one database: a role that owns it
// and nothing else, and the files of the postgres contract v1. No other test gets
// the same one.
func (p *postgres) newDatabase(t *testing.T, service string) *login {
	t.Helper()
	password, mark := nasty()
	name := fmt.Sprintf("startup_%s_%d", strings.ReplaceAll(service, "-", "_"), p.databases.Add(1))
	l := &login{role: name + "@role", database: name + "/db", dir: t.TempDir(), mark: mark}
	role, db := pgx.Identifier{l.role}.Sanitize(), pgx.Identifier{l.database}.Sanitize()
	p.exec(t, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
	p.exec(t, "DROP ROLE IF EXISTS "+role)
	p.exec(t, "CREATE ROLE "+role+" LOGIN PASSWORD "+sqlString(password))
	p.exec(t, "CREATE DATABASE "+db+" OWNER "+role)
	t.Cleanup(func() {
		p.exec(t, "DROP DATABASE "+db+" WITH (FORCE)")
		p.exec(t, "DROP ROLE "+role)
	})
	for file, value := range map[string]string{
		"type": "postgresql", "provider": "bp-postgres", "host": p.host, "port": p.port,
		"database": l.database, "username": l.role, "password": password,
		"sslmode": "verify-full", "ca.crt": p.ca,
	} {
		writeFile(t, l.dir, file, value)
	}
	return l
}

// connections counts the connections that a service has open with its login.
func (p *postgres) connections(t *testing.T, l *login) (n int) {
	t.Helper()
	p.scan(t, &n, `SELECT count(*) FROM pg_stat_activity a JOIN pg_stat_ssl s USING (pid)
		WHERE a.usename = $1 AND a.datname = $2 AND s.ssl`, l.role, l.database)
	return n
}

func serverCertificate(t testing.TB, host string) (ca, cert, key string) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	sign := func(tpl, parent *x509.Certificate, pub *ecdsa.PublicKey, by *ecdsa.PrivateKey) string {
		tpl.NotBefore, tpl.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
		der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, by)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}
	caKey, srvKey := newKey(), newKey()
	caCert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "startup test CA"},
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	srvCert := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}}
	if ip := net.ParseIP(host); ip != nil {
		srvCert.DNSNames, srvCert.IPAddresses = nil, []net.IP{ip}
	}
	ca = sign(caCert, caCert, &caKey.PublicKey, caKey)
	cert = sign(srvCert, caCert, &srvKey.PublicKey, caKey)
	der, err := x509.MarshalPKCS8PrivateKey(srvKey)
	if err != nil {
		t.Fatal(err)
	}
	return ca, cert, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// --- Valkey -----------------------------------------------------------------

// valkey is the server of REDIS_URL, which must be there and have no password;
// the test gives it one while it runs.
type valkey struct {
	admin        *redis.Client
	addr         string // without the password, without a database number
	passwordFile string
	mark         string
	free         chan int // the database numbers that no test uses
}

func startValkey(t testing.TB) *valkey {
	t.Helper()
	ctx := context.Background()
	raw := os.Getenv("REDIS_URL")
	opts, err := redis.ParseURL(raw)
	if raw == "" || err != nil {
		t.Fatal("REDIS_URL must be the address of a throwaway Valkey or Redis")
	}
	password, mark := nasty()
	open := redis.NewClient(opts)
	if err := open.ConfigSet(ctx, "requirepass", password).Err(); err != nil {
		t.Fatalf("set a password in Valkey: %v", err)
	}
	_ = open.Close()
	withPassword := *opts
	withPassword.Password = password
	v := &valkey{admin: redis.NewClient(&withPassword), addr: "redis://" + opts.Addr, mark: mark}
	t.Cleanup(func() {
		if err := v.admin.ConfigSet(ctx, "requirepass", "").Err(); err != nil {
			t.Errorf("take the password out of Valkey: %v", err)
		}
		_ = v.admin.Close()
	})
	v.passwordFile = writeFile(t, t.TempDir(), "password", password+"\n")
	const numbers = 16 // that Valkey has when nobody sets it; the tests' own clients use 0
	v.free = make(chan int, numbers)
	for db := 1; db < numbers; db++ {
		v.free <- db
	}
	return v
}

// number returns the number of an empty database that no other test uses until this one
// ends. It waits when all are taken, so one test must not ask twice.
func (v *valkey) number(t *testing.T) int {
	t.Helper()
	db := <-v.free
	t.Cleanup(func() { v.free <- db })
	eventually(t, "the end of whoever used the database before", func() bool { return !v.connected(t, db) })
	// In a script, because a client of ours with this number would look like the service.
	if err := v.admin.Eval(context.Background(), "redis.call('SELECT', ARGV[1]) redis.call('FLUSHDB')", nil, db).Err(); err != nil && !errors.Is(err, redis.Nil) {
		t.Fatal(err)
	}
	return db
}

// connected reports whether a client uses this database number. Valkey lets
// nobody select one without the password.
func (v *valkey) connected(t testing.TB, db int) bool {
	t.Helper()
	list, err := v.admin.ClientList(context.Background()).Result()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(list, fmt.Sprintf(" db=%d ", db))
}

// --- NATS -------------------------------------------------------------------

// startPasswordNATS starts a server with one user and a password, like a
// product's own instance on the platform.
func startPasswordNATS(t *testing.T) (b *broker, passwordFile, mark string) {
	t.Helper()
	password, mark := nasty()
	b = &broker{}
	b.start(t, &server.Options{Users: []*server.User{{Username: "product", Password: password}}})
	return b, writeFile(t, t.TempDir(), "password", password), mark
}

// broker is a NATS server; startNATS makes one that knows its users by signed
// JWTs, the other form in which the platform hands out logins.
type broker struct {
	srv      *server.Server
	operator nkeys.KeyPair
	accounts *server.MemAccResolver
}

func startNATS(t testing.TB) *broker {
	t.Helper()
	operator, err := nkeys.CreateOperator()
	if err != nil {
		t.Fatal(err)
	}
	claims := jwt.NewOperatorClaims(public(t, operator))
	b := &broker{operator: operator, accounts: &server.MemAccResolver{}}
	system, _ := b.newAccount(t, false)
	b.start(t, &server.Options{
		TrustedOperators: []*jwt.OperatorClaims{claims}, AccountResolver: b.accounts, SystemAccount: system,
	})
	return b
}

func (b *broker) start(t testing.TB, opts *server.Options) {
	t.Helper()
	opts.Host, opts.NoSigs, opts.NoLog = "127.0.0.1", true, true
	if opts.Port == 0 {
		opts.Port = server.RANDOM_PORT
	}
	opts.JetStream, opts.StoreDir = true, t.TempDir()
	srv, err := server.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	if !srv.ReadyForConnections(20 * time.Second) {
		t.Fatal("the NATS server did not start")
	}
	b.srv = srv
	t.Cleanup(srv.Shutdown)
}

func public(t testing.TB, k nkeys.KeyPair) string {
	t.Helper()
	pub, err := k.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func (b *broker) newAccount(t testing.TB, streams bool) (string, nkeys.KeyPair) {
	t.Helper()
	account, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	claims := jwt.NewAccountClaims(public(t, account))
	if streams {
		claims.Limits.JetStreamLimits = jwt.JetStreamLimits{MemoryStorage: -1, DiskStorage: -1, Streams: -1, Consumer: -1}
	}
	token, err := claims.Encode(b.operator)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.accounts.Store(claims.Subject, token); err != nil {
		t.Fatal(err)
	}
	return claims.Subject, account
}

// newUser returns the content of a credentials file, the public key by which
// the server knows the user, and the secret part of the file.
func newUser(t *testing.T, account nkeys.KeyPair, valid time.Duration) (creds, user, seed string) {
	t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	claims := jwt.NewUserClaims(public(t, kp))
	if valid > 0 {
		claims.Expires = time.Now().Add(valid).Unix()
	}
	token, err := claims.Encode(account)
	if err != nil {
		t.Fatal(err)
	}
	s, err := kp.Seed()
	if err != nil {
		t.Fatal(err)
	}
	b, err := jwt.FormatUserConfig(token, s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), claims.Subject, string(s)
}

// connected reports whether this user has a connection.
func (b *broker) connected(t *testing.T, user string) bool {
	t.Helper()
	list, err := b.srv.Connz(&server.ConnzOptions{Username: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list.Conns {
		if c.AuthorizedUser == user {
			return true
		}
	}
	return false
}

// --- small things -----------------------------------------------------------

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited 30 s for %s", what)
}

// withDatabase sets the database number of a redis:// address.
func withDatabase(addr string, db int) string {
	u, err := url.Parse(addr)
	if err != nil {
		panic(err)
	}
	u.Path = fmt.Sprintf("/%d", db)
	return u.String()
}
