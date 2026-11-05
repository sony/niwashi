// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package planner

import (
	"reflect"
	"testing"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/node"
	"github.com/sony/niwashi/internal/plan"
	"github.com/sony/niwashi/internal/state"
	"github.com/sony/niwashi/internal/types"
)

func newStateWithNodes(names ...string) *state.State {
	s := state.NewState()
	for _, name := range names {
		s.Inventory.Nodes[name] = &node.Node{}
	}
	return s
}

// newStateWithCapabilities returns a state with node cp that has the
// capability org/app with the params, and the nodes with the capability org/lib.
func newStateWithCapabilities(params types.Params, nodes ...string) *state.State {
	s := state.NewState()
	s.Inventory.Nodes["cp"] = &node.Node{Capabilities: cap.CapabilityList{
		"org/app": {Version: "1.0.0", Params: params},
	}}
	for _, name := range nodes {
		s.Inventory.Nodes[name] = &node.Node{Capabilities: cap.CapabilityList{
			"org/lib": {Version: "1.0.0"},
		}}
	}
	return s
}

func TestPlanner_computeDiff(t *testing.T) {
	tests := []struct {
		name          string
		mode          plan.Mode
		initial       *state.State
		target        *state.State
		wantConstruct []string
		// the capabilities of the construct diff; nil means not checked
		wantConstructCaps map[string]map[string]state.DifferenceStatus
		wantDestruct      []string
		wantErr           bool
	}{
		{
			name:          "default mode computes the construct diff only",
			mode:          plan.ModeDefault,
			initial:       newStateWithNodes("cp"),
			target:        newStateWithNodes("cp", "worker"),
			wantConstruct: []string{"worker"},
		},
		{
			// a new capability has no reason, and a changed one is merged
			// into the construct diff with the reason update
			name:          "default mode merges the updated capabilities into the construct diff",
			mode:          plan.ModeDefault,
			initial:       newStateWithCapabilities(types.Params{"memory": "1024"}),
			target:        newStateWithCapabilities(types.Params{"memory": "2048"}, "worker"),
			wantConstruct: []string{"worker"},
			wantConstructCaps: map[string]map[string]state.DifferenceStatus{
				"cp":     {"org/app": {Reason: state.ReasonUpdate}},
				"worker": {"org/lib": {Reason: state.ReasonNone}},
			},
		},
		{
			name:         "destroy mode computes destruct diff",
			mode:         plan.ModeDestroy,
			initial:      newStateWithNodes("cp"),
			target:       state.NewState(),
			wantDestruct: []string{"cp"},
		},
		{
			name:         "prune mode computes destruct diff",
			mode:         plan.ModePrune,
			initial:      newStateWithNodes("cp", "worker"),
			target:       newStateWithNodes("cp"),
			wantDestruct: []string{"worker"},
		},
		{
			name:    "invalid mode",
			mode:    plan.Mode("unknown"),
			initial: state.NewState(),
			target:  state.NewState(),
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Planner{mode: tt.mode, initial: tt.initial, target: tt.target}

			got, err := p.computeDiff([]string{state.MainStageName})
			if (err != nil) != tt.wantErr {
				t.Fatalf("computeDiff() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}

			d, ok := got[state.MainStageName]
			if !ok || d == nil {
				t.Fatalf("computeDiff() = %v, want the diff of the main stage", got)
			}
			if _, ok := got[state.InitStageName]; ok {
				t.Errorf("computeDiff() must not have the diff of the %s stage", state.InitStageName)
			}

			switch tt.mode {
			case plan.ModeDefault:
				assertConstructDiff(t, d, tt.wantConstruct, tt.wantConstructCaps)
			default:
				if d.Destruct == nil || d.Construct != nil {
					t.Fatalf("diff = %+v, want destruct only", d)
				}
				assertNodes(t, "Destruct.Node", d.Destruct.Node, tt.wantDestruct)
			}
		})
	}
}

// assertConstructDiff checks that the diff has the construct diff only, with
// the nodes and, unless wantCaps is nil, the capabilities of the nodes.
func assertConstructDiff(t *testing.T, d *state.Diff, wantNodes []string, wantCaps map[string]map[string]state.DifferenceStatus) {
	t.Helper()
	if d.Construct == nil || d.Destruct != nil {
		t.Fatalf("diff = %+v, want construct only", d)
	}
	assertNodes(t, "Construct.Node", d.Construct.Node, wantNodes)
	if wantCaps != nil && !reflect.DeepEqual(d.Construct.Capability.Node, wantCaps) {
		t.Errorf("Construct.Capability.Node = %v, want %v", d.Construct.Capability.Node, wantCaps)
	}
}

func assertNodes(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", name, got, want)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s = %v, want %v", name, got, want)
			return
		}
	}
}
