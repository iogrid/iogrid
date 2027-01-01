package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// browse shows an address in the browser of this person.
func browse(address string) error { return start([]string{"xdg-open", address}) }

// browseAlone shows it in a window of its own where that browser can, else in a tab.
func browseAlone(address string) error {
	if line := windowed(standard(), applications()); line != nil && start(append(line, "--app="+address)) == nil {
		return nil
	}
	return browse(address)
}

// standard is the browser that the person has chosen, as the name of its .desktop file.
func standard() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name, err := exec.CommandContext(ctx, "xdg-settings", "get", "default-web-browser").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(name))
}

// applications are the folders with the .desktop files, the own ones first.
func applications() (all []string) {
	folders := []string{homeOr("XDG_DATA_HOME", ".local/share")}
	shared := os.Getenv("XDG_DATA_DIRS")
	if shared == "" {
		shared = "/usr/local/share:/usr/share"
	}
	for _, one := range append(folders, filepath.SplitList(shared)...) {
		if one != "" {
			all = append(all, filepath.Join(one, "applications"))
		}
	}
	return all
}

// homeOr is a folder of the person: what the variable says, or the usual one.
func homeOr(variable, usual string) string {
	if folder := os.Getenv(variable); filepath.IsAbs(folder) {
		return folder
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, usual)
}

// windowed is how a browser begins that knows --app, or nil.
func windowed(name string, folders []string) []string {
	known := func(family string) bool { return strings.Contains(strings.ToLower(name), family) }
	if filepath.Base(name) != name || !slices.ContainsFunc([]string{"chrome", "chromium", "brave", "microsoft", "vivaldi"}, known) {
		return nil
	}
	for _, folder := range folders {
		if text, err := os.ReadFile(filepath.Join(folder, name)); err == nil {
			return commandOf(string(text))
		}
	}
	return nil
}

// commandOf reads the Exec line of a .desktop file, without the places for files and addresses in it
// (specifications.freedesktop.org/desktop-entry, "The Exec key").
func commandOf(text string) (words []string) {
	_, text, _ = strings.Cut("\n"+text, "\n[Desktop Entry]")
	text, _, _ = strings.Cut(text, "\n[")
	_, line, ok := strings.Cut(text, "\nExec=")
	if !ok {
		return nil
	}
	line, _, _ = strings.Cut(line, "\n")
	line = strings.ReplaceAll(line, `\\`, `\`)
	word, isWord, isQuoted, isEscaped := "", false, false, false
	for _, c := range line + " " {
		switch {
		case isEscaped:
			word, isEscaped = word+string(c), false
		case c == '\\':
			isWord, isEscaped = true, true
		case c == '"':
			isWord, isQuoted = true, !isQuoted
		case c == ' ' && !isQuoted:
			if isWord && word != "@@" && word != "@@u" && (len(word) != 2 || word[0] != '%') {
				words = append(words, strings.ReplaceAll(word, "%%", "%"))
			}
			word, isWord = "", false
		default:
			word, isWord = word+string(c), true
		}
	}
	return words
}

// start begins a program that goes on without us. One that ends at once with an error has not worked.
func start(line []string) error {
	c := exec.Command(line[0], line[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			return errors.New(line[0] + ": " + err.Error())
		}
	case <-time.After(3 * time.Second):
	}
	return nil
}
