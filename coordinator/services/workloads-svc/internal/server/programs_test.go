package server

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// orderProgram sends an order for a run as build-gateway does, and returns what is stored.
func orderProgram(t *testing.T, run string, p *workloadsv1.ProgramRequest) (*store.Workload, error) {
	t.Helper()
	st := store.NewInMemory()
	h := handlers.NewSubmissionHandler(st, dispatcher.New(st, nil), nil)
	resp, err := h.SubmitWorkload(context.Background(), connect.NewRequest(&workloadsv1.SubmitWorkloadRequest{Workload: &workloadsv1.Workload{
		WorkspaceId: &commonv1.UUID{Value: "ws"}, Type: commonv1.WorkloadType_WORKLOAD_TYPE_PROGRAM,
		Labels: map[string]string{"build_id": run}, Payload: &workloadsv1.Workload_Program{Program: p},
	}}))
	if err != nil {
		return nil, err
	}
	if back := resp.Msg.GetWorkload().GetProgram(); !proto.Equal(back, p) {
		t.Errorf("the queue tells of another order:\n%v\n%v", back, p)
	}
	w, err := st.GetWorkload(context.Background(), resp.Msg.GetWorkload().GetId().GetValue())
	if err != nil {
		t.Fatal(err)
	}
	return w, nil
}

// What a computer gets is what the contract says. The program for the computer reads the same file.
func TestPrograms_TheAssignmentIsThatOfTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/programs-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Assignments []struct {
			Request    json.RawMessage
			Run        string
			Job        map[string]json.RawMessage
			Assignment map[string]any
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Assignments) == 0 {
		t.Fatal("the vectors have no assignments")
	}
	for _, c := range v.Assignments {
		var p workloadsv1.ProgramRequest
		if err := protojson.Unmarshal(c.Request, &p); err != nil {
			t.Fatal(err)
		}
		w, err := orderProgram(t, c.Run, &p)
		if err != nil {
			t.Fatal(err)
		}
		if !w.HasSecrets() || w.NeedsTrustedMac() != p.GetChecked() {
			t.Errorf("run %s: secrets %v, checked %v", c.Run, w.HasSecrets(), w.NeedsTrustedMac())
		}
		told, err := json.Marshal(assignment(store.Mac{Protocol: 2}, dispatcher.Handover{Attempt: &store.Assignment{ID: "a"}, Build: w, Job: c.Job}))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(told, &got); err != nil {
			t.Fatal(err)
		}
		// They come with every order.
		for _, k := range []string{"attempt_id", "workload_id", "deadline", "protocol", "native_allowed"} {
			if _, ok := got[k]; !ok {
				t.Errorf("run %s: no %s", c.Run, k)
			}
			delete(got, k)
		}
		if !reflect.DeepEqual(got, c.Assignment) {
			t.Errorf("run %s is told as\n%v, want\n%v", c.Run, got, c.Assignment)
		}
	}
}

func TestPrograms_AnOrderThatLeavesSomethingOpenIsRefused(t *testing.T) {
	good := func() *workloadsv1.ProgramRequest {
		return &workloadsv1.ProgramRequest{
			ProgramId: "p", Copy: 1, Copies: 1, Image: "docker.io/library/busybox@sha256:" + strings.Repeat("b", 64),
			Processor: workloadsv1.Processor_PROCESSOR_AMD64, Cpus: 1, MemoryMib: 1024, Runs: &workloadsv1.ProgramRequest_Stays{Stays: true},
		}
	}
	if _, err := orderProgram(t, "run", good()); err != nil {
		t.Fatal(err)
	}
	ours := good()
	ours.Image = store.OwnAI + "whisper-small.en"
	if _, err := orderProgram(t, "run", ours); err != nil {
		t.Errorf("a model of ours: %v", err)
	}
	ours.Processor = workloadsv1.Processor_PROCESSOR_UNSPECIFIED
	if _, err := orderProgram(t, "run", ours); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a model of ours for any processor: %v", err)
	}
	both := good()
	both.Processor = workloadsv1.Processor_PROCESSOR_UNSPECIFIED
	if _, err := orderProgram(t, "run", both); err != nil {
		t.Errorf("an image for every processor: %v", err)
	}
	if _, err := orderProgram(t, "", good()); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("without its run: %v", err)
	}
	for what, change := range map[string]func(*workloadsv1.ProgramRequest){
		"no program":           func(p *workloadsv1.ProgramRequest) { p.ProgramId = "" },
		"a copy too many":      func(p *workloadsv1.ProgramRequest) { p.Copy = 2 },
		"an image with a tag":  func(p *workloadsv1.ProgramRequest) { p.Image = "docker.io/library/busybox:1" },
		"no model":             func(p *workloadsv1.ProgramRequest) { p.Image = store.OwnAI },
		"a path for a model":   func(p *workloadsv1.ProgramRequest) { p.Image = store.OwnAI + "../x" },
		"a new processor":      func(p *workloadsv1.ProgramRequest) { p.Processor = 77 },
		"no memory":            func(p *workloadsv1.ProgramRequest) { p.MemoryMib = 0 },
		"no end and no stay":   func(p *workloadsv1.ProgramRequest) { p.Runs = nil },
		"an end after nothing": func(p *workloadsv1.ProgramRequest) { p.Runs = &workloadsv1.ProgramRequest_EndsAfterSecs{} },
		"stays that is no":     func(p *workloadsv1.ProgramRequest) { p.Runs = &workloadsv1.ProgramRequest_Stays{} },
		"ready without a port": func(p *workloadsv1.ProgramRequest) { p.Ready = "/health" },
		"a port too high":      func(p *workloadsv1.ProgramRequest) { p.Port = 70000 },
		"a long country":       func(p *workloadsv1.ProgramRequest) { p.Country = "DEU" },
	} {
		p := good()
		change(p)
		if _, err := orderProgram(t, "run", p); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want a refusal", what, err)
		}
	}
}
