package handlers

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// Each kind that a limit can name has its word on the owner's page, and no limit is another thing than one that allows
// nothing.
func TestLimitToProto(t *testing.T) {
	if limitToProto(nil) != nil || limitOf(nil) != nil {
		t.Error("no limit became one")
	}
	for name, limit := range map[string]providerauth.Limit{"nothing": {}, "all": providerauth.AllKinds} {
		l := limitToProto(limit)
		if l == nil || slices.Contains(l.GetKinds(), commonv1.WorkloadType_WORKLOAD_TYPE_UNSPECIFIED) {
			t.Errorf("%s: %v", name, l)
		}
		if back := limitOf(l); back == nil || !slices.Equal(back, limit) {
			t.Errorf("%s came back as %q", name, back)
		}
	}
}

// A Mac that was paired for builds for the iPhone says over each way there is that it can do everything.
func TestOnlyKinds_WhateverTheMacReports(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	ctx, h := context.Background(), newTestHandler(t)
	tok, err := h.Store.IssuePairingToken(ctx, owner, "", time.Minute, providerauth.KindIOSBuild)
	if err != nil {
		t.Fatal(err)
	}
	mac, err := pairWith(h, tok, newDaemonPubKey(t), "mac")
	if err != nil {
		t.Fatal(err)
	}
	id := mac.GetId().GetValue()
	only := func(way string, p *providersv1.Provider) {
		t.Helper()
		can := p.GetCapabilities()
		if !slices.Equal(can.GetSupportedWorkloadTypes(), []commonv1.WorkloadType{commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD}) || !can.GetIosBuildEnabled() ||
			can.GetGpuEnabled() || can.GetAndroidBuildEnabled() || can.GetProgramEnabled() || can.GetInternetEnabled() || len(p.GetHostInfo().GetCards()) != 0 {
			t.Errorf("%s: %v, cards %v", way, can, p.GetHostInfo().GetCards())
		}
	}
	known := func(way string) {
		t.Helper()
		got, err := h.GetProvider(ctx, connect.NewRequest(&providersv1.GetProviderRequest{ProviderId: mac.GetId()}))
		if err != nil {
			t.Fatal(err)
		}
		only(way, got.Msg.GetProvider())
	}

	all := facts()
	all["supported_types"] = []string{"BANDWIDTH", "DOCKER", "GPU", "IOS_BUILD"}
	for _, flag := range []string{"gpu_enabled", "ios_build_enabled", "android_build_enabled", "program_enabled", "internet_enabled"} {
		all[flag] = true
	}
	all["cards"] = []map[string]any{{"name": "a card", "memory_mib": 8192}}
	if rr := postCapabilities(t, h, id, all); rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
		t.Fatalf("its report: %d %s", rr.Code, rr.Body)
	}
	known("its report")

	stream, err := h.UpdateCapabilityInventory(ctx, connect.NewRequest(&providersv1.UpdateCapabilityInventoryRequest{
		ProviderId: mac.GetId(), Capabilities: &providersv1.CapabilityInventory{
			SupportedWorkloadTypes: []commonv1.WorkloadType{
				commonv1.WorkloadType_WORKLOAD_TYPE_BANDWIDTH, commonv1.WorkloadType_WORKLOAD_TYPE_DOCKER,
				commonv1.WorkloadType_WORKLOAD_TYPE_GPU, commonv1.WorkloadType_WORKLOAD_TYPE_IOS_BUILD,
			},
			GpuEnabled: true, IosBuildEnabled: true, AndroidBuildEnabled: true, ProgramEnabled: true, InternetEnabled: true,
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	only("the answer to the call", stream.Msg.GetProvider())
	known("the call")

	host, err := h.UpdateHostInfo(ctx, connect.NewRequest(&providersv1.UpdateHostInfoRequest{
		ProviderId: mac.GetId(), HostInfo: &providersv1.HostInfo{Cards: []*providersv1.Card{{Name: "a card", MemoryMib: 8192}}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	only("what the machine is", host.Msg.GetProvider())
	known("what the machine is")

	entries, _, err := h.Store.ListAuditEvents(ctx, id, store.AuditQuery{})
	if err != nil || !slices.ContainsFunc(entries, func(e store.AuditEvent) bool { return e.Metadata["only_kinds"] == providerauth.KindIOSBuild }) {
		t.Errorf("nothing tells that it was paired with a limit: %+v, %v", entries, err)
	}
}
