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

const exportStage = "bootstrap"

// exportFixture describes a state with node gw in the stage bootstrap and
// node cp in the main stage. gw has the capability org/proxy, and cp has the
// capability org/trust that imports the export proxy_ca to its param cert.
type exportFixture struct {
	// the capability org/proxy of gw; nil means no stage bootstrap
	proxy *cap.Capability
	// the export proxy_ca of the stage bootstrap
	export *state.Export
	// the hash of cert recorded in imported of org/trust; "" means not recorded
	imported string
}

func (f exportFixture) state() *state.State {
	s := state.NewState()
	trust := &cap.Capability{
		Version: "1.0.0",
		Import:  types.Imports{"cert": {From: "proxy_ca"}},
	}
	if f.imported != "" {
		trust.Imported = map[string]string{"cert": f.imported}
	}
	s.Inventory.Nodes["cp"] = &node.Node{Capabilities: cap.CapabilityList{"org/trust": trust}}

	if f.proxy != nil {
		s.Stages = state.Stages{exportStage: {
			Inventory: &state.Inventory{Nodes: map[string]*node.Node{
				"gw": {Capabilities: cap.CapabilityList{"org/proxy": f.proxy}},
			}},
			Export: state.Exports{"proxy_ca": f.export},
		}}
	}
	return s
}

func TestPlanner_computeDiff_Exports(t *testing.T) {
	const cert = "-----BEGIN CERTIFICATE-----"
	certHash := types.MakeHash(cert)
	exportCert := &state.Export{Node: "gw", Capability: "org/proxy", Path: "ca/cert"}

	// the capability in state.json has the store written by the last apply,
	// and the one in the target has none
	appliedProxy := &cap.Capability{
		Version: "1.0.0",
		Params:  types.Params{"port": "3128"},
		Store:   types.Dict{"ca": map[string]any{"cert": cert, "other": "another value"}},
	}
	targetProxy := &cap.Capability{Version: "1.0.0", Params: types.Params{"port": "3128"}}
	initial := exportFixture{proxy: appliedProxy, export: exportCert, imported: certHash}

	tests := []struct {
		name    string
		initial exportFixture
		target  exportFixture
		// the capabilities of the construct diff of each stage
		wantStage map[string]map[string]state.DifferenceStatus
		wantMain  map[string]map[string]state.DifferenceStatus
		wantErr   bool
	}{
		{
			name:    "unchanged export is not a change",
			initial: initial,
			target:  exportFixture{proxy: targetProxy, export: exportCert},
		},
		{
			name:     "changed value of the export is an update",
			initial:  exportFixture{proxy: appliedProxy, export: exportCert, imported: types.MakeHash("old cert")},
			target:   exportFixture{proxy: targetProxy, export: exportCert},
			wantMain: map[string]map[string]state.DifferenceStatus{"cp": {"org/trust": {Reason: state.ReasonUpdate}}},
		},
		{
			// the value is read with the definition in the target
			name:    "changed definition of the export is an update",
			initial: initial,
			target: exportFixture{proxy: targetProxy,
				export: &state.Export{Node: "gw", Capability: "org/proxy", Path: "ca/other"}},
			wantMain: map[string]map[string]state.DifferenceStatus{"cp": {"org/trust": {Reason: state.ReasonUpdate}}},
		},
		{
			// the store of the source may change in this plan
			name:    "export from an updated capability is deferred",
			initial: initial,
			target: exportFixture{proxy: &cap.Capability{Version: "1.0.0", Params: types.Params{"port": "8080"}},
				export: exportCert},
			wantStage: map[string]map[string]state.DifferenceStatus{"gw": {"org/proxy": {Reason: state.ReasonUpdate}}},
			wantMain:  map[string]map[string]state.DifferenceStatus{"cp": {"org/trust": {Reason: state.ReasonDeferred}}},
		},
		{
			name:      "export from a new stage is deferred",
			initial:   exportFixture{imported: certHash},
			target:    exportFixture{proxy: targetProxy, export: exportCert},
			wantStage: map[string]map[string]state.DifferenceStatus{"gw": {"org/proxy": {Reason: state.ReasonNone}}},
			wantMain:  map[string]map[string]state.DifferenceStatus{"cp": {"org/trust": {Reason: state.ReasonDeferred}}},
		},
		{
			// the store does not change in this plan, so the path never appears
			name:    "path not in the store of an unchanged capability is an error",
			initial: initial,
			target: exportFixture{proxy: targetProxy,
				export: &state.Export{Node: "gw", Capability: "org/proxy", Path: "ca/missing"}},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Planner{mode: plan.ModeDefault, initial: tt.initial.state(), target: tt.target.state()}

			got, err := p.computeDiff([]string{exportStage, state.MainStageName})
			if (err != nil) != tt.wantErr {
				t.Fatalf("computeDiff() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}

			if caps := got[exportStage].Construct.Capability.Node; !reflect.DeepEqual(caps, tt.wantStage) {
				t.Errorf("capabilities of %s = %v, want %v", exportStage, caps, tt.wantStage)
			}
			if caps := got[state.MainStageName].Construct.Capability.Node; !reflect.DeepEqual(caps, tt.wantMain) {
				t.Errorf("capabilities of %s = %v, want %v", state.MainStageName, caps, tt.wantMain)
			}
		})
	}
}
