package programs

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Order is the body of POST /v1/programs.
type Order struct {
	Name string `json:"name,omitempty"`
	// Image is in a registry that everybody can read. A tag becomes its digest when the order is taken, so
	// that all copies are the same.
	Image string `json:"image"`
	// Processor is amd64 or arm64; "": whatever the image is for, so that every computer that can run it may get it.
	Processor string `json:"processor,omitempty"`
	CPUs      int    `json:"cpus,omitempty"`       // 0: 1
	MemoryMiB int    `json:"memory_mib,omitempty"` // 0: 2048 for each processor
	// CardMemoryMiB is how much memory the graphics card must have at least; 0: without one.
	CardMemoryMiB int `json:"card_memory_mib,omitempty"`

	// One of the two: it ends by itself at the latest after so many seconds, or it runs until it is stopped.
	EndsAfterSecs int  `json:"ends_after_secs,omitempty"`
	Stays         bool `json:"stays,omitempty"`

	// Port takes HTTP; 0: no requests. Ready is a path there that answers with 2xx once it is ready; "": it
	// is as soon as the port is open.
	Port  int    `json:"port,omitempty"`
	Ready string `json:"ready,omitempty"`

	// Internet: only at an owner who has said yes to the use of his line. Without it there is no network.
	Internet bool `json:"internet,omitempty"`
	// Checked: only on a computer that ioGrid has checked. With settings or arguments it is always so: these are not
	// public as the image is, and the owner of a computer can read them.
	Checked bool `json:"checked,omitempty"`
	// Copies in different homes; 0: 1.
	Copies int `json:"copies,omitempty"`
	// Country has two capital letters, "": any.
	Country string `json:"country,omitempty"`

	// Arguments replace those of the image. Settings are its environment: the answers have their names alone.
	Arguments []string          `json:"arguments,omitempty"`
	Settings  map[string]string `json:"settings,omitempty"`
	// SettingNames is only in an answer.
	SettingNames []string `json:"setting_names,omitempty"`
}

// The most of an order. A size that no computer has now is no fault: it waits, and says so.
const (
	MaxCPUs          = 32
	MaxMemoryMiB     = 128 << 10
	MaxCardMemoryMiB = 48 << 10
	MaxCopies        = 10
	MaxEndsAfterSecs = 6 * 60 * 60
	maxArguments     = 100
	maxSettings      = 100
	maxOwnWords      = 64 << 10 // arguments and settings together
)

// Fault is what is wrong with an order: the field, and one sentence.
type Fault struct{ Field, Message string }

func (f *Fault) Error() string { return f.Field + " " + f.Message }

var (
	// A host with a port or none, folders, a tag, a digest.
	imageForm = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}(:[0-9]{1,5}/[a-z0-9._-]{1,100})?(/[a-z0-9][a-z0-9._-]{0,99}){0,8}(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$`)
	nameForm  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,62}$`)
	// Without "?": what comes after that may be a password, and this one stands in the tables as it is.
	readyForm = regexp.MustCompile(`^/[A-Za-z0-9._~/%-]{0,200}$`)
	envForm   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	country   = regexp.MustCompile(`^[A-Z]{2}$`)
)

// processors that the computers of ioGrid have.
var processors = []string{"amd64", "arm64"}

