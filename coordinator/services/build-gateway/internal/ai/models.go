// Package ai is the door for AI: answers, transcripts and speech in the form of OpenAI's API, by models that
// run as ioGrid's own programs on other people's computers (docs/contracts/programs-v1.md, section 6).
//
// What a customer sends, and what comes back, is in the memory of this process as long as his call takes, and
// nowhere else: not on a disk, in no table, no log and no trace. A log line has the model, the status and the
// id of the call.
package ai

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Kind is what a model does. Each has one route.
type Kind string

const (
	Chat       Kind = "chat"
	Transcript Kind = "transcription"
	Speech     Kind = "speech"
)

// Model is one that ioGrid can offer. docs/operator/ai-models.md has the same table for people, and images/
// the build of its image.
type Model struct {
	Name string
	Kind Kind
	// Licence of the model itself. Only one that allows anybody to sell its answers comes in here.
	Licence string
	// CardMemoryMiB is what the graphics card must have, 0: it needs none.
	CardMemoryMiB int
	// AtOnce is how many calls one copy takes at a time. Its image is made for as many. A Mac does one after
	// the other, and those behind it wait there in line.
	AtOnce int
	// Context is how many tokens a question and its answer may have together, MostOut how many the answer
	// may have, and UsualOut how many it gets when the customer names no limit.
	Context, MostOut, UsualOut int
	// Voices of a model that speaks, the usual one first.
	Voices []string
}

// Models is the table.
var Models = []Model{
	{Name: "gpt-oss-20b", Kind: Chat, Licence: "Apache-2.0", CardMemoryMiB: 16000, AtOnce: 4, Context: 16384, MostOut: 8192, UsualOut: 4096},
	{Name: "qwen3.8-27b", Kind: Chat, Licence: "Apache-2.0", CardMemoryMiB: 24000, AtOnce: 2, Context: 16384, MostOut: 8192, UsualOut: 4096},
	{Name: "gemma-4-12b", Kind: Chat, Licence: "Apache-2.0", CardMemoryMiB: 12000, AtOnce: 2, Context: 16384, MostOut: 8192, UsualOut: 4096},
	{Name: "gemma-4-e2b", Kind: Chat, Licence: "Apache-2.0", CardMemoryMiB: 4000, AtOnce: 4, Context: 8192, MostOut: 4096, UsualOut: 2048},
	{Name: "cohere-transcribe-2.0", Kind: Transcript, Licence: "Apache-2.0", CardMemoryMiB: 4000, AtOnce: 8},
	{Name: "whisper-large-v3", Kind: Transcript, Licence: "MIT", CardMemoryMiB: 4000, AtOnce: 8},
	{Name: "whisper-small.en", Kind: Transcript, Licence: "MIT", CardMemoryMiB: 2000, AtOnce: 8},
	{Name: "whisper-large-v3-turbo", Kind: Transcript, Licence: "MIT", CardMemoryMiB: 6000, AtOnce: 2},
	{Name: "zonos3-mini", Kind: Speech, Licence: "Apache-2.0", CardMemoryMiB: 3000, AtOnce: 8, Voices: []string{"savannah", "wyatt"}},
	{Name: "piper", Kind: Speech, Licence: "MIT; voices: public domain", AtOnce: 2, Voices: []string{"ljspeech", "norman"}},
}

// UnitPrice is the row ai_unit of the ledger's table price (docs/contracts/programs-v1.md, section 7). The
// ledger alone charges by it; here it is for the table that people read.
const UnitPrice = credit.Grid / 1000

// ChatUnits is what an answer costs, by its tokens. What is begun counts in full.
func ChatUnits(in, out int) int { return max(begun(in, 1000)+2*begun(out, 1000), 1) }

// TranscriptUnits is what a transcript costs, by the length of its sound.
func TranscriptUnits(sound time.Duration) int {
	return max(5*begun(int(sound/time.Millisecond), 60_000), 1)
}

// SpeechUnits is what speech costs, by the characters of its text.
func SpeechUnits(characters int) int { return max(10*begun(characters, 1000), 1) }

func begun(n, of int) int { return (max(n, 0) + of - 1) / of }

// Programs reads which model is which program: "gpt-oss-20b=<id> piper=<id>", with spaces or commas between. A
// model may be there more than once, for example as an image for PCs and as our own program on a Mac.
func Programs(setting string) (map[string][]string, error) {
	programs := map[string][]string{}
	for _, one := range strings.FieldsFunc(setting, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' }) {
		name, id, _ := strings.Cut(one, "=")
		if _, ok := find(name); !ok {
			return nil, fmt.Errorf("%q is no model of the table", name)
		}
		if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
			return nil, fmt.Errorf("the program of %s has no id of 32 hex digits", name)
		}
		if slices.Contains(programs[name], id) {
			return nil, fmt.Errorf("a program of %s is there twice", name)
		}
		programs[name] = append(programs[name], id)
	}
	if len(programs) == 0 {
		return nil, errors.New("no model is named")
	}
	return programs, nil
}

var id = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// OnlyOn reads the setting "<workspace>=<computer>,<computer> <workspace>=<computer>": the calls of such a workspace go
// to no other computer, and those of any other workspace to none at all. Anything that is not right in it is an error, so
// that nobody believes in a rule that is not there.
func OnlyOn(setting string) (map[string][]string, error) {
	only := map[string][]string{}
	for _, one := range strings.Fields(setting) {
		workspace, computers, _ := strings.Cut(one, "=")
		if !id.MatchString(workspace) {
			return nil, fmt.Errorf("%q is no id of a workspace", workspace)
		}
		if only[workspace] != nil {
			return nil, fmt.Errorf("the workspace %s is there twice", workspace)
		}
		for _, computer := range strings.Split(computers, ",") {
			if !id.MatchString(computer) {
				return nil, fmt.Errorf("%q is no id of a computer, for the workspace %s", computer, workspace)
			}
			only[workspace] = append(only[workspace], computer)
		}
	}
	return only, nil
}

func find(name string) (Model, bool) {
	for _, m := range Models {
		if m.Name == name {
			return m, true
		}
	}
	return Model{}, false
}
