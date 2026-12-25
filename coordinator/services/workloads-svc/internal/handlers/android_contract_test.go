package handlers

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// The hand-overs of the contract for Android (docs/contracts/builds-v1): each one is a message
// that the stubs know, field by field, and what the contract refuses this service refuses.
func TestHandoversOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Handovers struct {
			Cases []struct {
				Name     string
				Refused  bool
				Workload json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	taken, refused := 0, 0
	for _, c := range file.Handovers.Cases {
		t.Run(c.Name, func(t *testing.T) {
			w := &workloadsv1.Workload{}
			if err := protojson.Unmarshal(c.Workload, w); err != nil { // an unknown field is an error
				t.Fatal(err)
			}
			if c.Refused {
				refused++
				h, _ := newTestSubmission()
				_, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: w}))
				if connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Fatalf("not refused: %v", err)
				}
				return
			}
			taken++
			b := w.GetAndroidBuild()
			if w.GetType() != commonv1.WorkloadType_WORKLOAD_TYPE_ANDROID_BUILD || b == nil || w.GetLabels()["build_id"] == "" ||
				b.GetSource() == workloadsv1.BuildSource_BUILD_SOURCE_UNSPECIFIED || b.GetImage() == "" || b.GetTimeoutSecs() == 0 {
				t.Fatalf("this is no good example: %v", w)
			}
			h, st := newTestSubmission()
			res, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: w}))
			if err != nil {
				t.Fatalf("not taken: %v", err)
			}
			got := res.Msg.GetWorkload()
			if got.GetStatus() != string(store.StatusQueued) || got.GetType() != w.GetType() || !proto.Equal(got.GetAndroidBuild(), b) ||
				got.GetLabels()["understands_protocol"] != "2" {
				t.Errorf("it became %v", got)
			}
			kept, err := st.GetWorkload(context.Background(), got.GetId().GetValue())
			if err != nil {
				t.Fatal(err)
			}
			if kept.Type != store.TypeAndroidBuild || kept.NeedsTrustedMac() == b.GetAnyOwner() || kept.HasSecrets() == b.GetAnyOwner() ||
				!kept.NeedsVM() || kept.Demo() != b.GetDemo() || kept.Timeout() != time.Duration(b.GetTimeoutSecs())*time.Second {
				t.Errorf("kept as %+v", kept.AndroidBuild)
			}
		})
	}
	if taken < 3 || refused < 10 {
		t.Fatalf("only %d and %d examples", taken, refused)
	}
}

// A label says nothing about an Android build, whoever set it: what counts are its fields.
func TestAndroidBuild_LabelsDoNotCount(t *testing.T) {
	w := &store.Workload{Type: store.TypeAndroidBuild, AndroidBuild: &store.AndroidBuildSpec{TimeoutSecs: 600},
		Labels: map[string]string{"needs_trusted_mac": "false", "needs_vm": "false", "demo": "true", "has_secrets": "false", "timeout_secs": "7200"}}
	if !w.NeedsTrustedMac() || !w.NeedsVM() || w.Demo() || !w.HasSecrets() || w.Timeout() != 10*time.Minute {
		t.Error("a label changed what an Android build demands")
	}
	w.AndroidBuild, w.Labels = nil, nil // a row that nobody wrote: it goes nowhere
	if !w.NeedsTrustedMac() || !w.NeedsVM() || w.BuildImage() != "" {
		t.Error("an Android build without its fields goes to anybody")
	}
}