// Complete fills in what the order leaves open, and then says what is wrong with it.
func (o *Order) Complete() error {
	if o.CPUs == 0 {
		o.CPUs = 1
	}
	if o.MemoryMiB == 0 {
		o.MemoryMiB = 2048 * o.CPUs
	}
	if o.Copies == 0 {
		o.Copies = 1
	}
	o.Checked = o.Checked || len(o.Settings) > 0 || len(o.Arguments) > 0
	o.SettingNames = slices.Sorted(maps.Keys(o.Settings))

	for _, c := range []struct {
		wrong          bool
		field, message string
	}{
		{o.Name != "" && !nameForm.MatchString(o.Name), "name", "must have 1 to 63 letters, digits, spaces, dots or lines"},
		{!imageForm.MatchString(o.Image), "image", "must be the name of an image, for example ghcr.io/example/app:1"},
		{o.Processor != "" && !slices.Contains(processors, o.Processor), "processor", "must be amd64 or arm64, or be left out"},
		{o.CPUs < 1 || o.CPUs > MaxCPUs, "cpus", "must be 1 to 32"},
		{o.MemoryMiB < 128 || o.MemoryMiB > MaxMemoryMiB, "memory_mib", "must be 128 to 131072"},
		{o.CardMemoryMiB < 0 || o.CardMemoryMiB > MaxCardMemoryMiB, "card_memory_mib", "must be 0 to 49152"},
		{o.Stays == (o.EndsAfterSecs != 0), "stays", "or ends_after_secs must be there, and not both"},
		{o.EndsAfterSecs < 0 || o.EndsAfterSecs > MaxEndsAfterSecs, "ends_after_secs", "must be 1 to 21600"},
		{o.Port < 0 || o.Port > 65535, "port", "must be 1 to 65535, or be left out"},
		{o.Ready != "" && (o.Port == 0 || !readyForm.MatchString(o.Ready)), "ready", "must be a path like /health, without a ?, and needs a port"},
		{o.Copies < 1 || o.Copies > MaxCopies, "copies", "must be 1 to 10"},
		{o.Copies > 1 && !o.Stays, "copies", "are for a program that stays"},
		{o.Country != "" && !country.MatchString(o.Country), "country", "must be two capital letters"},
		{len(o.Arguments) > maxArguments || slices.ContainsFunc(o.Arguments, hasZero), "arguments", "must be at most 100, without a zero byte"},
	} {
		if c.wrong {
			return &Fault{c.field, c.message}
		}
	}
	all := 0
	for _, a := range o.Arguments {
		all += len(a)
	}
	for _, name := range o.SettingNames {
		// The value is in no message.
		if !envForm.MatchString(name) || hasZero(o.Settings[name]) {
			return &Fault{"settings", "must have names of letters, digits and _, and values without a zero byte"}
		}
		all += len(name) + len(o.Settings[name])
	}
	if len(o.Settings) > maxSettings || all > maxOwnWords {
		return &Fault{"settings", "must be at most 100, and with the arguments at most 64 KB"}
	}
	return nil
}

// ownAI begins the image of a model that a Mac runs with our own program (docs/adr/0019); its name follows. It is
// in no registry.
const ownAI = "iogrid.org/ai/"

var ownModel = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

// ownAI says what is wrong with an order for such a model. The Mac takes no other one.
func (o *Order) ownAI(ours bool) error {
	for _, c := range []struct {
		wrong          bool
		field, message string
	}{
		{!ours, "image", "is one of ioGrid's own, which nobody else can order. Its models answer at /v1/ai"},
		{!ownModel.MatchString(strings.TrimPrefix(o.Image, ownAI)), "image", "must be " + ownAI + " and the name of a model"},
		{o.Processor != "arm64", "processor", "must be arm64 for a model on a Mac"},
		{!o.Stays, "stays", "must be true for a model"},
		{!o.Checked, "checked", "must be true: a customer's words go only to checked computers"},
		{o.Port != 8080, "port", "must be 8080 for a model on a Mac"},
		{o.Ready != "/health", "ready", "must be /health for a model on a Mac"},
		{o.Internet, "internet", "is not there for a model on a Mac"},
		{len(o.Arguments) > 0, "arguments", "cannot be there for a model on a Mac"},
		{len(o.Settings) > 0, "settings", "cannot be there for a model on a Mac"},
	} {
		if c.wrong {
			return &Fault{c.field, c.message}
		}
	}
	return nil
}

func hasZero(s string) bool { return strings.Contains(s, "\x00") }

// Size is what the price counts: processors, or halves of the memory in GB, whichever is more.
func (o *Order) Size() int { return max(o.CPUs, (o.MemoryMiB+2047)/2048) }
