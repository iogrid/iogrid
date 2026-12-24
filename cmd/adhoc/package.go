package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Whoever signs unpacks the package beside a key, so it holds nothing that programs read in
// different ways: plain files with plain names, and no more than an app can be.
const (
	mostFiles = 100_000   // and folders
	mostBytes = 500 << 20 // unpacked
)

var (
	plainName  = regexp.MustCompile(`^[A-Za-z0-9_ .@+~(),=-]+$`)
	commitForm = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// packed is the time of every file in the package. A zip knows none before 1980, and the
	// signed app becomes one.
	packed = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
)

// built is an app out of an archive, while it is looked through and packed.
type built struct {
	files      fs.FS
	name       string // Example.app
	seen       map[string]bool
	programs   map[string]bool // their paths
	parts      []string        // the folders with an identifier of their own: the app and its extensions
	count      int
	bytes      int64
	frameworks int // that carry the signature of their maker
}

func (p *program) pack(args []string) (err error) {
	flags := flag.NewFlagSet("package", flag.ContinueOnError)
	results, commit, out := flags.String("results", "", ""), flags.String("commit", "", ""), flags.String("out", "", "")
	if err := parse(flags, args, "results", "commit", "out"); err != nil {
		return err
	}
	if !commitForm.MatchString(*commit) {
		return wrongCall{errors.New("--commit is the full commit that was built: 40 digits and small letters a to f")}
	}
	if _, err := os.Lstat(*out); !errors.Is(err, fs.ErrNotExist) {
		return wrongCall{errors.New("the folder of --out is there already. A new one holds nothing of an earlier package")}
	}
	if inGit(*out) { // the profiles come to lie beside the package
		return wrongCall{errors.New("--out" + isInGit)}
	}
	archive, err := findArchive(*results)
	if err != nil {
		return err
	}
	app, done, err := openApp(archive)
	if err != nil {
		return err
	}
	defer done()

	// Under another name until it is whole.
	work, err := os.MkdirTemp(filepath.Dir(filepath.Clean(*out)), ".adhoc-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(work)
		}
	}()
	if err := app.writeTo(filepath.Join(work, "App.tar.gz")); err != nil {
		return err
	}
	parts, err := app.entitlements(filepath.Dir(archive), work)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "COMMIT"), []byte(*commit+"\n"), 0o644); err != nil {
		return err
	}
	sum, err := writeSums(work)
	if err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(work, 0o755), os.Rename(work, *out)); err != nil {
		return err
	}

	p.say("app: %s", parts[0].id)
	p.say("extensions: %d", len(parts)-1)
	for _, part := range parts[1:] {
		p.say("  %s", part.id)
	}
	for _, part := range parts {
		p.say("entitlements of %s: %s", part.id, strings.Join(slices.Sorted(maps.Keys(part.rights)), " "))
		if _, there := part.rights[ofTheTeam]; !there {
			p.say("  whoever signs has to add %s", ofTheTeam)
		}
	}
	p.say("files: %d, programs: %d", app.count, len(app.programs))
	p.say("for an iPhone: yes, signed already: no")
	if app.frameworks > 0 {
		p.say("frameworks with the signature of their maker, which has to be replaced: %d", app.frameworks)
	}
	p.say("commit: %s", *commit)
	p.say("SHA-256 of App.tar.gz: %s", sum)
	return nil
}

