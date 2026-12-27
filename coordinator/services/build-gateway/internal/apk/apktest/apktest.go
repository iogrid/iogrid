// Package apktest makes small apps for Android for tests: with a manifest, a table of resources
// and a signature as Google's tools write them, and no code that does anything.
package apktest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"hash/crc32"
	"math/big"
	"slices"
	"time"
	"unicode/utf16"
)

var le = binary.LittleEndian

// App says what the manifest of the app has in it.
type App struct {
	Package, Version  string
	Build             uint32
	Label             string
	MinSDK, TargetSDK uint32
	Permissions       []string
	Debuggable        bool
	TestOnly          bool
	NoIcon            bool   // it has a screen, but no icon opens that
	NoCode            bool   // it says so itself
	Split             string // the name of the part that this is
}

// Shop is an app without anything special.
var Shop = App{Package: "com.example.shop", Version: "1.4.0", Build: 57, Label: "Shop", MinSDK: 26, TargetSDK: 36,
	Permissions: []string{"android.permission.CAMERA", "android.permission.INTERNET"}}

// File is one in the archive.
type File struct {
	Name    string
	Content []byte
	// At is what the place of its content has to be divisible by, 0 for any.
	At int
}

const labelResource = 0x7f010000

// Files are those of the app: its manifest, a table that has its label, and code.
func (a App) Files() []File {
	return []File{
		{Name: "AndroidManifest.xml", Content: a.Manifest()},
		{Name: "classes.dex", Content: []byte("dex\n035\x00 no code")},
		{Name: "resources.arsc", Content: Table(a.Label), At: 4},
	}
}

// Unsigned is the app as a build returns it that knows no key.
func (a App) Unsigned(more ...File) []byte { return Archive(append(a.Files(), more...)...) }

// Archive packs the files, none of them smaller than it is.
func Archive(files ...File) []byte {
	var out, list []byte
	for _, f := range files {
		fill := 0
		if f.At > 0 {
			fill = (f.At - (len(out)+30+len(f.Name))%f.At) % f.At
		}
		start, sum, size := uint32(len(out)), crc32.ChecksumIEEE(f.Content), uint32(len(f.Content))
		common := func(b []byte) []byte {
			b = append(b, 10, 0, 0, 0, 0, 0, 0, 0, 0x21, 0x02) // for version 1.0, no flags, not packed, 1981
			b = le.AppendUint32(b, sum)
			b = le.AppendUint32(b, size)
			b = le.AppendUint32(b, size)
			return le.AppendUint16(b, uint16(len(f.Name)))
		}
		out = common(append(out, "PK\x03\x04"...))
		out = le.AppendUint16(out, uint16(fill))
		out = append(append(append(out, f.Name...), make([]byte, fill)...), f.Content...)
		list = common(append(list, "PK\x01\x02\x0a\x00"...))
		list = append(list, make([]byte, 12)...) // no more fields, no comment, on the first disk, no rights
		list = append(le.AppendUint32(list, start), f.Name...)
	}
	start := len(out)
	out = append(append(out, list...), "PK\x05\x06\x00\x00\x00\x00"...)
	out = le.AppendUint16(out, uint16(len(files)))
	out = le.AppendUint16(out, uint16(len(files)))
	out = le.AppendUint32(out, uint32(len(list)))
	out = le.AppendUint32(out, uint32(start))
	return append(out, 0, 0)
}

// --- the binary form of Android ------------------------------------------------

func chunk(kind uint16, head, body []byte) []byte {
	b := le.AppendUint16(nil, kind)
	b = le.AppendUint16(b, uint16(8+len(head)))
	b = le.AppendUint32(b, uint32(8+len(head)+len(body)))
	return append(append(b, head...), body...)
}

func words(ws ...uint32) (b []byte) {
	for _, w := range ws {
		b = le.AppendUint32(b, w)
	}
	return b
}

// strings is a chunk with these texts, in UTF-16.
func strings(all []string) []byte {
	var places, text []byte
	for _, s := range all {
		places = le.AppendUint32(places, uint32(len(text)))
		units := utf16.Encode([]rune(s))
		text = le.AppendUint16(text, uint16(len(units)))
		for _, u := range units {
			text = le.AppendUint16(text, u)
		}
		text = append(text, 0, 0)
	}
	for len(text)%4 != 0 {
		text = append(text, 0)
	}
	return chunk(0x0001, words(uint32(len(all)), 0, 0, uint32(28+len(places)), 0), append(places, text...))
}

