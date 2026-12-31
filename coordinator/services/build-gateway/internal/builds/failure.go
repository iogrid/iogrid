package builds

import (
	"cmp"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// What a customer learns about a build that has ended (ADR 0003, "When a build fails"):
// who failed, which files come back all the same, and what the Mac has built with.

// Failure says in one word who failed, so in whose hands the next step is.
type Failure string

const (
	// FailureCommand: the customer's command has ended with something else than 0.
	FailureCommand Failure = "command"
	// FailureTimeLimit: the build took longer than timeout_secs.
	FailureTimeLimit Failure = "time_limit"
	// FailureSource: the source did not come, or could not be cloned or unpacked.
	FailureSource Failure = "source"
	// FailureMachine: the Mac, its virtual machine or ioGrid. The same order may end well.
	FailureMachine Failure = "machine"
	// FailureResults: the command went well, but its results could not be returned.
	FailureResults Failure = "results"
	// FailureRefused: the order cannot be carried out as it is.
	FailureRefused Failure = "refused"
	// FailureCancelled: somebody has cancelled the build, or its lease was over.
	FailureCancelled Failure = "cancelled"
)

// failureOf returns the word for b, which has just ended by u. It is "" for a build that
// went well, and when nobody knows: a program on a Mac from before that word gives the same
// exit code for a clone that failed and for a machine that did.
func failureOf(b *Build, u statusUpdate) Failure {
	switch {
	case b.Status == StatusSucceeded:
		return ""
	case b.Status == StatusCancelled:
		return FailureCancelled
	case u.abandoned:
		return FailureMachine
	case b.Status == StatusRejected:
		return cmp.Or(u.failure, FailureRefused)
	case b.StoreFailed[placeSource] != "":
		return FailureSource
	case endedByStore(b):
		return FailureResults
	case b.Status == StatusTimedOut:
		return FailureTimeLimit
	}
	switch u.failure {
	case FailureCommand, FailureSource, FailureMachine, FailureResults, FailureRefused:
		return u.failure
	}
	// That program gives 1 also for an order that it refuses, but nothing else above 0.
	if u.exitCode > 1 {
		return FailureCommand
	}
	return ""
}

// end brings what b returns in line with how it has ended by u. It returns the files that
// do not belong to it any more.
func (b *Build) end(u statusUpdate) (gone []Artifact) {
	b.Failure, b.Measured = failureOf(b, u), u.measured
	if b.Status != StatusFailed && b.Status != StatusTimedOut || u.abandoned {
		gone, b.ArtifactsOnFailure, b.Errors = b.ArtifactsOnFailure, nil, nil
	}
	// A signature under good results stays with a build that went well, one under files of a
	// failure with those files.
	failed := b.Status != StatusSucceeded
	if b.Statement != nil && (b.Statement.aboutFailure() != failed || failed && len(b.ArtifactsOnFailure) == 0) {
		b.Statement = nil
	}
	asked := len(b.ArtifactPathsOnFailure) > 0 && len(b.ArtifactsOnFailure) == 0
	switch {
	case endedByStore(b):
		b.ResultsNote = slices.Min(slices.Collect(maps.Values(b.StoreFailed)))
	case b.Status == StatusSucceeded:
		if len(b.ArtifactPaths) > 0 && len(b.Artifacts) == 0 {
			b.ResultsNote = "the build left no file that matches artifact_paths"
		}
	case !asked:
	case b.Status == StatusCancelled:
		b.ResultsNote = "no files come back for a build that was cancelled"
	case b.StartedAt == nil: // there was no command
	case u.abandoned || u.failure == FailureMachine:
		b.ResultsNote = "no files come back, because the machine of this build is gone"
	case u.failure == "":
		b.ResultsNote = "the program on this " + b.Host() + " does not return files of a failed build yet"
	case u.failure == FailureCommand || u.failure == FailureTimeLimit:
		// workloads-svc ends a build whose Mac does not report its end, and then nobody has
		// written a line about these files.
		b.ResultsNote = "no file of artifact_paths_on_failure came back; if the " + b.Host() + " has reported the end of the build, the log says why"
	default:
		b.ResultsNote = "artifact_paths_on_failure is for a command that fails or takes too long; this build ended by something else"
	}
	return gone
}

// Measured is what the Mac has found where the command ran, just before it began. The order
// says what the customer wanted; this says what they got. What the Mac did not say is left
// out: of a build for Android there are Image and the source, for Gradle chooses the rest by
// the project. The names are a part of the contract.
type Measured struct {
	// Commit is what git_ref was when the Mac cloned it, or SourceSHA256 the checksum of the
	// archive that it unpacked.
	Commit       string `json:"commit,omitempty"`
	SourceSHA256 string `json:"source_sha256,omitempty"`
	Xcode        string `json:"xcode,omitempty"`
	XcodeBuild   string `json:"xcode_build,omitempty"`
	// IOSSDK is the version of the SDK iphoneos.
	IOSSDK     string `json:"ios_sdk,omitempty"`
	MacOS      string `json:"macos,omitempty"`
	MacOSBuild string `json:"macos_build,omitempty"`
	// Image is what the virtual machine was made from. A build without one has none.
	Image string `json:"image,omitempty"`
	// Simulators are the devices that the command could start.
	Simulators []Simulator `json:"simulators,omitempty"`
}

// Simulator is a device of Apple's simulator.
type Simulator struct {
	Name string `json:"name"`
	// OS is as Apple writes it, for example "iOS 26.5".
	OS string `json:"os"`
}

const (
	maxMeasured   = 200 // characters
	maxSimulators = 100
)

var hexSum = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// readMeasured reads what a Mac says it has measured. That is a claim of somebody else: what
// does not look like a version or a name is left out.
func readMeasured(raw string) *Measured {
	var m Measured
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	plain := func(s string) bool {
		return len(s) <= maxMeasured && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
	}
	for _, s := range []*string{&m.Xcode, &m.XcodeBuild, &m.IOSSDK, &m.MacOS, &m.MacOSBuild, &m.Image} {
		if !plain(*s) {
			*s = ""
		}
	}
	for _, s := range []*string{&m.Commit, &m.SourceSHA256} {
		if !hexSum.MatchString(*s) {
			*s = ""
		}
	}
	m.Simulators = slices.DeleteFunc(m.Simulators, func(d Simulator) bool { return d.Name == "" || !plain(d.Name) || !plain(d.OS) })
	m.Simulators = m.Simulators[:min(len(m.Simulators), maxSimulators)]
	if len(m.Simulators) == 0 {
		m.Simulators = nil
	}
	if m.empty() {
		return nil
	}
	return &m
}

func (m Measured) empty() bool {
	return len(m.Simulators) == 0 &&
		m.Commit+m.SourceSHA256+m.Xcode+m.XcodeBuild+m.IOSSDK+m.MacOS+m.MacOSBuild+m.Image == ""
}
