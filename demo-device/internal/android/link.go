package android

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

var ErrNoActivity = errors.New("the app has no activity for this link")

// View opens a link in the app with this package, or, with "", in the one that has declared it. The link can hold a secret, and what
// Android says repeats it, so nothing of that goes into the error.
func (p *Phone) View(ctx context.Context, pkg, link string) error {
	out, wrong, err := command.All(ctx, 30*time.Second, "", "adb", "-s", Serial, "shell", viewScript(pkg, link))
	said := out + "\n" + wrong
	switch {
	case strings.Contains(said, "unable to resolve Intent"):
		return ErrNoActivity
	case err != nil:
		return fmt.Errorf("a link does not open: %w", err)
	case strings.HasPrefix(said, "Error") || strings.Contains(said, "\nError") || strings.Contains(said, "\njava.lang."):
		return errors.New("a link does not open") // some versions end with 0
	}
	return nil // also with a line "Warning: ... delivered to currently running top-most instance"
}

// viewScript is one line for the shell of the phone, because adb makes one of all its arguments. In single quotes nothing has a meaning
// for a shell but the quote itself.
func viewScript(pkg, link string) string {
	script := "am start -a android.intent.action.VIEW -d " + quoted(link)
	if pkg != "" {
		script += " -p " + quoted(pkg)
	}
	return script
}

func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
