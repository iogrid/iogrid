package store

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// The store writes builds.Job field by field, so a new field that is not copied
// would be lost at the next restart. This fills every field and looks for it.
func TestPersistedJob_EveryFieldSurvives(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	in := builds.Job{
		Platform: "android", Source: "upload", SourceKey: "k", SourceSHA256: "s", SourceSize: 1, SourceSeenAt: &now, QueuedAt: &now,
		TimeoutSecs: 2, LeaseSecs: 3, SeenAt: &now, Nonce: "o", ArtifactPaths: []string{"a"}, ResultsNote: "n", HasSecrets: true, NeedsVM: true, AnyXcode: true, DemoID: "d", KeepUntil: &now,
		Artifacts:   []builds.Artifact{{Name: "x", SizeBytes: 3, Key: "k", ContentType: "c", SHA256: "s", UploadedAt: now, BuildID: "b", ProviderID: "p", AttemptID: "a", Round: 1}},
		Statement:   &builds.Envelope{PayloadType: "t", Payload: []byte("p"), Signatures: []builds.Signature{{KeyID: "k", Sig: []byte("s")}}},
		StoreFailed: map[string]string{"source": "why"}, GivenBack: 1, Purging: true, PurgedAt: &now, OwnerGone: true,

		ArtifactPathsOnFailure: []string{"l"}, ArtifactsOnFailure: []builds.Artifact{{Name: "y", Key: "k2", UploadedAt: now}},
		Failure: builds.FailureCommand, Measured: &builds.Measured{Xcode: "26.5", Simulators: []builds.Simulator{{Name: "iPhone 17", OS: "iOS 26.5"}}},
		Errors: []builds.BuildError{{Text: "error: x", File: "a.swift", Line: 3}},
	}
	for v, i := reflect.ValueOf(in), 0; i < v.NumField(); i++ {
		// These two have a table of their own.
		if name := v.Type().Field(i).Name; v.Field(i).IsZero() && name != "SealedSecrets" && name != "Order" {
			t.Errorf("this test does not fill %s", name)
		}
	}
	raw, err := json.Marshal(toPersistedJob(&in))
	if err != nil {
		t.Fatal(err)
	}
	var p persistedJob
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if out := p.toJob(); !reflect.DeepEqual(in, out) {
		t.Fatalf("written %+v\nread    %+v", in, out)
	}
}
