// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package state

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/cluster"
	"github.com/sony/niwashi/internal/node"
	"github.com/sony/niwashi/internal/recipe"
	"github.com/sony/niwashi/internal/types"
)

func Test_capKeys(t *testing.T) {
	type args struct {
		m cap.CapabilityList
	}
	tests := []struct {
		name string
		args args
		want []string
	}{
		// TODO: Add test cases.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := capKeys(tt.args.m); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("capKeys() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_differenceCapChange(t *testing.T) {
	newNode := func(caps cap.CapabilityList) *node.Node {
		return &node.Node{Capabilities: caps}
	}
	getNodeCaps := func(n *node.Node) cap.CapabilityList { return n.Capabilities }

	tests := []struct {
		name    string
		a       map[string]*node.Node
		b       map[string]*node.Node
		want    map[string]map[string]DifferenceStatus
		wantErr string // non-empty: error expected, matched as a substring
	}{
		{
			name: "no nodes",
			a:    nil,
			b:    nil,
			want: nil,
		},
		{
			name: "node missing from target is ignored",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0"},
				}),
			},
			b:    nil,
			want: nil,
		},
		{
			name: "capability missing from target node is ignored",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{}),
			},
			want: nil,
		},
		{
			name: "same version and same params is not a change",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0", Params: types.Params{"memory": "1024"}},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0", Params: types.Params{"memory": "1024"}},
				}),
			},
			want: nil,
		},
		{
			name: "same version and different params is a change",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0", Params: types.Params{"memory": "1024"}},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0", Params: types.Params{"memory": "2048"}},
				}),
			},
			want: map[string]map[string]DifferenceStatus{"node1": {"cap1": DifferenceStatus{Reason: ReasonUpdate}}},
		},
		{
			name: "upgraded version is a change regardless of params",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0", Params: types.Params{"memory": "1024"}},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.1.0", Params: types.Params{"memory": "1024"}},
				}),
			},
			want: map[string]map[string]DifferenceStatus{"node1": {"cap1": DifferenceStatus{Reason: ReasonUpdate}}},
		},
		{
			name: "downgraded version is an error",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.1.0"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0"},
				}),
			},
			wantErr: "capability cap1 of node1: older version in target",
		},
		{
			name: "invalid version in initial state is an error",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "not-a-version"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0"},
				}),
			},
			wantErr: "invalid semantic version",
		},
		{
			name: "invalid version in target state is an error",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "1.0.0"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"cap1": {Version: "not-a-version"},
				}),
			},
			wantErr: "invalid semantic version",
		},
		{
			// Node iteration order and capability-map iteration order are both
			// randomized by Go, so this case deliberately mixes an unchanged,
			// a changed, and a removed capability on the same node to make sure
			// each is evaluated independently rather than the loop short-circuiting.
			name: "multiple capabilities on the same node are evaluated independently",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"unchanged": {Version: "1.0.0", Params: types.Params{"a": "1"}},
					"changed":   {Version: "1.0.0", Params: types.Params{"a": "1"}},
					"removed":   {Version: "1.0.0"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"unchanged": {Version: "1.0.0", Params: types.Params{"a": "1"}},
					"changed":   {Version: "1.0.0", Params: types.Params{"a": "2"}},
				}),
			},
			want: map[string]map[string]DifferenceStatus{"node1": {"changed": DifferenceStatus{Reason: ReasonUpdate}}},
		},
		{
			// the unchanged capability makes sure that a later capability
			// without a change does not drop the earlier ones either
			name: "all changed capabilities on the same node are kept",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"params":    {Version: "1.0.0", Params: types.Params{"a": "1"}},
					"upgraded":  {Version: "1.0.0"},
					"unchanged": {Version: "1.0.0"},
				}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{
					"params":    {Version: "1.0.0", Params: types.Params{"a": "2"}},
					"upgraded":  {Version: "1.1.0"},
					"unchanged": {Version: "1.0.0"},
				}),
			},
			want: map[string]map[string]DifferenceStatus{"node1": {
				"params":   {Reason: ReasonUpdate},
				"upgraded": {Reason: ReasonUpdate},
			}},
		},
		{
			name: "multiple nodes are evaluated independently",
			a: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{"cap1": {Version: "1.0.0"}}),
				"node2": newNode(cap.CapabilityList{"cap1": {Version: "1.0.0"}}),
			},
			b: map[string]*node.Node{
				"node1": newNode(cap.CapabilityList{"cap1": {Version: "1.0.0"}}),
				"node2": newNode(cap.CapabilityList{"cap1": {Version: "2.0.0"}}),
			},
			want: map[string]map[string]DifferenceStatus{"node2": {"cap1": DifferenceStatus{Reason: ReasonUpdate}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := differenceCapChange(tt.a, tt.b, getNodeCaps, nil)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want it to contain %q", err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("differenceCapChange() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_differenceCapChange_cluster(t *testing.T) {
	// Sanity check that the generic function behaves the same way when
	// instantiated with *cluster.Cluster instead of *node.Node.
	getClusterCaps := func(c *cluster.Cluster) cap.CapabilityList { return c.Capabilities }

	a := map[string]*cluster.Cluster{
		"cluster1": {Capabilities: cap.CapabilityList{"cap1": {Version: "1.0.0"}}},
	}
	b := map[string]*cluster.Cluster{
		"cluster1": {Capabilities: cap.CapabilityList{"cap1": {Version: "1.1.0"}}},
	}

	got, err := differenceCapChange(a, b, getClusterCaps, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]map[string]DifferenceStatus{"cluster1": {"cap1": DifferenceStatus{Reason: ReasonUpdate}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("differenceCapChange() = %v, want %v", got, want)
	}
}

func Test_getUpdateReason(t *testing.T) {
	const (
		oldHash = "old-hash"
		newHash = "new-hash"
	)
	// capA is the capability in the initial state, and capB the one in the target
	newCaps := func(imported map[string]string, imports types.Imports) (*cap.Capability, *cap.Capability) {
		return &cap.Capability{Version: "1.0.0", Import: imports, Imported: imported},
			&cap.Capability{Version: "1.0.0", Import: imports}
	}
	importsOf := func(from ...string) types.Imports {
		imports := types.Imports{}
		for i, f := range from {
			imports[fmt.Sprintf("key%d", i)] = &types.Import{From: f}
		}
		return imports
	}
	exports := map[string]ExportStatus{
		"same":       {Resolved: true, Hash: oldHash},
		"changed":    {Resolved: true, Hash: newHash},
		"unresolved": {Resolved: false},
	}

	tests := []struct {
		name     string
		imported map[string]string
		imports  types.Imports
		want     string
		wantErr  bool
	}{
		{name: "no import", want: ReasonNone},
		{
			name:     "resolved export with the same hash",
			imported: map[string]string{"key0": oldHash},
			imports:  importsOf("same"),
			want:     ReasonNone,
		},
		{
			name:     "resolved export with another hash",
			imported: map[string]string{"key0": oldHash},
			imports:  importsOf("changed"),
			want:     ReasonUpdate,
		},
		{
			// the export appeared after the last apply
			name:    "resolved export not imported before",
			imports: importsOf("same"),
			want:    ReasonUpdate,
		},
		{
			name:     "unresolved export",
			imported: map[string]string{"key0": oldHash},
			imports:  importsOf("unresolved"),
			want:     ReasonDeferred,
		},
		{
			name:     "unresolved export and resolved export with the same hash",
			imported: map[string]string{"key0": oldHash, "key1": oldHash},
			imports:  importsOf("unresolved", "same"),
			want:     ReasonDeferred,
		},
		{
			// update wins over deferred, whichever key is looked at first
			name:     "unresolved export and resolved export with another hash",
			imported: map[string]string{"key0": oldHash, "key1": oldHash},
			imports:  importsOf("unresolved", "changed"),
			want:     ReasonUpdate,
		},
		{
			name:    "optional export that does not exist and was not imported",
			imports: types.Imports{"key0": {From: "missing", Optional: true}},
			want:    ReasonNone,
		},
		{
			// the export disappeared after the last apply
			name:     "optional export that does not exist but was imported",
			imported: map[string]string{"key0": oldHash},
			imports:  types.Imports{"key0": {From: "missing", Optional: true}},
			want:     ReasonUpdate,
		},
		{
			name:    "required export that does not exist",
			imports: importsOf("missing"),
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capA, capB := newCaps(tt.imported, tt.imports)
			got, err := getUpdateReason(capA, capB, exports)
			if (err != nil) != tt.wantErr {
				t.Fatalf("getUpdateReason() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("getUpdateReason() = %q, want %q", got, tt.want)
			}
		})
	}
}

func Test_getUpdateReason_ImportMapping(t *testing.T) {
	const hash = "hash"
	exports := map[string]ExportStatus{
		"same":       {Resolved: true, Hash: hash},
		"also-same":  {Resolved: true, Hash: hash},
		"unresolved": {Resolved: false},
	}

	tests := []struct {
		name     string
		importsA types.Imports // the import in the initial state
		importsB types.Imports // the import in the target
		imported map[string]string
		want     string
	}{
		{
			name:     "same mapping with the same value",
			importsA: types.Imports{"cert": {From: "same"}},
			importsB: types.Imports{"cert": {From: "same"}},
			imported: map[string]string{"cert": hash},
			want:     ReasonNone,
		},
		{
			// the key is no longer imported, so the param is no longer injected
			name:     "removed key",
			importsA: types.Imports{"cert": {From: "same"}},
			importsB: nil,
			imported: map[string]string{"cert": hash},
			want:     ReasonUpdate,
		},
		{
			// the value is unknown, but the mapping alone is a change
			name:     "added key from an unresolved export",
			importsA: nil,
			importsB: types.Imports{"cert": {From: "unresolved"}},
			want:     ReasonUpdate,
		},
		{
			// the value of the new export is the same as the one imported
			name:     "changed from with the same value",
			importsA: types.Imports{"cert": {From: "same"}},
			importsB: types.Imports{"cert": {From: "also-same"}},
			imported: map[string]string{"cert": hash},
			want:     ReasonUpdate,
		},
		{
			// the export does not exist either way, so only the mapping changes
			name:     "changed optional of a missing export",
			importsA: types.Imports{"cert": {From: "missing"}},
			importsB: types.Imports{"cert": {From: "missing", Optional: true}},
			want:     ReasonUpdate,
		},
		{
			name:     "added optional key from a missing export",
			importsA: nil,
			importsB: types.Imports{"cert": {From: "missing", Optional: true}},
			want:     ReasonUpdate,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capA := &cap.Capability{Version: "1.0.0", Import: tt.importsA, Imported: tt.imported}
			capB := &cap.Capability{Version: "1.0.0", Import: tt.importsB}
			got, err := getUpdateReason(capA, capB, exports)
			if err != nil {
				t.Fatalf("getUpdateReason() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("getUpdateReason() = %q, want %q", got, tt.want)
			}
		})
	}
}

func Test_getUpdateReason_VersionAndParams(t *testing.T) {
	// an unresolved import, which alone would make the capability deferred
	imports := types.Imports{"key0": {From: "unresolved"}}
	exports := map[string]ExportStatus{"unresolved": {Resolved: false}}

	tests := []struct {
		name    string
		capA    *cap.Capability
		capB    *cap.Capability
		want    string
		wantErr bool
	}{
		{
			name: "upgraded version is an update",
			capA: &cap.Capability{Version: "1.0.0", Import: imports},
			capB: &cap.Capability{Version: "1.1.0", Import: imports},
			want: ReasonUpdate,
		},
		{
			name: "changed params is an update",
			capA: &cap.Capability{Version: "1.0.0", Params: types.Params{"a": "1"}, Import: imports},
			capB: &cap.Capability{Version: "1.0.0", Params: types.Params{"a": "2"}, Import: imports},
			want: ReasonUpdate,
		},
		{
			name:    "downgraded version is an error",
			capA:    &cap.Capability{Version: "1.1.0"},
			capB:    &cap.Capability{Version: "1.0.0"},
			wantErr: true,
		},
		{
			name:    "invalid version in initial state is an error",
			capA:    &cap.Capability{Version: "not-a-version"},
			capB:    &cap.Capability{Version: "1.0.0"},
			wantErr: true,
		},
		{
			name:    "invalid version in target state is an error",
			capA:    &cap.Capability{Version: "1.0.0"},
			capB:    &cap.Capability{Version: "not-a-version"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getUpdateReason(tt.capA, tt.capB, exports)
			if (err != nil) != tt.wantErr {
				t.Fatalf("getUpdateReason() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("getUpdateReason() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOperationFor(t *testing.T) {
	const (
		construct = recipe.OperationConstruct
		destruct  = recipe.OperationDestruct
		update    = recipe.OperationUpdate
	)
	tests := []struct {
		name      string
		operation string
		reason    string
		want      string
		wantErr   bool
	}{
		{name: "construct without reason", operation: construct, reason: ReasonNone, want: construct},
		{name: "construct with update", operation: construct, reason: ReasonUpdate, want: update},
		{name: "construct with deferred", operation: construct, reason: ReasonDeferred, want: update},
		{name: "construct with an unknown reason", operation: construct, reason: "upgrade", wantErr: true},
		// destruct does not look at the reason
		{name: "destruct without reason", operation: destruct, reason: ReasonNone, want: destruct},
		{name: "destruct with update", operation: destruct, reason: ReasonUpdate, want: destruct},
		{name: "destruct with deferred", operation: destruct, reason: ReasonDeferred, want: destruct},
		{name: "destruct with an unknown reason", operation: destruct, reason: "upgrade", want: destruct},
		// update is what a reason leads to, not an operation to start from
		{name: "update without reason", operation: update, reason: ReasonNone, wantErr: true},
		{name: "update with update", operation: update, reason: ReasonUpdate, wantErr: true},
		{name: "unknown operation", operation: "upgrade", reason: ReasonNone, wantErr: true},
		{name: "empty operation", operation: "", reason: ReasonUpdate, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := OperationFor(tt.operation, tt.reason)
			if (err != nil) != tt.wantErr {
				t.Fatalf("OperationFor(%q, %q) error = %v, wantErr %v", tt.operation, tt.reason, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("OperationFor(%q, %q) = %q, want %q", tt.operation, tt.reason, got, tt.want)
			}
		})
	}
}
