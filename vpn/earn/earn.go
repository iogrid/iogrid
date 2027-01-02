// Package earn is how the application of the VPN gets the parts with which a computer earns, and how it switches them
// (docs/adr/0036). What is said stands in docs/contracts/earn-computer-v1.md.
package earn

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// Problem is what can go wrong, by its code in the contract.
type Problem string

const (
	Coming      Problem = "coming"
	Offline     Problem = "offline"
	Busy        Problem = "busy"
	NoRoom      Problem = "no_room"
	NotHere     Problem = "not_here"
	OtherIogrid Problem = "other_iogrid"
	NotAllowed  Problem = "not_allowed"
	NotSigned   Problem = "not_signed"
	NoDialog    Problem = "no_dialog"
	ReadFirst   Problem = "read_first"
	Broken      Problem = "broken"
)

var words = map[Problem]string{
	Coming:      "Coming: customers cannot order this yet.",
	Offline:     "ioGrid's list of programs cannot be reached. Look at your network, then try again.",
	Busy:        "This computer is installing something else just now. Try again when that is done.",
	NoRoom:      "There is not enough free space for this part. It needs about 500 MB.",
	NotHere:     "This system cannot have this part.",
	OtherIogrid: "ioGrid was set up on this computer in another way already. It stays as it is: switch it on your page on iogrid.org.",
	NotAllowed:  "Only an administrator can do that.",
	NotSigned:   "What came from the network does not carry our signature. Nothing was installed.",
	NoDialog:    "This desktop cannot ask for the administrator. In a terminal: sudo iogrid-vpn earn programs on",
	ReadFirst:   "Read first what this part means for your computer, and agree to it.",
	Broken:      "That did not work, and nothing was switched on.",
}

func (p Problem) Error() string {
	if w, ok := words[p]; ok {
		return w
	}
	return words[Broken]
}

// Of is the code for whatever has gone wrong.
func Of(err error) Problem {
	var p Problem
	if errors.As(err, &p) {
		return p
	}
	return Broken
}

// Step is how far it is: a line of "iogrid-vpn earn ... --lines".
type Step struct {
	Step string `json:"step,omitempty"`
	// Percent is of the whole way.
	Percent int     `json:"percent,omitempty"`
	Error   Problem `json:"error,omitempty"`
}

// The steps, in their order. Waiting can come before each of those that change the system.
const (
	Waiting    = "wait" // for the end of another installation
	Listing    = "list"
	Fetching   = "fetch"
	Installing = "install"
	Starting   = "start"
	Removing   = "remove"
	Done       = "done"
)

// Programs of customers, each locked in. It is the only part that is added in this way today.
const Programs = "programs"

// Names are the parts in words for people.
var Names = map[string]string{
	"internet": "Share my internet",
	Programs:   "Programs of customers",
	"models":   "AI models",
	"iphone":   "iPhone builds",
	"android":  "Android phones",
}

// Modules is what this computer does for others, as iogridd says it.
type Modules struct {
	Version   string `json:"version"`
	Mine      bool   `json:"mine"`
	Connected bool   `json:"connected"`
	Account   string `json:"account"`
	Parts     []Part `json:"parts"`
}

// Part is one of them.
type Part struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Words string `json:"words"`
	Cards []Card `json:"cards,omitempty"`
	// Means is what the person reads before a yes, and Cannot why there can be none here.
	Means  []string `json:"means,omitempty"`
	Cannot string   `json:"cannot,omitempty"`
	// Here: what it downloads is on this computer already, or is not. nil: it downloads nothing.
	Here *bool `json:"here,omitempty"`
}

// The states that decide something here.
const (
	StateOff          = "off"
	StateStarting     = "starting"
	StateNeedsAccount = "needs_account"
)

// Card is a graphics card.
type Card struct {
	Name   string `json:"name"`
	Cannot string `json:"cannot"`
}

// Kept is something that can stay when ioGrid is taken away, or that has stayed.
type Kept struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	// Whole: nothing of it is missing.
	Whole bool `json:"whole"`
	// Places are its files and folders, from the folder of iogridd on.
	Places []string `json:"places"`
}