type attribute struct {
	id   uint32 // 0 for one without a number
	name string
	kind byte
	data uint32
	text string
}

func text(id uint32, name, s string) attribute {
	return attribute{id: id, name: name, kind: 0x03, text: s}
}
func number(id uint32, name string, n uint32) attribute {
	return attribute{id: id, name: name, kind: 0x10, data: n}
}
func yes(id uint32, name string) attribute {
	return attribute{id: id, name: name, kind: 0x12, data: 0xffffffff}
}

type element struct {
	name       string
	attributes []attribute
	inside     []element
}

// Manifest is the AndroidManifest.xml in its binary form.
func (a App) Manifest() []byte {
	root := element{name: "manifest", attributes: []attribute{
		number(0x0101021b, "versionCode", a.Build), text(0x0101021c, "versionName", a.Version), text(0, "package", a.Package)}}
	if a.Split != "" {
		root.attributes = append(root.attributes, text(0, "split", a.Split))
	}
	root.inside = append(root.inside, element{name: "uses-sdk", attributes: []attribute{
		number(0x0101020c, "minSdkVersion", a.MinSDK), number(0x01010270, "targetSdkVersion", a.TargetSDK)}})
	for _, p := range a.Permissions {
		root.inside = append(root.inside, element{name: "uses-permission", attributes: []attribute{text(0x01010003, "name", p)}})
	}
	app := element{name: "application", attributes: []attribute{{id: 0x01010001, name: "label", kind: 0x01, data: labelResource}}}
	if a.Debuggable {
		app.attributes = append(app.attributes, yes(0x0101000f, "debuggable"))
	}
	if a.TestOnly {
		app.attributes = append(app.attributes, yes(0x01010272, "testOnly"))
	}
	if a.NoCode {
		app.attributes = append(app.attributes, attribute{id: 0x0101000c, name: "hasCode", kind: 0x12})
	}
	named := func(what, name string) element {
		return element{name: what, attributes: []attribute{text(0x01010003, "name", name)}}
	}
	filter := element{name: "intent-filter", inside: []element{named("action", "android.intent.action.MAIN"), named("category", "android.intent.category.LAUNCHER")}}
	if a.NoIcon {
		filter.inside = filter.inside[:1]
	}
	// An activity has a label of its own, which is not that of the app.
	app.inside = []element{{name: "activity", attributes: []attribute{text(0x01010001, "label", "Not this one"), text(0x01010003, "name", ".Main")},
		inside: []element{filter}}}
	root.inside = append(root.inside, app)

	// First the names that have a number, in the order of the numbers' list.
	var texts []string
	var ids []uint32
	var each func(element, func(attribute))
	each = func(e element, see func(attribute)) {
		for _, a := range e.attributes {
			see(a)
		}
		for _, i := range e.inside {
			each(i, see)
		}
	}
	each(root, func(a attribute) {
		if a.id != 0 && !slices.Contains(ids, a.id) {
			ids, texts = append(ids, a.id), append(texts, a.name)
		}
	})
	place := func(s string) uint32 {
		from := len(ids) // a text that looks like a name with a number is another one
		if i := slices.Index(texts[from:], s); i >= 0 {
			return uint32(from + i)
		}
		texts = append(texts, s)
		return uint32(len(texts) - 1)
	}
	const none = 0xffffffff
	space := place("http://schemas.android.com/apk/res/android")
	var body []byte
	var write func(element)
	write = func(e element) {
		b := words(none, place(e.name))
		b = append(b, 20, 0, 20, 0)
		b = le.AppendUint16(b, uint16(len(e.attributes)))
		b = append(b, 0, 0, 0, 0, 0, 0)
		for _, a := range e.attributes {
			in, name, raw := space, uint32(slices.Index(ids, a.id)), uint32(none)
			if a.id == 0 {
				in, name = none, place(a.name)
			}
			if a.kind == 0x03 {
				a.data = place(a.text)
				raw = a.data
			}
			b = append(append(b, words(in, name, raw)...), 8, 0, 0, a.kind)
			b = le.AppendUint32(b, a.data)
		}
		body = append(body, chunk(0x0102, words(1, none), b)...)
		for _, i := range e.inside {
			write(i)
		}
		body = append(body, chunk(0x0103, words(1, none), words(none, place(e.name)))...)
	}
	write(root)
	all := append(strings(texts), chunk(0x0180, nil, words(ids...))...)
	return chunk(0x0003, nil, append(all, body...))
}