// findArchive returns the one .xcarchive, or .xcarchive.zip, in dir.
func findArchive(dir string) (string, error) {
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "__MACOSX":
			return fs.SkipDir
		case d.IsDir() && strings.HasSuffix(filepath.Clean(p), ".xcarchive"):
			found = append(found, p)
			return fs.SkipDir
		case d.Type().IsRegular() && strings.HasSuffix(p, ".xcarchive.zip"):
			found = append(found, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(found) != 1 {
		return "", fmt.Errorf("there are %d .xcarchive in the results, and it has to be one. A simulator build makes none: build with xcodebuild archive and CODE_SIGNING_ALLOWED=NO", len(found))
	}
	return found[0], nil
}

// openApp opens the only app of an archive.
func openApp(archive string) (_ *built, _ func(), err error) {
	var files fs.FS
	done := func() {}
	defer func() {
		if err != nil {
			done()
		}
	}()
	place := "Products/Applications"
	if strings.HasSuffix(archive, ".zip") {
		z, err := zip.OpenReader(archive)
		if err != nil {
			return nil, nil, fmt.Errorf("the archive cannot be read: %w", err)
		}
		files, done = z, func() { _ = z.Close() }
		// As an fs.FS it leaves out what has no proper path, or bends it into one.
		for _, f := range z.File {
			if !fs.ValidPath(strings.TrimSuffix(f.Name, "/")) || strings.Contains(f.Name, `\`) {
				return nil, nil, errors.New("the archive holds a file that would be written outside of it")
			}
		}
		place = "*.xcarchive/" + place
	} else {
		root, err := os.OpenRoot(archive)
		if err != nil {
			return nil, nil, err
		}
		files, done = root.FS(), func() { _ = root.Close() }
	}
	apps, err := fs.Glob(files, place+"/*")
	if err != nil {
		return nil, nil, err
	}
	if len(apps) != 1 || !strings.HasSuffix(apps[0], ".app") {
		return nil, nil, errors.New("there is not exactly one app in the archive")
	}
	if info, err := fs.Lstat(files, apps[0]); err != nil || !info.IsDir() {
		return nil, nil, errors.New("the app in the archive is no folder")
	}
	files, err = fs.Sub(files, apps[0])
	if err != nil {
		return nil, nil, err
	}
	return &built{files: files, name: path.Base(apps[0]), seen: map[string]bool{}, programs: map[string]bool{}}, done, nil
}

// writeTo looks at every file and packs it in the same step. The same app always becomes the
// same bytes: the order is that of the names, and time, owner and rights are our own.
func (b *built) writeTo(target string) error {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	err = fs.WalkDir(b.files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("the archive cannot be read: %w", err)
		}
		content, err := b.look(p, d)
		if err != nil {
			return err
		}
		h := &tar.Header{Typeflag: tar.TypeReg, Name: path.Join(b.name, p), Size: int64(len(content)), Mode: 0o644, ModTime: packed}
		if d.IsDir() {
			h.Typeflag, h.Name, h.Mode = tar.TypeDir, h.Name+"/", 0o755
		} else if b.programs[p] {
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err = tw.Write(content)
		return err
	})
	return errors.Join(err, tw.Close(), zw.Close(), f.Close())
}

var errTooMuch = fmt.Errorf("the app has more than %d files and folders or %d MB", mostFiles, mostBytes>>20)

// look refuses what cannot be signed, or is signed, and returns the content of a file.
func (b *built) look(p string, d fs.DirEntry) ([]byte, error) {
	base := path.Base(path.Join(b.name, p))
	if !plainName.MatchString(base) || strings.HasPrefix(base, "-") {
		return nil, fmt.Errorf("%.200q has a name with other signs than letters, digits, spaces and . _ @ + ~ ( ) , = -", p)
	}
	low := strings.ToLower(p)
	if b.seen[low] {
		return nil, fmt.Errorf("two files are called %.200q for a Mac", p)
	}
	b.seen[low] = true
	if len(b.seen) > mostFiles {
		return nil, errTooMuch
	}
	inFramework := strings.Contains(p, ".framework/")
	if base == "_CodeSignature" && !inFramework || strings.HasSuffix(base, ".mobileprovision") {
		return nil, fmt.Errorf("the app is signed already: it has %.200q", p)
	}
	if d.IsDir() {
		switch {
		case p == "." || strings.HasSuffix(p, ".appex"):
			b.parts = append(b.parts, p)
		case strings.HasSuffix(p, ".app"):
			return nil, fmt.Errorf("%.200q is an app inside of the app; this is not supported", p)
		}
		return nil, nil
	}
	if !d.Type().IsRegular() {
		return nil, fmt.Errorf("%.200q is a link or something else that is no plain file", p)
	}
	content, err := b.read(p)
	if err != nil {
		return nil, err
	}
	is, signed, err := readProgram(content)
	if err != nil {
		return nil, fmt.Errorf("%.200q %w", p, err)
	}
	if is {
		b.programs[p] = true
	}
	if signed && !inFramework {
		return nil, fmt.Errorf("the app is signed already: %.200q has a signature", p)
	}
	if signed {
		b.frameworks++
	}
	return content, nil
}

// read returns a file. It believes no size that the archive names.
func (b *built) read(p string) ([]byte, error) {
	f, err := b.files.Open(p)
	if err != nil {
		return nil, fmt.Errorf("the archive cannot be read: %w", err)
	}
	defer func() { _ = f.Close() }()
	content, err := io.ReadAll(io.LimitReader(f, mostBytes-b.bytes+1))
	if err != nil {
		return nil, fmt.Errorf("the archive cannot be read: %w", err)
	}
	b.count, b.bytes = b.count+1, b.bytes+int64(len(content))
	if b.bytes > mostBytes {
		return nil, errTooMuch
	}
	return content, nil
}

// readProgram reports whether raw is a program (Mach-O), and whether it is signed. One that is
// not for the processor and the system of an iPhone is an error.
func readProgram(raw []byte) (is, signed bool, err error) {
	const (
		one32, one64            = 0xfeedface, 0xfeedfacf
		many, many64            = 0xcafebabe, 0xcafebabf
		arm64                   = 0x0100000c
		cmdSignature            = 0x1d
		cmdOldIPhone            = 0x25
		cmdPlatform             = 0x32
		iPhone, iPhoneSimulator = 2, 7
	)
	if len(raw) < 4 {
		return false, false, nil
	}
	little, big := binary.LittleEndian.Uint32, binary.BigEndian.Uint32
	switch {
	case little(raw) == one64:
	case big(raw) == many || big(raw) == many64:
		return true, false, errors.New("holds programs for several processors; one for an iPhone holds one")
	case little(raw) == one32 || big(raw) == one32 || big(raw) == one64:
		return true, false, errors.New("is a program for another processor than that of an iPhone")
	default:
		return false, false, nil
	}
	damaged := errors.New("is a damaged program")
	if len(raw) < 32 {
		return true, false, damaged
	}
	if little(raw[4:]) != arm64 {
		return true, false, errors.New("is a program for another processor than that of an iPhone")
	}
	platform := uint32(0)
	rest := raw[32:]
	for range little(raw[16:]) {
		if len(rest) < 8 {
			return true, false, damaged
		}
		command, size := little(rest), little(rest[4:])
		if size < 8 || uint64(size) > uint64(len(rest)) {
			return true, false, damaged
		}
		switch command {
		case cmdSignature:
			signed = true
		case cmdOldIPhone:
			platform = iPhone
		case cmdPlatform:
			if size < 12 {
				return true, false, damaged
			}
			platform = little(rest[8:])
		}
		rest = rest[size:]
	}
	switch platform {
	case iPhone:
		return true, signed, nil
	case iPhoneSimulator:
		return true, false, errors.New("is built for the simulator and starts on no iPhone")
	}
	return true, false, errors.New("is not built for an iPhone")
}

// identity is a part of the app and what its entitlements ask for.
type identity struct {
	id     string
	rights map[string]value
}

// entitlements copies the file of the app and of each extension from beside the archive, and
// returns whose they are, that of the app first.
func (b *built) entitlements(from, to string) ([]identity, error) {
	var found []identity
	var used []string
	team := ""
	for _, part := range b.parts {
		raw, err := fs.ReadFile(b.files, path.Join(part, "Info.plist"))
		if err != nil {
			return nil, fmt.Errorf("%q has no Info.plist", path.Join(b.name, part))
		}
		info, err := readInfo(raw)
		if err != nil {
			return nil, fmt.Errorf("%q: Info.plist %w", path.Join(b.name, part), err)
		}
		id, program := info["CFBundleIdentifier"], info["CFBundleExecutable"]
		if !identifierForm.MatchString(id) || slices.ContainsFunc(found, func(o identity) bool { return o.id == id }) {
			return nil, fmt.Errorf("%q has no identifier of its own", path.Join(b.name, part))
		}
		if !b.programs[path.Join(part, program)] {
			return nil, fmt.Errorf("%s: the program that its Info.plist names is not there", id)
		}

		name := "App"
		if part != "." {
			name = strings.TrimSuffix(path.Base(part), ".appex")
		}
		if slices.Contains(used, name) {
			return nil, fmt.Errorf("%s: another part has the name %s, too", id, name)
		}
		used = append(used, name)
		file := name + ".entitlements"
		content, err := readBeside(filepath.Join(from, file))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: there is no %s beside the archive. Each part needs one, at least with its %s", id, file, ownIdentifier)
		}
		if err != nil {
			return nil, fmt.Errorf("%s %w", file, err)
		}
		rights, err := readEntitlements(content)
		if err != nil {
			return nil, fmt.Errorf("%s %w", file, err)
		}
		found = append(found, identity{id, rights})
		of, err := checkRights(rights, id, found[0].id)
		if err != nil {
			return nil, fmt.Errorf("%s %w", file, err)
		}
		if team == "" {
			team = of
		}
		if of != team {
			return nil, fmt.Errorf("%s is of another team than App.entitlements", file)
		}
		if err := os.WriteFile(filepath.Join(to, file), content, 0o644); err != nil {
			return nil, err
		}
	}
	// A file for a part that is not there: the build has lost an extension, or a name is wrong.
	beside, err := filepath.Glob(filepath.Join(from, "*.entitlements"))
	if err != nil {
		return nil, err
	}
	for _, f := range beside {
		if name := strings.TrimSuffix(filepath.Base(f), ".entitlements"); !slices.Contains(used, name) {
			return nil, fmt.Errorf("there are entitlements for %.100q, and the app has no such extension", name)
		}
	}
	return found, nil
}

const mostBeside = 1 << 20

// readBeside reads a plain file of the results. A link could bring in one from outside of them.
func readBeside(name string) ([]byte, error) {
	info, err := os.Lstat(name)
	switch {
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, errors.New("is a link or something else that is no plain file")
	case info.Size() > mostBeside:
		return nil, errors.New("is larger than 1 MB")
	}
	return os.ReadFile(name)
}

// writeSums writes the SHA-256 of every file in dir and returns that of App.tar.gz.
func writeSums(dir string) (app string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var lines strings.Builder
	for _, e := range entries {
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return "", err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, f)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		text := hex.EncodeToString(sum.Sum(nil))
		if e.Name() == "App.tar.gz" {
			app = text
		}
		_, _ = fmt.Fprintf(&lines, "%s  %s\n", text, e.Name())
	}
	return app, os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(lines.String()), 0o644)
}
