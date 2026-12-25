package builds

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"regexp"
)

// The signed statement of a Mac about what a build has returned (ADR 0003, "Signed
// results"): about its results, or about the files of a build that has failed. It is for the
// customer, who has the public key of the Mac from elsewhere. The gateway does not know that
// key: it cannot make a statement, and it does not say that a signature is right. It only
// refuses a statement that is not about what is stored here. An app that the customer has
// signed for Android (PUT …/signed) is another matter: this one is about what the build made.

// Envelope is a DSSE envelope.
type Envelope struct {
	PayloadType string      `json:"payloadType"`
	Payload     []byte      `json:"payload"`
	Signatures  []Signature `json:"signatures"`
}

// Signature is one signature in an Envelope.
type Signature struct {
	KeyID string `json:"keyid"`
	Sig   []byte `json:"sig"`
}

const (
	payloadType   = "application/vnd.in-toto+json"
	statementType = "https://in-toto.io/Statement/v1"
	predicateType = "https://slsa.dev/provenance/v1"
	buildTypes    = "https://github.com/iogrid/iogrid/blob/main/docs/adr/0003-ios-build-delivery.md#"
)

// buildType is one of a statement: what was built, and whether the command went well. There is
// no other, so a machine cannot sign a build for Android as one for the iPhone.
func buildType(platform string, failed bool) string {
	if failed {
		return buildTypes + platform + "-build-that-failed-v1"
	}
	return buildTypes + platform + "-build-v1"
}

var (
	// keyID is how SSH writes the fingerprint of a key.
	keyID = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	// nonce is what an order may have as Job.Nonce.
	nonce = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

// said is the part of a statement that the gateway knows about.
type said struct {
	Type          string `json:"_type"`
	PredicateType string `json:"predicateType"`
	Subject       []struct {
		Name   string `json:"name"`
		Digest struct {
			SHA256 string `json:"sha256"`
		} `json:"digest"`
		Annotations struct {
			Size int64 `json:"size"`
		} `json:"annotations"`
	} `json:"subject"`
	Predicate struct {
		BuildDefinition struct {
			BuildType string `json:"buildType"`
		} `json:"buildDefinition"`
		RunDetails struct {
			Metadata struct {
				InvocationID string `json:"invocationId"`
				ExitCode     int    `json:"iogrid_exit_code"`
			} `json:"metadata"`
		} `json:"runDetails"`
	} `json:"predicate"`
}

func (st *said) aboutFailure() bool {
	t := st.Predicate.BuildDefinition.BuildType
	return t == buildType(PlatformIOS, true) || t == buildType(PlatformAndroid, true)
}

// aboutFailure reports whether e is about the files of a failed build.
func (e *Envelope) aboutFailure() bool {
	var st said
	return json.Unmarshal(e.Payload, &st) == nil && st.aboutFailure()
}

// PutStatement keeps what a Mac says about the files of a build, once all of them are here.
func (s *Service) PutStatement(ctx context.Context, id string, from Origin, e *Envelope) error {
	_, err := s.store.Update(ctx, id, func(curr *Build) error {
		if curr.Status.Terminal() || from.Round < curr.GivenBack {
			return ErrInvalidTransition
		}
		if why := e.misfit(curr, from); why != "" {
			return &ErrValidation{Field: "statement", Message: why}
		}
		curr.Statement = e
		return nil
	})
	return err
}

// misfit says why e is no statement about the files that b has from this attempt, or "".
func (e *Envelope) misfit(b *Build, from Origin) string {
	var st said
	if e.PayloadType != payloadType || json.Unmarshal(e.Payload, &st) != nil ||
		st.Type != statementType || st.PredicateType != predicateType {
		return "is no in-toto statement with SLSA provenance"
	}
	if len(e.Signatures) != 1 || len(e.Signatures[0].Sig) != ed25519.SignatureSize || !keyID.MatchString(e.Signatures[0].KeyID) {
		return "needs one Ed25519 signature, with the fingerprint of its key"
	}
	if got := st.Predicate.RunDetails.Metadata.InvocationID; got != b.ID+"/"+from.AttemptID {
		return fmt.Sprintf("is about another build or attempt: %q", got)
	}
	if t := st.Predicate.BuildDefinition.BuildType; t != buildType(b.Platform, st.aboutFailure()) {
		return fmt.Sprintf("is not about a build for %s: %q", b.Platform, t)
	}
	returned := b.Artifacts
	switch {
	case st.aboutFailure() && st.Predicate.RunDetails.Metadata.ExitCode == 0:
		return "is about a failed build, and does not say with which exit code"
	case st.aboutFailure() && len(b.ArtifactsOnFailure) == 0:
		return "is about files of a failed build, and this one has returned none"
	case st.aboutFailure():
		returned = b.ArtifactsOnFailure
	case len(b.ArtifactsOnFailure) > 0:
		return "is about results, and this build has returned files of a failure"
	}
	files := map[string]Artifact{}
	for _, a := range returned {
		files[a.Name] = a
	}
	for _, f := range st.Subject {
		a, ok := files[f.Name]
		if !ok || a.AttemptID != from.AttemptID || a.SHA256 != f.Digest.SHA256 || a.SizeBytes != f.Annotations.Size {
			return fmt.Sprintf("names a file that is not here, or is another one here: %q", f.Name)
		}
		delete(files, f.Name)
	}
	if len(files) > 0 {
		return fmt.Sprintf("does not name all files: %d more are here", len(files))
	}
	return ""
}
