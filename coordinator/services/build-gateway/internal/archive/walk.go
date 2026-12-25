package archive

import "io"

// AndroidFile is one file in an .apk or .aab.
type AndroidFile struct {
	Name string // as it stands there, byte for byte
	Size int64  // unpacked
	// Plain: its content lies there as it is, not packed.
	Plain bool
	// Header is where the header in front of its content begins.
	Header int64
}

// AndroidLayout says where the parts of an .apk or .aab begin.
type AndroidLayout struct {
	// Signature is where the signature begins that stands in front of the list. It is the same
	// as List if there is none.
	Signature int64
	List, End int64
}

// WalkAndroid is CheckAndroid for who also wants to see what is in the archive. look gets each
// file with its content, in their order, and reads as much of that as it likes. What it has read
// can be wrong until WalkAndroid returns nil.
func WalkAndroid(f io.ReadSeeker, size int64, look func(AndroidFile, io.Reader)) (AndroidLayout, error) {
	return walkAndroid(usual, f, size, look)
}

func walkAndroid(most limits, f io.ReadSeeker, size int64, look func(AndroidFile, io.Reader)) (AndroidLayout, error) {
	c := &checker{f: f, size: uint64(max(size, 0)), android: true, most: most}
	if look != nil {
		c.look = func(e *entry, content io.Reader) {
			if e.kind == file {
				look(AndroidFile{Name: e.raw, Size: int64(e.size), Plain: e.method == 0, Header: int64(e.start)}, content)
			}
		}
	}
	entries, list, err := c.list()
	if err != nil {
		return AndroidLayout{}, err
	}
	if err := pathsOn(entries, func(name string) string { return name }); err != nil {
		return AndroidLayout{}, err
	}
	if c.signed, err = c.signature(list); err != nil {
		return AndroidLayout{}, err
	}
	end := list
	if c.signed > 0 {
		end = c.signed
	}
	if err := c.files(entries, end); err != nil {
		return AndroidLayout{}, err
	}
	_, stop, _, err := c.end()
	return AndroidLayout{Signature: int64(end), List: int64(list), End: int64(stop)}, err
}
