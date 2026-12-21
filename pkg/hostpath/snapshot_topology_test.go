/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package hostpath

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSnapshotAccessibleTopology(t *testing.T) {
	for _, tc := range []struct{ topology, snapshotTopology bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		enabled := tc.topology && tc.snapshotTopology
		t.Run(fmt.Sprintf("EnableTopology=%v,EnableSnapshotTopology=%v", tc.topology, tc.snapshotTopology), func(t *testing.T) {
			hp := newTestHostPath(t)
			hp.config.EnableTopology = tc.topology
			hp.config.EnableSnapshotTopology = tc.snapshotTopology
			mustCreateVolume(t, hp, "vol1")

			// Check every RPC that returns a snapshot. The second create call
			// returns the existing snapshot.
			check := func(rpc string, got []*csi.Topology) {
				t.Helper()
				if !enabled {
					if len(got) != 0 {
						t.Errorf("%s, topology disabled: got %v, want none", rpc, got)
					}
					return
				}
				if len(got) != 1 || got[0].GetSegments()[TopologyKeyNode] != hp.config.NodeID {
					t.Errorf("%s: got %v, want one segment %s=%s", rpc, got, TopologyKeyNode, hp.config.NodeID)
				}
			}
			var snapshotID string
			for _, call := range []string{"CreateSnapshot", "CreateSnapshot again"} {
				resp, err := hp.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{Name: "snap1", SourceVolumeId: "vol1"})
				if err != nil {
					t.Fatal(err)
				}
				snapshotID = resp.GetSnapshot().GetSnapshotId()
				check(call, resp.GetSnapshot().GetAccessibleTopology())
			}
			get, err := hp.GetSnapshot(context.Background(), &csi.GetSnapshotRequest{SnapshotId: snapshotID})
			if err != nil {
				t.Fatal(err)
			}
			check("GetSnapshot", get.GetSnapshot().GetAccessibleTopology())
			list, err := hp.ListSnapshots(context.Background(), &csi.ListSnapshotsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if len(list.GetEntries()) != 1 {
				t.Fatalf("ListSnapshots: got %d entries, want 1", len(list.GetEntries()))
			}
			check("ListSnapshots", list.GetEntries()[0].GetSnapshot().GetAccessibleTopology())

			caps, err := hp.GetPluginCapabilities(context.Background(), &csi.GetPluginCapabilitiesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			has := slices.ContainsFunc(caps.GetCapabilities(), func(c *csi.PluginCapability) bool {
				return c.GetService().GetType() == csi.PluginCapability_Service_SNAPSHOT_ACCESSIBILITY_CONSTRAINTS
			})
			if has != enabled {
				t.Errorf("SNAPSHOT_ACCESSIBILITY_CONSTRAINTS advertised = %v, want %v", has, enabled)
			}
		})
	}
}

func TestCreateSnapshotAccessibilityRequirements(t *testing.T) {
	hp := newTestHostPath(t)
	hp.config.EnableSnapshotTopology = true
	mustCreateVolume(t, hp, "vol1")

	node := func(name string) *csi.Topology {
		return &csi.Topology{Segments: map[string]string{TopologyKeyNode: name}}
	}
	// Rejected cases run first, so no snapshot exists yet. The first OK case
	// creates it. Later cases hit the existing-snapshot path.
	for _, tc := range []struct {
		name string
		req  *csi.TopologyRequirement
		want codes.Code
	}{
		{"other node", &csi.TopologyRequirement{Requisite: []*csi.Topology{node("other")}}, codes.ResourceExhausted},
		{"empty segments", &csi.TopologyRequirement{Requisite: []*csi.Topology{{}}}, codes.ResourceExhausted},
		{"extra key", &csi.TopologyRequirement{Requisite: []*csi.Topology{{Segments: map[string]string{TopologyKeyNode: hp.config.NodeID, "zone": "a"}}}}, codes.ResourceExhausted},
		{"local node", &csi.TopologyRequirement{Requisite: []*csi.Topology{node(hp.config.NodeID)}}, codes.OK},
		{"local node among others", &csi.TopologyRequirement{Requisite: []*csi.Topology{node("other"), node(hp.config.NodeID)}}, codes.OK},
		{"preferred only", &csi.TopologyRequirement{Preferred: []*csi.Topology{node("other")}}, codes.OK},
		{"other node, existing snapshot", &csi.TopologyRequirement{Requisite: []*csi.Topology{node("other")}}, codes.ResourceExhausted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := hp.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
				Name:                      "snap1",
				SourceVolumeId:            "vol1",
				AccessibilityRequirements: tc.req,
			})
			if got := status.Code(err); got != tc.want {
				t.Errorf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}

	// The check is off without the flag.
	hp.config.EnableSnapshotTopology = false
	if _, err := hp.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
		Name:                      "snap1",
		SourceVolumeId:            "vol1",
		AccessibilityRequirements: &csi.TopologyRequirement{Requisite: []*csi.Topology{node("other")}},
	}); err != nil {
		t.Errorf("flag off, excluding requisite: %v", err)
	}
	hp.config.EnableSnapshotTopology = true

	// Other errors win over the topology error.
	mustCreateVolume(t, hp, "vol2")
	excluding := &csi.TopologyRequirement{Requisite: []*csi.Topology{node("other")}}
	for _, tc := range []struct {
		name, snapshot, volume string
		want                   codes.Code
	}{
		{"same name, other source volume", "snap1", "vol2", codes.AlreadyExists},
		{"missing source volume", "snap2", "missing", codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := hp.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
				Name:                      tc.snapshot,
				SourceVolumeId:            tc.volume,
				AccessibilityRequirements: excluding,
			})
			if got := status.Code(err); got != tc.want {
				t.Errorf("got %v (%v), want %v", got, err, tc.want)
			}
		})
	}
}