// Part is the one with this word, or one that is off.
func (m Modules) Part(id string) Part {
	for _, p := range m.Parts {
		if p.ID == id {
			return p
		}
	}
	return Part{ID: id, State: StateOff}
}

var (
	// ErrNotThere: no iogridd answers at the socket.
	ErrNotThere = errors.New("nothing of ioGrid runs here that earns")
	// ErrTooOld: it does not know the question.
	ErrTooOld = errors.New("this iogridd is too old")
)

// Daemon asks iogridd over its socket.
type Daemon struct{ Socket string }

// Modules is how it is now.
func (d Daemon) Modules(ctx context.Context) (Modules, error) {
	return d.modules(ctx, usual, map[string]any{"cmd": "modules"})
}

// Switch answers with how it is afterwards.
func (d Daemon) Switch(ctx context.Context, part string, on bool) (Modules, error) {
	return d.modules(ctx, usual, map[string]any{"cmd": "switch", "module": part, "on": on})
}

// Agree switches a part on for a person who has read what it means.
func (d Daemon) Agree(ctx context.Context, part string) (Modules, error) {
	return d.modules(ctx, usual, map[string]any{"cmd": "switch", "module": part, "on": true, "agreed": true})
}

// Join puts this computer into the account of which token is a pairing token.
func (d Daemon) Join(ctx context.Context, token string) (Modules, error) {
	return d.modules(ctx, joins, map[string]any{"cmd": "join", "token": token})
}

// Sizes is what could stay here if ioGrid were taken away. Only the iogridd of a Mac knows it.
func (d Daemon) Sizes(ctx context.Context) ([]Kept, error) {
	said, err := d.ask(ctx, usual, map[string]any{"cmd": "sizes"})
	if err == nil && said.Kept == nil {
		err = ErrTooOld
	}
	return said.Kept, err
}

// Connect is the address with which a browser of this computer connects it to an account. It counts once.
func (d Daemon) Connect(ctx context.Context) (string, error) {
	said, err := d.ask(ctx, usual, map[string]any{"cmd": "connect"})
	if err != nil {
		return "", err
	}
	for _, line := range said.lines {
		if strings.HasPrefix(line, "https://") {
			return line, nil
		}
	}
	return "", Broken
}

func (d Daemon) modules(ctx context.Context, patience time.Duration, question any) (Modules, error) {
	said, err := d.ask(ctx, patience, question)
	if err == nil && said.Modules == nil {
		err = ErrTooOld
	}
	if err != nil {
		return Modules{}, err
	}
	return *said.Modules, nil
}

// said is what it has answered.
type said struct {
	lines   []string
	Modules *Modules `json:"modules"`
	Kept    []Kept   `json:"kept"`
}

const (
	mostAnswer = 64 << 10
	// How long an answer may take. For joining iogridd asks our service, up to three times.
	usual = 20 * time.Second
	joins = 4 * time.Minute
)

func (d Daemon) ask(ctx context.Context, patience time.Duration, question any) (said, error) {
	var all said
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	c, err := new(net.Dialer).DialContext(ctx, "unix", d.Socket)
	if err != nil {
		return said{}, ErrNotThere
	}
	defer func() { _ = c.Close() }()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	if err := json.NewEncoder(c).Encode(question); err != nil {
		return said{}, ErrNotThere
	}
	lines := bufio.NewScanner(io.LimitReader(c, mostAnswer))
	lines.Buffer(nil, mostAnswer)
	for lines.Scan() {
		var line struct {
			Say   *string `json:"say"`
			OK    *bool   `json:"ok"`
			Error string  `json:"error"`
			Why   Problem `json:"why"`
			said
		}
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			return said{}, Broken
		}
		switch {
		case line.Say != nil:
			all.lines = append(all.lines, *line.Say)
		case line.OK != nil && *line.OK:
			line.said.lines = all.lines
			return line.said, nil
		case line.Why != "":
			return said{}, line.Why
		case line.Error == "this iogridd does not know that":
			return said{}, ErrTooOld
		default:
			return said{}, errors.New(line.Error)
		}
	}
	return said{}, ErrNotThere // it ended in the middle, as it does when it starts again
}
