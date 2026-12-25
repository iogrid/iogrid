package handlers

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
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
		})
	}
	if taken < 3 || refused < 10 {
		t.Fatalf("only %d and %d examples", taken, refused)
	}
}
