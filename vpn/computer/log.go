package computer

import (
	"errors"
	"io"
	"log"
	"os"
	"time"
)

// mostLog is far more than a repair needs.
const mostLog = 256 << 10

// NewLog is what the service says to whoever repairs it. It never says at which place somebody was, and the file is for
// the system alone, also when launchd has made it already.
func NewLog(to *os.File) (*log.Logger, error) {
	is, err := to.Stat()
	if err != nil {
		return nil, err
	}
	l := &logFile{to: to, isFile: is.Mode().IsRegular()} // or a terminal
	if l.isFile {
		if err := to.Chmod(0o600); err != nil {
			return nil, err
		}
	}
	return log.New(l, "", 0), nil
}

// logFile does not repeat itself, and begins anew when it has become too long.
type logFile struct {
	to     *os.File
	isFile bool
	last   string
}

func (l *logFile) Write(line []byte) (int, error) {
	if string(line) == l.last {
		return len(line), nil
	}
	text := time.Now().UTC().Format("2006/01/02 15:04:05 ") + string(line)
	if is, err := l.to.Stat(); l.isFile && err == nil && is.Size()+int64(len(text)) > mostLog {
		_, err := l.to.Seek(0, io.SeekStart)
		if err := errors.Join(err, l.to.Truncate(0)); err != nil {
			return 0, err
		}
	}
	if _, err := io.WriteString(l.to, text); err != nil {
		return 0, err
	}
	l.last = string(line)
	return len(line), nil
}

// fault is what the log says about an error: its code, and what the system's own programs have answered. Not what the
// network has answered, for there are addresses in it, and another port each time.
func fault(err error) string {
	p := problem(err)
	if p == Broken || p == NoWayBeside {
		return string(p) + ": " + err.Error()
	}
	return string(p)
}
