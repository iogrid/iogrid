package demos

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/xcode"
)

// What the order gives the script; docs/contracts/demo-v1 has it for the other side.
const (
	command   = "bash demo/run.sh"
	envID     = "DEMO_ID"
	envURL    = "DEMO_URL"
	envApp    = "DEMO_APP"
	envLimit  = "DEMO_SECONDS"
	envSize   = "DEMO_SIZE"
	secretKey = "DEMO_DEVICE_KEY"
	// And these two for a phone that keeps its data (docs/contracts/phones-v1).
	envData    = "PHONE_DATA_URL"
	secretData = "PHONE_KEY"
	// And these two for the phone of its owner, which has more than one app and a home screen: see apps.go.
	envHome = "DEMO_HOME"
	envApps = "DEMO_APPS"
	appList = "app/apps.json"
	// The kit is a script and a few small programs.
	kitFiles = 1000
	kitBytes = 64 << 20
)

// appPath is where the app lies in the source of the order.
var appPath = map[string]string{builds.PlatformIOS: "app/app.zip", builds.PlatformAndroid: "app/app.apk"}

// sourceFile is a file in the source of an order beside the kit.
type sourceFile struct {
	name string
	size int64
	open func() (io.ReadCloser, error)
}

// kitFile is a file of the program for the device.
type kitFile struct {
	name string
	run  bool // may be executed
	body []byte
}

// readKit reads the tar.gz with the program of the device.
func readKit(raw []byte) ([]kitFile, error) {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("it is no tar.gz: %w", err)
	}
	var files []kitFile
	total := 0
	for t := tar.NewReader(io.LimitReader(z, kitBytes+(1<<20))); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		name := path.Clean(h.Name)
		if h.Typeflag != tar.TypeReg || path.IsAbs(name) || name == "." || name == ".." || strings.HasPrefix(name, "../") {
			return nil, fmt.Errorf("%q is not a plain file inside of it", h.Name)
		}
		body, err := io.ReadAll(t)
		if err != nil {
			return nil, err
		}
		total += len(body)
		files = append(files, kitFile{name: name, run: h.FileInfo().Mode()&0o100 != 0, body: body})
		if total > kitBytes || len(files) > kitFiles {
			return nil, fmt.Errorf("it is larger than %d MB or has more than %d files", kitBytes>>20, kitFiles)
		}
	}
	if !slices.ContainsFunc(files, func(f kitFile) bool { return f.name == "run.sh" }) {
		return nil, errors.New("there is no run.sh at its top")
	}
	return files, nil
}

// packKit makes the first part of the source of every order, see writeSource. Packed the kit has
// less than half its size, and the Mac fetches it over the line of a home while its customer waits.
func packKit(kit []kitFile) ([]byte, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	t := tar.NewWriter(z)
	for _, f := range kit {
		mode := int64(0o644)
		if f.run {
			mode = 0o755
		}
		if err := putFile(t, "demo/"+f.name, mode, int64(len(f.body)), bytes.NewReader(f.body)); err != nil {
			return nil, err
		}
	}
	// Not t.Close: that writes the end of the archive, and the apps come behind this.
	err := errors.Join(t.Flush(), z.Close())
	return b.Bytes(), err
}

func putFile(t *tar.Writer, name string, mode, size int64, body io.Reader) error {
	if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: mode, Size: size, Format: tar.FormatPAX}); err != nil {
		return err
	}
	n, err := io.Copy(t, body)
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// writeSource writes the source of an order: the kit of packKit, and what the phone shall have. They are
// two gzip members one behind the other, which is one tar.gz for every reader (RFC 1952, 2.2). The same
// input always gives the same bytes, because the checksum has to be known before the first of
// them is sent, and a second try has to send the same.
func writeSource(w io.Writer, kit []byte, files []sourceFile) error {
	if _, err := w.Write(kit); err != nil {
		return err
	}
	z, err := gzip.NewWriterLevel(w, gzip.NoCompression) // an app is a zip already
	if err != nil {
		return err
	}
	t := tar.NewWriter(z)
	for _, f := range files {
		body, err := f.open()
		if err != nil {
			return err
		}
		err = putFile(t, f.name, 0o644, f.size, body)
		_ = body.Close()
		if err != nil {
			return err
		}
	}
	return errors.Join(t.Close(), z.Close())
}

// claimed is a demo that this pod makes the order for.
type claimed struct {
	id, link, workspace, user, key, build, artifact, platform, order, dataURL, phone string
	size                                                                             Size
	sized                                                                            bool // see Size.On
	// apps are those of the phone of its owner, which may be none. With nil it is a demo: it shows the app of its link, and nothing else of
	// the phone.
	apps []listedApp
}