// Table is a resources.arsc with one text, which is another one in French.
func Table(label string) []byte {
	entry := func(config []byte, n uint32) []byte {
		head := append([]byte{1, 0, 0, 0}, words(1, uint32(8+12+len(config)+4))...)
		return chunk(0x0201, append(head, config...), append(words(0), append([]byte{8, 0, 0, 0, 0, 0, 0, 0, 8, 0, 0, 0x03}, words(n)...)...))
	}
	all, french := make([]byte, 64), make([]byte, 64)
	all[0], french[0] = 64, 64
	copy(french[8:], "fr")
	name := make([]byte, 256)
	head := append(append(words(0x7f), name...), words(0, 0, 0, 0, 0)...)
	pack := append(strings([]string{"string"}), strings([]string{"app_name"})...)
	pack = append(append(pack, entry(french, 1)...), entry(all, 0)...)
	return chunk(0x0002, words(1), append(strings([]string{label, "Boutique"}), chunk(0x0200, head, pack)...))
}

// --- the signature --------------------------------------------------------------

// Key signs apps.
type Key struct {
	key  *ecdsa.PrivateKey
	cert []byte
}

// NewKey makes a key and a certificate with this name in it.
func NewKey(name string) Key {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: from, NotAfter: from.AddDate(30, 0, 0)}
	cert, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		panic(err)
	}
	return Key{key, cert}
}

// Certificate is its SHA-256.
func (k Key) Certificate() [sha256.Size]byte { return sha256.Sum256(k.cert) }

func part(parts ...[]byte) []byte {
	var all []byte
	for _, p := range parts {
		all = append(all, p...)
	}
	return append(words(uint32(len(all))), all...)
}

// Sign returns an archive of Archive with a signature of the kinds v2 and v3.
func (k Key) Sign(app []byte) []byte {
	const ecdsaWithSHA256 = 0x0201
	end := len(app) - 22
	list := int(le.Uint32(app[end+16:]))
	files := slices.Clone(app[:list])
	files = append(files, make([]byte, (4096-list%4096)%4096)...) // the signature begins at a round place
	tail := slices.Clone(app[end:])
	le.PutUint32(tail[16:], uint32(len(files)))

	var sums []byte
	count := uint32(0)
	for _, b := range [][]byte{files, app[list:end], tail} {
		for piece := range slices.Chunk(b, 1<<20) {
			sum := sha256.Sum256(append(append([]byte{0xa5}, words(uint32(len(piece)))...), piece...))
			sums = append(sums, sum[:]...)
			count++
		}
	}
	all := sha256.Sum256(append(append([]byte{0x5a}, words(count)...), sums...))

	public, err := x509.MarshalPKIXPublicKey(k.key.Public())
	if err != nil {
		panic(err)
	}
	signer := func(versions []byte) []byte {
		signed := slices.Concat(part(part(words(ecdsaWithSHA256), part(all[:]))), part(part(k.cert)), versions, part())
		sum := sha256.Sum256(signed)
		signature, err := k.key.Sign(rand.Reader, sum[:], crypto.SHA256)
		if err != nil {
			panic(err)
		}
		return part(part(part(signed), versions, part(part(words(ecdsaWithSHA256), part(signature))), part(public)))
	}
	pair := func(id uint32, b []byte) []byte {
		return slices.Concat(le.AppendUint64(nil, uint64(4+len(b))), words(id), b)
	}
	pairs := append(pair(0x7109871a, signer(nil)), pair(0xf05368c0, signer(words(28, 0x7fffffff)))...)
	length := le.AppendUint64(nil, uint64(len(pairs)+8+16))
	block := slices.Concat(length, pairs, length, []byte("APK Sig Block 42"))

	le.PutUint32(tail[16:], uint32(len(files)+len(block)))
	return slices.Concat(files, block, app[list:end], tail)
}
