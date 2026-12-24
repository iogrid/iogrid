package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// notNeeded looks for faces and things in the sample photos of a phone that has just started. That
// took three of the four processors of the machine for minutes, and an app can ask nothing of it.
//
// Other services work after a start too, but each for some seconds only. They stay on: what an app
// uses of iOS may need one of them.
const notNeeded = "com.apple.mediaanalysisd"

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

// quieten switches that service off. What is in the file already stays as it is. The phone must not run.
func quieten(file string) error {
	list, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		list, err = []byte(noServices), os.MkdirAll(filepath.Dir(file), 0o700)
	}
	if err != nil {
		return err
	}
	name := []byte("<key>" + notNeeded + "</key>")
	if bytes.Contains(list, name) {
		return nil
	}
	list = bytes.Replace(list, []byte("<dict/>"), []byte("<dict>\n</dict>"), 1)
	end := bytes.LastIndex(list, []byte("</dict>"))
	if end < 0 {
		return fmt.Errorf("%s is no list of services", filepath.Base(file))
	}
	return os.WriteFile(file, fmt.Appendf(nil, "%s\t%s\n\t<true/>\n%s", list[:end], name, list[end:]), 0o644)
}