// turn is the place of a demo d in the line: the makers take turns. Those of one workspace are one
// maker, and one person is it in all his workspaces: nobody gets more turns by making more of them.
// round is how many demos of its own maker go before it, and served when that one last had an
// order, within a day. An order without a source counts from when it was tried last.
// So a new visitor waits for one demo of each other customer. With the oldest first, customers
// whose apps never show a picture keep the only place for a quarter of an hour each time. claim
// and the place that the page shows sort by the same.
const turn = `LATERAL (SELECT
    (SELECT count(*) FROM build_gateway_demos o WHERE (o.workspace_id = d.workspace_id OR o.person = d.person)
        AND o.status <> 'ended' AND o.order_id IS NULL AND (o.refused_at, o.created_at, o.id) < (d.refused_at, d.created_at, d.id)) AS round,
    (SELECT COALESCE(max(COALESCE(o.ordered_at, o.claimed_until)), '-infinity') FROM build_gateway_demos o WHERE (o.workspace_id = d.workspace_id OR o.person = d.person)
        AND o.order_id IS NOT NULL AND o.created_at > now() - interval '1 day') AS served) t`

// stuck holds for a demo whose order waits for a Mac that is not connected. It is before nobody in the line: it takes no place on
// a Mac that is there. When its Mac comes, more phones than Limits.Orders may run for a while; no other one begins then.
const stuck = `none_can AND status = 'waiting'`

// claim takes the next demo that may have an order and has none, or whose order never
// got its source because a pod was stopped. One whose order was refused, because its maker
// has too many builds, goes behind all that were not: it must not hold up the
// demos of others. And whoever is not here keeps his place, while others go first: no Mac works for
// a visitor who may not come back. ok is false when there is none.
func (s *Service) claim(ctx context.Context) (c claimed, ok bool, err error) {
	err = s.oneAtATime(ctx, func(tx pgx.Tx) error {
		var busy int
		var owned bool
		if err := tx.QueryRow(ctx, `
SELECT count(*) FROM build_gateway_demos
 WHERE status <> 'ended' AND NOT (`+stuck+`) AND (order_id IS NOT NULL OR claimed_until > now())
    OR status = 'ended' AND NOT order_done AND order_id IS NOT NULL`).Scan(&busy); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
SELECT d.id, d.link_id, d.workspace_id, `+orderer+`, `+payer+`, l.build_id, l.artifact, l.platform, COALESCE(d.order_id, ''), d.data_url, d.phone_id, d.size, d.sized, d.apps, l.owned
  FROM build_gateway_demos d JOIN build_gateway_demo_links l ON l.id = d.link_id, `+turn+`
 WHERE d.status = 'waiting' AND d.ordered_at IS NULL AND d.claimed_until < now()
   AND (d.order_id IS NOT NULL OR $1 AND d.viewer_seen_at + $2::interval > now())
 ORDER BY d.order_id IS NULL, d.refused_at, t.round, t.served, d.created_at, d.id LIMIT 1`, busy < s.limits.Orders, s.limits.Lease).
			Scan(&c.id, &c.link, &c.workspace, &c.user, &c.key, &c.build, &c.artifact, &c.platform, &c.order, &c.dataURL, &c.phone, &c.size, &c.sized, &c.apps, &owned)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ok = true
		if owned && c.order == "" { // a second try has to send what the first one said
			if c.apps, err = s.wholePhone(ctx, tx, c.link, c.platform); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE build_gateway_demos SET claimed_until = now() + $2::interval, apps = $3 WHERE id = $1`, c.id, s.limits.claim, orNull(c.apps))
		return err
	})
	return c, ok, err
}

// order makes the order of a demo and sends its source. After an error it is tried again,
// by whichever pod comes first; a Refusal ends the demo.
func (s *Service) order(ctx context.Context, c claimed) error {
	kit := s.kits[c.platform]
	if kit == nil {
		return ErrOff
	}
	files, err := s.filesOf(ctx, c)
	if err != nil {
		return err
	}
	if c.order == "" {
		if c.order, err = s.submit(ctx, c); err != nil || c.order == "" {
			return err
		}
	}
	sum := sha256.New()
	n := counter{Writer: sum}
	if err := writeSource(&n, kit, files); err != nil {
		return err
	}
	r, w := io.Pipe()
	go func() { w.CloseWithError(writeSource(w, kit, files)) }()
	_, err = s.builds.PutDemoSource(ctx, c.workspace, c.order, hex.EncodeToString(sum.Sum(nil)), n.n, r)
	_ = r.CloseWithError(io.ErrClosedPipe) // whatever was not read
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE build_gateway_demos SET ordered_at = COALESCE(ordered_at, now()) WHERE id = $1`, c.id)
	return err
}

// filesOf are the files of an order beside the kit: the app of a link, or the apps of the phone of its owner and their list.
func (s *Service) filesOf(ctx context.Context, c claimed) ([]sourceFile, error) {
	app := func(build, artifact, at string) (sourceFile, error) {
		b, err := s.builds.Get(ctx, c.workspace, build)
		if err != nil {
			return sourceFile{}, err
		}
		i := slices.IndexFunc(b.Artifacts, func(a builds.Artifact) bool { return a.Name == artifact })
		if i < 0 {
			return sourceFile{}, ErrAppGone
		}
		return sourceFile{name: at, size: b.Artifacts[i].SizeBytes, open: func() (io.ReadCloser, error) {
			_, f, err := s.builds.OpenResult(ctx, c.workspace, build, artifact)
			if errors.Is(err, builds.ErrNoSuchFile) {
				return nil, ErrAppGone
			}
			return f, err
		}}, nil
	}
	// Without an app and not whole: it was made when phones of its platform were, and they are not any more. No build is called "", which ends it.
	if c.apps == nil {
		f, err := app(c.build, c.artifact, appPath[c.platform])
		return []sourceFile{f}, err
	}
	type entry struct {
		File string `json:"file"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	var files []sourceFile
	list := []entry{} // without any app it is there too, and empty
	for i, a := range c.apps {
		f, err := app(a.Build, a.Artifact, pathOf(c.platform, i))
		if err != nil {
			return nil, goneIs(a, err)
		}
		open := f.open
		f.open = func() (io.ReadCloser, error) {
			r, err := open()
			return r, goneIs(a, err)
		}
		files, list = append(files, f), append(list, entry{File: f.name, ID: a.AppID, Name: a.App})
	}
	body, err := json.Marshal(list)
	return append(files, sourceFile{name: appList, size: int64(len(body)), open: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}}), err
}

