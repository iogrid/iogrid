package keeper

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// list names the programs of one version. We sign it (docs/adr/0029-a-linux-computer-updates-itself.md, installer/list.sh).
type list struct {
	Version string `json:"version"`
	Files   []file `json:"files"`
}

type file struct {
	System string `json:"system"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Sum    string `json:"sha256"`
}

const (
	listName  = "iogridd.json"
	signature = listName + ".sig"
	itself    = "iogrid-vpn"

	mostList    = 64 << 10
	mostProgram = 200 << 20
)

var (
	system        = "vpn-linux-" + runtime.GOARCH
	isVersion     = regexp.MustCompile(`^\d{1,5}\.\d{1,5}\.\d{1,5}$`)
	isName        = regexp.MustCompile(`^[0-9a-zA-Z._-]+$`)
	errNothingNew = errors.New("nothing new")
)

func isNewer(a, b string) bool {
	if !isVersion.MatchString(a) || !isVersion.MatchString(b) {
		return false
	}
	numbers := func(v string) (n []int) {
		for _, part := range strings.Split(v, ".") {
			one, _ := strconv.Atoi(part)
			n = append(n, one)
		}
		return n
	}
	return slices.Compare(numbers(a), numbers(b)) > 0
}

// read gives our file out of the list, if the list is ours.
func (k *Keeper) read(text, signed []byte) (list, file, error) {
	seal, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signed)))
	isOurs := func(key string) bool {
		public, err := base64.StdEncoding.DecodeString(key)
		return err == nil && len(public) == ed25519.PublicKeySize && ed25519.Verify(public, text, seal)
	}
	if err != nil || !slices.ContainsFunc(k.Keys, isOurs) {
		return list{}, file{}, errors.New("the list of the version is not signed by us")
	}
	var l list
	if err := json.Unmarshal(text, &l); err != nil || !isVersion.MatchString(l.Version) {
		return list{}, file{}, errors.New("the list of the version cannot be read")
	}
	i := slices.IndexFunc(l.Files, func(f file) bool { return f.System == system })
	if i < 0 || !isName.MatchString(l.Files[i].Name) || l.Files[i].Size > mostProgram {
		return list{}, file{}, fmt.Errorf("%s has no VPN for this processor", l.Version)
	}
	return l, l.Files[i], nil
}

func (k *Keeper) own() program               { return program{k.Version, k.Program} }
func (k *Keeper) folder(name string) string  { return filepath.Join(k.Folder, "update", name) }
func (k *Keeper) kept(version string) string { return filepath.Join(k.folder(version), itself) }

// noted is the version in use ("now"), or the last one that did not work here ("failed").
func (k *Keeper) noted(what string) string {
	text, _ := os.ReadFile(k.folder(what))
	if v := string(text); isVersion.MatchString(v) {
		return v
	}
	return ""
}

func (k *Keeper) note(what, version string) {
	if err := write(k.folder(what), []byte(version), 0o600); err != nil {
		k.Say("keeping which version runs: ", err)
	}
}

// choose takes the version of the volume when it is newer than the one of the image, and still what we have signed.
func (k *Keeper) choose() program {
	version := k.noted("now")
	if !isNewer(version, k.Version) || version == k.noted("failed") {
		return k.own()
	}
	if err := k.check(version); err != nil {
		k.Say(version, " in the volume does not start: ", err)
		return k.own()
	}
	return program{version, k.kept(version)}
}

func (k *Keeper) check(version string) error {
	text, err := os.ReadFile(filepath.Join(k.folder(version), listName))
	signed, err2 := os.ReadFile(filepath.Join(k.folder(version), signature))
	if err := errors.Join(err, err2); err != nil {
		return err
	}
	l, f, err := k.read(text, signed)
	if err != nil {
		return err
	}
	it, err := os.Open(k.kept(version))
	if err != nil {
		return err
	}
	defer func() { _ = it.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, it)
	if err != nil {
		return err
	}
	if l.Version != version || size != f.Size || hex.EncodeToString(sum.Sum(nil)) != f.Sum {
		return errors.New("it is not what we have signed")
	}
	return nil
}

// fetch brings the newest version into the volume, if there is one.
func (k *Keeper) fetch(ctx context.Context) (program, error) {
	web := k.Web()
	text, err := get(ctx, web, k.Releases+"/latest/"+listName, mostList)
	if err != nil {
		return program{}, err
	}
	signed, err := get(ctx, web, k.Releases+"/latest/"+signature, mostList)
	if err != nil {
		return program{}, err
	}
	l, f, err := k.read(text, signed)
	if err != nil {
		return program{}, err
	}
	now := k.choose().version
	if !isNewer(l.Version, now) || l.Version == k.noted("failed") {
		return program{}, errNothingNew
	}
	there, _ := os.ReadDir(k.folder(""))
	for _, old := range there {
		if old.IsDir() && old.Name() != now {
			_ = os.RemoveAll(k.folder(old.Name()))
		}
	}
	its, err := get(ctx, web, k.Releases+"/v"+l.Version+"/"+f.Name, f.Size)
	if err != nil {
		return program{}, err
	}
	in := k.folder(l.Version)
	err = errors.Join(os.MkdirAll(in, 0o700), write(filepath.Join(in, listName), text, 0o600),
		write(filepath.Join(in, signature), signed, 0o600), write(filepath.Join(in, itself), its, 0o700))
	if err == nil {
		err = k.check(l.Version)
	}
	return program{l.Version, k.kept(l.Version)}, err
}

func get(ctx context.Context, web *http.Client, address string, most int64) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	answer, err := web.Do(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", address, answer.Status)
	}
	b, err := io.ReadAll(io.LimitReader(answer.Body, most+1))
	if err == nil && int64(len(b)) > most {
		err = fmt.Errorf("%s is too long", address)
	}
	return b, err
}

// write puts a file there in one step: a power cut leaves the old one or the new one.
func write(to string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(to), ".new-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), to)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
