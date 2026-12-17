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
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/kubernetes-csi/csi-driver-host-path/pkg/state"
)

func TestSnapshotAccessibleTopology(t *testing.T) {
	for _, enableTopology := range []bool{true, false} {
		t.Run(fmt.Sprintf("EnableTopology=%v", enableTopology), func(t *testing.T) {
			hp, err := NewHostPathDriver(Config{
				StateDir:       t.TempDir(),
				Endpoint:       "unix://tmp/csi.sock",
				DriverName:     "hostpath.csi.k8s.io",
				NodeID:         "fakeNode",
				MaxVolumeSize:  1 << 30,
				EnableTopology: enableTopology,
			})
			if err != nil {
				t.Fatal(err)
			}
			vol, err := hp.createVolume("vol1", "vol1", 1<<20, state.MountAccess, false, "")
			if err != nil {
				t.Fatal(err)
			}

			req := &csi.CreateSnapshotRequest{Name: "snap1", SourceVolumeId: vol.VolID}
			// The second call returns the existing snapshot and must report the same topology.
			for i := 0; i < 2; i++ {
				resp, err := hp.CreateSnapshot(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				got := resp.GetSnapshot().GetAccessibleTopology()
				if !enableTopology {
					if len(got) != 0 {
						t.Errorf("call %d, topology disabled: got %v, want none", i, got)
					}
					continue
				}
				if len(got) != 1 || got[0].GetSegments()[TopologyKeyNode] != "fakeNode" {
					t.Errorf("call %d: got %v, want one segment %s=fakeNode", i, got, TopologyKeyNode)
				}
			}

			resp, err := hp.GetPluginCapabilities(context.Background(), &csi.GetPluginCapabilitiesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			has := false
			for _, c := range resp.GetCapabilities() {
				if c.GetService().GetType() == csi.PluginCapability_Service_SNAPSHOT_ACCESSIBILITY_CONSTRAINTS {
					has = true
				}
			}
			if has != enableTopology {
				t.Errorf("SNAPSHOT_ACCESSIBILITY_CONSTRAINTS advertised = %v, want %v", has, enableTopology)
			}
		})
	}
}
