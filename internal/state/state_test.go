// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package state_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/cluster"
	"github.com/sony/niwashi/internal/instance"
	"github.com/sony/niwashi/internal/node"
	"github.com/sony/niwashi/internal/state"
	"github.com/sony/niwashi/internal/types"
)

// newStateWithStage returns a default State that has a pre-stage named "bootstrap".
func newStateWithStage(nodes map[string]*node.Node) *state.State {
	s := state.NewState()
	s.Stages["bootstrap"] = &state.Stage{
		Inventory: &state.Inventory{Nodes: nodes},
	}
	s.SetDefaults()
	return s
}

func TestState_Stage(t *testing.T) {
	t.Run("default stage refers to the fields of State", func(t *testing.T) {
		s := state.NewState()
		got, err := s.StageView(state.DefaultStageName)
		if err != nil {
			t.Fatalf("Stage() error = %v, want nil", err)
		}
		if got == nil {
			t.Fatalf("Stage() = nil, want non-nil")
		}
		if got.Inventory != s.Inventory || got.Infrastructure != s.Infrastructure || got.Runtime != s.Runtime {
			t.Errorf("Stage() must refer to the fields of State")
		}
	})

	t.Run("pre-stage refers to the stage and the shared runtime", func(t *testing.T) {
		s := newStateWithStage(map[string]*node.Node{"gateway": {}})
		got, err := s.StageView("bootstrap")
		if err != nil {
			t.Fatalf("StageView() error = %v, want nil", err)
		}
		bs := s.Stages["bootstrap"]
		if got.Inventory != bs.Inventory || got.Infrastructure != bs.Infrastructure {
			t.Errorf("StageView() must refer to the fields of the pre-stage")
		}
		if got.Runtime != s.Runtime {
			t.Errorf("StageView() must refer to the runtime shared by all stages")
		}
		if got.GetNode("gateway") == nil {
			t.Errorf("StageView() must see the nodes of the pre-stage")
		}
	})

	t.Run("unsupported stage name", func(t *testing.T) {
		s := state.NewState()
		if got, err := s.StageView("bootstrap"); got != nil || err == nil {
			t.Errorf("Stage() = %+v, err = %v, want nil, want error", got, err)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		var s *state.State
		if got, err := s.StageView(state.DefaultStageName); got != nil || err == nil {
			t.Errorf("Stage() = %+v, err = %v, want nil, want error", got, err)
		}
	})
}

func TestState_SetDefaults_FillsNilStage(t *testing.T) {
	s := state.NewState()
	s.Stages["bootstrap"] = nil
	s.SetDefaults()

	bs := s.Stages["bootstrap"]
	if bs == nil || bs.Inventory == nil || bs.Infrastructure == nil {
		t.Fatalf("Stages[bootstrap] = %+v, want a stage with defaults", bs)
	}
	if bs.Export != nil {
		t.Errorf("Export = %v, want nil (Export must not be initialized by default)", bs.Export)
	}
	if _, err := s.StageView("bootstrap"); err != nil {
		t.Errorf("StageView() error = %v, want nil", err)
	}
}

func TestState_Clone_Stages(t *testing.T) {
	s := newStateWithStage(map[string]*node.Node{"gateway": {}})
	c := s.Clone()

	if c.Stages["bootstrap"] == s.Stages["bootstrap"] ||
		c.Stages["bootstrap"].Inventory == s.Stages["bootstrap"].Inventory {
		t.Errorf("Clone() must deep copy the stages")
	}
	if c.Stages["bootstrap"].Inventory.Nodes["gateway"] == nil {
		t.Errorf("Clone() must keep the nodes of the stages")
	}
}

func TestState_Merge_Stages(t *testing.T) {
	a := newStateWithStage(map[string]*node.Node{"gateway": {}})
	a.Inventory.Nodes["cp"] = &node.Node{}

	b := newStateWithStage(map[string]*node.Node{"pxe": {}})
	b.Stages["proxy"] = &state.Stage{
		Inventory: &state.Inventory{Nodes: map[string]*node.Node{"squid": {}}},
	}
	b.SetDefaults()

	got, err := a.Merge(b)
	if err != nil {
		t.Fatalf("Merge() error = %v", err)
	}

	// the same stage name is merged
	bs := got.Stages["bootstrap"]
	if bs == nil || bs.Inventory.Nodes["gateway"] == nil || bs.Inventory.Nodes["pxe"] == nil {
		t.Errorf("Stages[bootstrap] = %+v, want gateway and pxe", bs)
	}
	// a stage only in the other is added
	if ps := got.Stages["proxy"]; ps == nil || ps.Inventory.Nodes["squid"] == nil {
		t.Errorf("Stages[proxy] = %+v, want squid", ps)
	}
	// the main stage is merged separately from the pre-stages
	if got.Inventory.Nodes["cp"] == nil || got.Inventory.Nodes["gateway"] != nil {
		t.Errorf("main stage nodes = %v, want only cp", got.Inventory.Nodes)
	}
	// the inputs are not modified
	if a.Stages["bootstrap"].Inventory.Nodes["pxe"] != nil {
		t.Errorf("Merge() must not modify the receiver")
	}
}

func TestState_FindStage(t *testing.T) {
	s := newStateWithStage(map[string]*node.Node{"gateway": {}})

	t.Run("main stage", func(t *testing.T) {
		got, ok := s.FindStage(state.MainStageName)
		if !ok || got != &s.Stage {
			t.Errorf("FindStage(main) = %p, %v, want the embedded stage", got, ok)
		}
	})

	t.Run("pre-stage", func(t *testing.T) {
		got, ok := s.FindStage("bootstrap")
		if !ok || got != s.Stages["bootstrap"] {
			t.Errorf("FindStage(bootstrap) = %p, %v, want the pre-stage", got, ok)
		}
	})

	t.Run("init stage is an empty stage", func(t *testing.T) {
		got, ok := s.FindStage(state.InitStageName)
		if !ok || got == nil {
			t.Fatalf("FindStage(_init) = %v, %v, want an empty stage", got, ok)
		}
		if got.Inventory != nil || got.Infrastructure != nil || got.Export != nil {
			t.Errorf("FindStage(_init) = %+v, want an empty stage", got)
		}
	})

	t.Run("unknown stage", func(t *testing.T) {
		if got, ok := s.FindStage("unknown"); ok || got != nil {
			t.Errorf("FindStage(unknown) = %v, %v, want nil, false", got, ok)
		}
	})

	t.Run("nil receiver", func(t *testing.T) {
		var ns *state.State
		if got, ok := ns.FindStage(state.MainStageName); ok || got != nil {
			t.Errorf("FindStage() = %v, %v, want nil, false", got, ok)
		}
	})
}

func TestState_StageView_InitStage(t *testing.T) {
	s := newStateWithStage(map[string]*node.Node{"gateway": {}})

	got, err := s.StageView(state.InitStageName)
	if err != nil {
		t.Fatalf("StageView(_init) error = %v", err)
	}
	if got.Inventory != nil || got.Infrastructure != nil {
		t.Errorf("StageView(_init) = %+v, want no inventory and infrastructure", got)
	}
	if got.Runtime != s.Runtime {
		t.Errorf("StageView(_init) must refer to the runtime shared by all stages")
	}
}

// newConstructDiff returns the construct diff of the stages, and checks that
// it is the only diff.
func newConstructDiff(t *testing.T, initial, target *state.Stage) *state.Difference {
	t.Helper()
	d, err := state.NewDiffForConstruct(initial, target, nil)
	if err != nil {
		t.Fatalf("NewDiffForConstruct() error = %v", err)
	}
	if d.Construct == nil || d.Destruct != nil {
		t.Fatalf("NewDiffForConstruct() = %+v, want construct only", d)
	}
	return d.Construct
}

// newDestructDiff returns the destruct diff of the stages, and checks that
// it is the only diff.
func newDestructDiff(t *testing.T, initial, target *state.Stage) *state.Difference {
	t.Helper()
	d, err := state.NewDiffForDestruct(initial, target)
	if err != nil {
		t.Fatalf("NewDiffForDestruct() error = %v", err)
	}
	if d.Destruct == nil || d.Construct != nil {
		t.Fatalf("NewDiffForDestruct() = %+v, want destruct only", d)
	}
	return d.Destruct
}

// assertDiffNodes checks the nodes and the node capabilities of the diff.
// An empty wantNodes means no node and no capability.
func assertDiffNodes(t *testing.T, d *state.Difference, wantNodes []string, wantCaps map[string]map[string]state.DifferenceStatus) {
	t.Helper()
	if len(wantNodes) == 0 {
		if len(d.Node) != 0 || !d.Capability.IsEmpty() {
			t.Errorf("diff = %+v, want no node and no capability", d)
		}
		return
	}
	if !slices.Equal(d.Node, wantNodes) {
		t.Errorf("Node = %v, want %v", d.Node, wantNodes)
	}
	if !reflect.DeepEqual(d.Capability.Node, wantCaps) {
		t.Errorf("Capability.Node = %v, want %v", d.Capability.Node, wantCaps)
	}
}

func TestNewDiff_Stage(t *testing.T) {
	// the capability lets the update side compare a version and params
	stage := &state.Stage{
		Inventory: &state.Inventory{Nodes: map[string]*node.Node{"gateway": {
			Capabilities: cap.CapabilityList{
				"org/proxy": {Version: "1.0.0", Params: types.Params{"port": 3128}},
			},
		}}},
	}
	gateway := []string{"gateway"}
	gatewayCaps := map[string]map[string]state.DifferenceStatus{
		"gateway": {"org/proxy": {Reason: state.ReasonNone}},
	}

	t.Run("construct from nil", func(t *testing.T) {
		assertDiffNodes(t, newConstructDiff(t, nil, stage), gateway, gatewayCaps)
	})

	t.Run("destruct to nil", func(t *testing.T) {
		assertDiffNodes(t, newDestructDiff(t, stage, nil), gateway, gatewayCaps)
	})

	t.Run("no change", func(t *testing.T) {
		// no node to construct and no capability to update
		assertDiffNodes(t, newConstructDiff(t, stage, stage), nil, nil)
		assertDiffNodes(t, newDestructDiff(t, stage, stage), nil, nil)
	})

	t.Run("both nil", func(t *testing.T) {
		assertDiffNodes(t, newConstructDiff(t, nil, nil), nil, nil)
		assertDiffNodes(t, newDestructDiff(t, nil, nil), nil, nil)
	})
}

func TestState_Compact(t *testing.T) {
	tests := []struct {
		name  string
		stage *state.Stage
		want  bool // whether the stage remains
	}{
		{
			name:  "nil stage",
			stage: nil,
			want:  false,
		},
		{
			name:  "stage without fields",
			stage: &state.Stage{},
			want:  false,
		},
		{
			name: "stage with empty maps",
			stage: &state.Stage{
				Inventory: &state.Inventory{
					Nodes:    map[string]*node.Node{},
					Clusters: map[string]*cluster.Cluster{},
				},
				Infrastructure: &state.Infrastructure{
					Generators: map[string]*instance.Generator{},
				},
			},
			want: false,
		},
		{
			// export refers to the nodes or clusters in the same stage
			name: "stage with only export",
			stage: &state.Stage{Export: state.Exports{
				"x": &state.Export{
					Node: "gateway",
				},
			}},
			want: false,
		},
		{
			name: "stage with a node",
			stage: &state.Stage{
				Inventory: &state.Inventory{Nodes: map[string]*node.Node{"gateway": {}}},
			},
			want: true,
		},
		{
			name: "stage with a cluster",
			stage: &state.Stage{
				Inventory: &state.Inventory{Clusters: map[string]*cluster.Cluster{"c1": {}}},
			},
			want: true,
		},
		{
			name: "stage with a generator",
			stage: &state.Stage{
				Infrastructure: &state.Infrastructure{Generators: map[string]*instance.Generator{"gw": {}}},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := state.NewState()
			s.Stages["bootstrap"] = tt.stage

			s.Compact()

			if _, got := s.Stages["bootstrap"]; got != tt.want {
				t.Errorf("stage remains = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestState_Compact_KeepsMainStage(t *testing.T) {
	s := newStateWithStage(map[string]*node.Node{"gateway": {}})
	s.Stages["empty"] = &state.Stage{}

	s.Compact()

	if s.Inventory == nil || s.Infrastructure == nil {
		t.Errorf("Compact() must not change the main stage: %+v", s.Stage)
	}
	if _, ok := s.Stages["bootstrap"]; !ok {
		t.Errorf("Compact() must keep the non-empty stage")
	}
	if _, ok := s.Stages["empty"]; ok {
		t.Errorf("Compact() must remove the empty stage")
	}
}

func TestState_Compact_Nil(t *testing.T) {
	var s *state.State
	s.Compact() // must not panic

	s = state.NewState()
	s.Stages = nil
	s.Compact() // must not panic
}

func TestState_ValidateImports(t *testing.T) {
	order := []string{"bootstrap", state.MainStageName}
	exportStage := func() *state.Stage {
		return exportTestStage(map[string][]string{"gateway": {"org/squid-proxy"}}, importExports())
	}

	tests := []struct {
		name    string
		target  *state.State
		initial *state.State
		wantErr string // empty means no error
	}{
		{
			name: "main stage imports an export of the pre-stage",
			target: func() *state.State {
				s := exportTestState(map[string]*state.Stage{"bootstrap": exportStage()})
				s.Inventory = importStage(nil, importOf(importExportName, false)).Inventory
				return s
			}(),
			initial: state.NewState(),
		},
		{
			// the default plan keeps the export only in the initial state
			name: "export only in the initial state",
			target: func() *state.State {
				s := exportTestState(map[string]*state.Stage{"bootstrap": exportTestStage(nil, nil)})
				s.Inventory = importStage(nil, importOf(importExportName, false)).Inventory
				return s
			}(),
			initial: exportTestState(map[string]*state.Stage{"bootstrap": exportStage()}),
		},
		{
			// a stage can import only from the preceding stages
			name: "pre-stage imports its own export",
			target: exportTestState(map[string]*state.Stage{
				"bootstrap": func() *state.Stage {
					s := exportStage()
					s.Inventory.Nodes["cp"] = importStage(nil, importOf(importExportName, false)).Inventory.Nodes["cp"]
					return s
				}(),
			}),
			initial: state.NewState(),
			wantErr: `stage "bootstrap"`,
		},
		{
			name: "main stage imports an export that no stage defines",
			target: func() *state.State {
				s := exportTestState(map[string]*state.Stage{"bootstrap": exportTestStage(nil, nil)})
				s.Inventory = importStage(nil, importOf(importExportName, false)).Inventory
				return s
			}(),
			initial: state.NewState(),
			wantErr: `stage "main"`,
		},
		{
			name: "no pre-stage, optional import",
			target: func() *state.State {
				s := state.NewState()
				s.Inventory = importStage(types.Params{importParam: "/etc/ca.pem"}, importOf(importExportName, true)).Inventory
				return s
			}(),
			initial: state.NewState(),
		},
		{
			name: "nil initial state",
			target: func() *state.State {
				s := exportTestState(map[string]*state.Stage{"bootstrap": exportStage()})
				s.Inventory = importStage(nil, importOf(importExportName, false)).Inventory
				return s
			}(),
			initial: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.target.ValidateImports(order, tt.initial)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateImports() error = %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("ValidateImports() succeeded unexpectedly")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ValidateImports() error = %v, want %q in it", err, tt.wantErr)
			}
		})
	}
}
