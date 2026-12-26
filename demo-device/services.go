package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// notNeeded is switched off. The first one looks for faces and things in the sample photos of a phone that has just
// started. That took three of the four processors of the machine for minutes, and an app can ask nothing of it. The other
// two are the way to the net of the phone's own search and of "Look Up" (closed.go).
//
// Other services work after a start too, but each for some seconds only. They stay on: what an app
// uses of iOS may need one of them.
var notNeeded = []string{"com.apple.mediaanalysisd", "com.apple.parsecd", "com.apple.parsec-fbf"}

// notNeededByOwner: the search is his.
var notNeededByOwner = notNeeded[:1]

var launchdFolder = "/private/var/tmp" // another one in tests

// services is the file in which the launchd of a simulated phone keeps what is switched off. It reads
// it when the phone starts, also for the first time.
func services(udid string) string {
	return filepath.Join(launchdFolder, "com.apple.CoreSimulator.SimDevice."+udid, "disabled.plist")
}

const noServices = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
</dict>
</plist>
`

// quieten switches those services off. What the file says of others stays as it is. The phone must not run.
func quieten(file string, whole bool) error {
	off := notNeeded
	if whole {
		off = notNeededByOwner
	}
	list, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		list, err = []byte(noServices), os.MkdirAll(filepath.Dir(file), 0o700)
	}
	if err != nil {
		return err
	}
	list = bytes.Replace(list, []byte("<dict/>"), []byte("<dict>\n</dict>"), 1)
	for _, service := range off {
		name := []byte("<key>" + service + "</key>")
		if from, rest, there := bytes.Cut(list, name); there {
			rest = bytes.TrimLeft(rest, " \t\r\n")
			list = slices.Concat(from, name, []byte("\n\t<true/>"), bytes.TrimPrefix(bytes.TrimPrefix(rest, []byte("<true/>")), []byte("<false/>")))
			continue
		}
		end := bytes.LastIndex(list, []byte("</dict>"))
		if end < 0 {
			return fmt.Errorf("%s is no list of services", filepath.Base(file))
		}
		list = fmt.Appendf(nil, "%s\t%s\n\t<true/>\n%s", list[:end], name, list[end:])
	}
	return os.WriteFile(file, list, 0o644)
}