// pathOf is where the app number i of the phone of its owner lies in the source.
func pathOf(platform string, i int) string {
	return fmt.Sprintf("app/%d%s", i+1, path.Ext(appPath[platform]))
}

type counter struct {
	io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.Writer.Write(p)
	c.n += int64(n)
	return n, err
}

// orderer is for whom an order is made: a Mac of his own costs him nothing and earns him nothing (builds.Build.orderedBy). That
// is the maker of the link, and for a phone of a workspace whoever has opened it. Without a user person is the workspace.
const orderer = `CASE WHEN l.owned AND d.person <> d.workspace_id THEN d.person ELSE l.made_by END`

// payer is the key whose limits the orders of a link count for, by the name that billing-svc
// knows: the one the link was made with. Links from before their orders took credit have none.
const payer = `COALESCE(NULLIF(l.made_with, ''), 'demo-links:' || l.workspace_id)`

// submit makes the build that is the machine of the demo. It returns "" if the demo has
// ended meanwhile. The maker of the link pays for it, by the way of every build.
//
// The version of Xcode is ours, not that of the app: an order for one that no trusted Mac has
// would wait half an hour for it, with the place that others wait for. The program of the device
// was tried with each that we take (xcode.ForNone).
func (s *Service) submit(ctx context.Context, c claimed) (string, error) {
	key, hash := newKey()
	version := xcode.DefaultVersion
	if c.platform != builds.PlatformIOS {
		version = ""
	}
	env := map[string]string{
		envID: c.id, envURL: s.deviceURL + "/v1/demos/" + c.id + "/device", envApp: appPath[c.platform],
		envLimit: strconv.Itoa(builds.NoTimeLimit), envSize: string(c.size.On(c.platform, c.sized)),
	}
	if c.apps != nil { // without any app envApp still says which kind of phone it is
		env[envApp], env[envApps], env[envHome] = pathOf(c.platform, 0), appList, "1"
	}
	secrets := map[string]string{secretKey: key}
	var dataHash []byte
	if c.dataURL != "" {
		env[envData] = c.dataURL
		secrets[secretData], dataHash = newKey()
	}
	b, err := s.builds.Submit(ctx, c.workspace, c.user, "", builds.SubmitRequest{
		Platform: c.platform, Source: builds.SourceUpload, BuildCommand: command, XcodeVersion: version, DemoID: c.id, APIKey: c.key, PhoneID: c.phone,
		EnvVars:       env,
		Secrets:       secrets,
		ArtifactPaths: []string{},
		TimeoutSecs:   builds.NoTimeLimit,
	})
	if err != nil {
		return "", err
	}
	// Before the source is sent. If this pod is stopped here, the order waits for a source
	// that never comes, and ends without any cost.
	tag, err := s.pool.Exec(ctx, `
UPDATE build_gateway_demos SET order_id = $2, device_key_sha256 = $3, data_key_sha256 = $4 WHERE id = $1 AND status <> 'ended' AND order_id IS NULL`, c.id, b.ID, hash, dataHash)
	if err == nil && tag.RowsAffected() == 1 {
		s.log.Info("demo ordered", slog.String("demo_id", c.id), slog.String("build_id", b.ID))
		return b.ID, nil
	}
	if _, cancelErr := s.builds.Cancel(ctx, c.workspace, b.ID, "the demo is over"); cancelErr != nil {
		err = errors.Join(err, cancelErr)
	}
	return "", err
}
