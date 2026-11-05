// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package planner_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/cmap"
	"github.com/sony/niwashi/internal/node"
	"github.com/sony/niwashi/internal/recipe"
	"github.com/sony/niwashi/internal/state"
	"github.com/sony/niwashi/internal/types"
	"github.com/sony/niwashi/internal/workflow"
	_ "github.com/sony/niwashi/internal/workflow/phase/node" // registers workflow.PhaseNode into phaseData via init()
	"github.com/sony/niwashi/internal/workflow/planner"
)

type mockFinder struct {
	adapters map[string]*recipe.Recipe
}

func (f *mockFinder) FindRecipe(fqid string) (*recipe.Recipe, error) {
	return nil, nil
}

func (f *mockFinder) FindRecipeAsAdapter(fqid string) (*recipe.Recipe, error) {
	if r, ok := f.adapters[fqid]; ok {
		return r, nil
	}
	return nil, fmt.Errorf("adapter recipe %q not found", fqid)
}

// fakeRecipeFinder resolves recipes by both their FQID (id@version, used by
// RecipeDagVertex.GetRecipe) and their bare id (used by Require.Name).
type fakeRecipeFinder struct {
	recipes map[string]*recipe.Recipe
}

func newFakeRecipeFinder(recipes ...*recipe.Recipe) *fakeRecipeFinder {
	f := &fakeRecipeFinder{recipes: map[string]*recipe.Recipe{}}
	for _, r := range recipes {
		f.recipes[r.Fqid()] = r
		f.recipes[r.Metadata.Id] = r
	}
	return f
}

func (f *fakeRecipeFinder) FindRecipe(n string) (*recipe.Recipe, error) {
	if r, ok := f.recipes[n]; ok {
		return r, nil
	}
	return nil, fmt.Errorf("recipe not found: %q", n)
}

func (f *fakeRecipeFinder) FindRecipeAsAdapter(n string) (*recipe.Recipe, error) {
	return nil, fmt.Errorf("not supported")
}

func newFixtureRecipe(kind, id string, requires ...string) *recipe.Recipe {
	r := &recipe.Recipe{
		Kind:     kind,
		Metadata: &recipe.Metadata{Id: id, Version: "1.0.0"},
		Spec:     &recipe.Spec{},
	}
	for _, req := range requires {
		r.Spec.Requires = append(r.Spec.Requires, &recipe.Require{Name: req})
	}
	r.SetDefaults()
	return r
}

func newEmptyState() *state.State {
	return &state.State{
		Stage: state.Stage{
			Inventory: &state.Inventory{
				Nodes: map[string]*node.Node{},
			},
		},
	}
}

func hasEdge(g *workflow.DagGraph, fromId, toId string) bool {
	for _, e := range g.Edges {
		if e.From.GetId() == fromId && e.To.GetId() == toId {
			return true
		}
	}
	return false
}

// TestNewRecipeDagVertex_DoesNotShareBaseVertexData checks that vertices built
// from the same base vertex data, such as the "update" flag of an update diff,
// keep their own params and import.
func TestNewRecipeDagVertex_DoesNotShareBaseVertexData(t *testing.T) {
	r := newFixtureRecipe(recipe.KindNode, "test/node-capability")
	base := map[string]any{"update": true}

	v1, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node1", r,
		types.Dict{"memory": "2048"}, nil, base, types.Imports{"ca": {From: "proxy_ca_cert"}})
	if err != nil {
		t.Fatalf("NewRecipeDagVertex() error = %v", err)
	}
	v2, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node2", r,
		types.Dict{"memory": "4096"}, nil, base, nil)
	if err != nil {
		t.Fatalf("NewRecipeDagVertex() error = %v", err)
	}

	want1 := types.Dict{
		"update": true,
		"params": types.Dict{"memory": "2048"},
		"import": types.Imports{"ca": {From: "proxy_ca_cert"}},
	}
	if !reflect.DeepEqual(v1.Data, want1) {
		t.Errorf("data of node1 = %v, want %v", v1.Data, want1)
	}
	want2 := types.Dict{
		"update": true,
		"params": types.Dict{"memory": "4096"},
	}
	if !reflect.DeepEqual(v2.Data, want2) {
		t.Errorf("data of node2 = %v, want %v", v2.Data, want2)
	}
	if want := map[string]any{"update": true}; !reflect.DeepEqual(base, want) {
		t.Errorf("base vertex data = %v, want unchanged %v", base, want)
	}
}

func TestRecipeDagVertex_BuildRequiresEdge_ReusesExistingVertex(t *testing.T) {
	lib := newFixtureRecipe(recipe.KindNode, "org/lib")
	app := newFixtureRecipe(recipe.KindNode, "org/app", "org/lib")
	finder := newFakeRecipeFinder(lib, app)

	ctx, err := planner.NewContext(recipe.OperationConstruct, finder).WithStage(state.MainStageName, newEmptyState(), newEmptyState(), nil)
	if err != nil {
		t.Fatalf("NewContext failed: %v", err)
	}

	// Simulate BuildVertices having already added a properly-configured
	// vertex for lib (e.g. carrying real params from the diff walk, or the
	// "update" flag). The auto-expansion in BuildRequiresEdge must not
	// clobber this with a plain, param-less vertex for the same recipe.
	existingLibVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", lib, types.Dict{"memory": "4096"}, finder, nil, nil)
	if err != nil {
		t.Fatalf("failed to build fixture vertex: %v", err)
	}
	ctx.AddVertex(existingLibVtx)

	appVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", app, nil, finder, nil, nil)
	if err != nil {
		t.Fatalf("failed to build fixture vertex: %v", err)
	}

	if err := appVtx.BuildRequiresEdge(ctx); err != nil {
		t.Fatalf("BuildRequiresEdge() failed: %v", err)
	}

	var libVtx workflow.Vertex
	for _, v := range ctx.Graph().GetVertices() {
		if v.GetId() == existingLibVtx.GetId() {
			libVtx = v
		}
	}
	if libVtx == nil {
		t.Fatalf("expected vertex %q to still be in the graph", existingLibVtx.GetId())
	}
	if !reflect.DeepEqual(libVtx.GetData(), existingLibVtx.GetData()) {
		t.Errorf("existing vertex was overwritten: got Data=%#v, want unchanged Data=%#v", libVtx.GetData(), existingLibVtx.GetData())
	}
	if !hasEdge(ctx.Graph(), existingLibVtx.GetId(), appVtx.GetId()) {
		t.Errorf("expected an edge from %q to %q", existingLibVtx.GetId(), appVtx.GetId())
	}
}

func TestRecipeDagVertex_BuildRequiresEdge_SkipsAlreadySatisfiedDependency(t *testing.T) {
	lib := newFixtureRecipe(recipe.KindNode, "org/lib")
	app := newFixtureRecipe(recipe.KindNode, "org/app", "org/lib")
	finder := newFakeRecipeFinder(lib, app)

	baseState := &state.State{
		Stage: state.Stage{
			Inventory: &state.Inventory{
				Nodes: map[string]*node.Node{
					"node-1": {Capabilities: cap.CapabilityList{"org/lib": &cap.Capability{}}},
				},
			},
		},
	}

	ctx, err := planner.NewContext(recipe.OperationConstruct, finder).WithStage(state.MainStageName, newEmptyState(), baseState, nil)
	if err != nil {
		t.Fatalf("NewContext failed: %v", err)
	}

	appVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", app, nil, finder, nil, nil)
	if err != nil {
		t.Fatalf("failed to build fixture vertex: %v", err)
	}

	if err := appVtx.BuildRequiresEdge(ctx); err != nil {
		t.Fatalf("BuildRequiresEdge() failed: %v", err)
	}

	libId := workflow.MakeId(workflow.PhaseNode, lib.Fqid(), "node-1")
	if ctx.Graph().HasVertex(libId) {
		t.Errorf("expected no vertex to be created for a dependency already satisfied in the base state")
	}
	if len(ctx.Graph().Edges) != 0 {
		t.Errorf("expected no edges when the dependency is already satisfied, got %d", len(ctx.Graph().Edges))
	}
}

func TestRecipeDagVertex_BuildRequiresEdge_AddsGenuinelyNewDependencyRecursively(t *testing.T) {
	osRecipe := newFixtureRecipe(recipe.KindNode, "org/os")
	lib := newFixtureRecipe(recipe.KindNode, "org/lib", "org/os")
	app := newFixtureRecipe(recipe.KindNode, "org/app", "org/lib")
	finder := newFakeRecipeFinder(osRecipe, lib, app)

	ctx, err := planner.NewContext(recipe.OperationConstruct, finder).WithStage(state.MainStageName, newEmptyState(), newEmptyState(), nil)
	if err != nil {
		t.Fatalf("NewContext failed: %v", err)
	}

	appVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", app, nil, finder, nil, nil)
	if err != nil {
		t.Fatalf("failed to build fixture vertex: %v", err)
	}

	if err := appVtx.BuildRequiresEdge(ctx); err != nil {
		t.Fatalf("BuildRequiresEdge() failed: %v", err)
	}

	libId := workflow.MakeId(workflow.PhaseNode, lib.Fqid(), "node-1")
	osId := workflow.MakeId(workflow.PhaseNode, osRecipe.Fqid(), "node-1")

	if !ctx.Graph().HasVertex(libId) {
		t.Errorf("expected a new vertex to be added for the genuinely new dependency %q", libId)
	}
	if !ctx.Graph().HasVertex(osId) {
		t.Errorf("expected the transitive dependency %q to also be processed", osId)
	}
	if !hasEdge(ctx.Graph(), libId, appVtx.GetId()) {
		t.Errorf("expected an edge from %q to %q", libId, appVtx.GetId())
	}
	if !hasEdge(ctx.Graph(), osId, libId) {
		t.Errorf("expected an edge from %q to %q", osId, libId)
	}
}

func newDummyRecipe() *recipe.Recipe {
	r := &recipe.Recipe{}
	r.SetDefaults()

	r.Spec.Tasks = []*recipe.Task{
		{
			Name:      "task1",
			Operation: "dummy1",
		},
		{
			Name:      "task2",
			Operation: "dummy2",
		},
	}

	return r
}

type dummyActionSpec struct{}

func (s *dummyActionSpec) GetEnvTpl() map[string]string {
	return nil
}
func (s *dummyActionSpec) Validate() error {
	return nil
}

func TestResolveToolAlias(t *testing.T) {
	tests := []struct {
		name string // description of this test case
		// Named input parameters for target function.
		operation string
		finder    cmap.RecipeFinder
		r         *recipe.Recipe
		wantErr   bool
	}{
		{
			name:      "no tasks",
			operation: "construct",
			finder:    &mockFinder{},
			r:         newDummyRecipe(),
			wantErr:   false,
		},
		{
			name:      "tool.run with nil spec",
			operation: "construct",
			finder:    &mockFinder{},
			r: func() *recipe.Recipe {
				r := newDummyRecipe()
				r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{
					Name:      "task3",
					Operation: "construct",
					Action: recipe.Action{
						ActionType: recipe.ToolRunActionType,
						Spec:       nil,
					},
				})
				return r
			}(),
			wantErr: true,
		},
		{
			name:      "tool.run with invalid spec",
			operation: "construct",
			finder:    &mockFinder{},
			r: func() *recipe.Recipe {
				r := newDummyRecipe()
				r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{
					Name:      "task3",
					Operation: "construct",
					Action: recipe.Action{
						ActionType: recipe.ToolRunActionType,
						Spec:       &dummyActionSpec{},
					},
				})
				return r
			}(),
			wantErr: true,
		},
		{
			name:      "find error in FindRecipeAsAdapter",
			operation: "construct",
			finder:    &mockFinder{},
			r: func() *recipe.Recipe {
				r := newDummyRecipe()
				r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{
					Name:      "task3",
					Operation: "construct",
					Action: recipe.Action{
						ActionType: recipe.ToolRunActionType,
						Spec: &recipe.ToolRunSpec{
							ToolRef: "nonexistent_adapter",
						},
					},
				})
				return r
			}(),
			wantErr: true,
		},
		{
			name:      "find error in FindTaskByCommand",
			operation: "construct",
			finder: &mockFinder{
				adapters: map[string]*recipe.Recipe{
					"existent_adapter": func() *recipe.Recipe {
						r := &recipe.Recipe{
							Kind: "adapter",
						}
						r.SetDefaults()
						return r
					}(),
				},
			},
			r: func() *recipe.Recipe {
				r := newDummyRecipe()
				r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{
					Name:      "task3",
					Operation: "construct",
					Action: recipe.Action{
						ActionType: recipe.ToolRunActionType,
						Spec: &recipe.ToolRunSpec{
							ToolRef: "existent_adapter",
							Command: "nonexistent_command",
						},
					},
				})
				return r
			}(),
			wantErr: true,
		},
		{
			name:      "succeed to resolve tool alias",
			operation: "construct",
			finder: &mockFinder{
				adapters: map[string]*recipe.Recipe{
					"existent_adapter": func() *recipe.Recipe {
						r := &recipe.Recipe{
							Kind: "adapter",
						}
						r.SetDefaults()

						r.Spec.Commands = map[string]*recipe.Command{
							"existent_command": {
								Task: "existent_task",
							},
						}
						r.Spec.Tasks = []*recipe.Task{
							{
								Name: "existent_task",
							},
						}
						return r
					}(),
				},
			},
			r: func() *recipe.Recipe {
				r := newDummyRecipe()
				r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{
					Name:      "task3",
					Operation: "construct",
					Action: recipe.Action{
						ActionType: recipe.ToolRunActionType,
						Spec: &recipe.ToolRunSpec{
							ToolRef: "existent_adapter",
							Command: "existent_command",
						},
					},
				})
				return r
			}(),
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotErr := planner.ResolveToolAlias(tt.operation, tt.finder, tt.r)
			if gotErr != nil {
				if !tt.wantErr {
					t.Errorf("ResolveToolAlias() failed: %v", gotErr)
				}
				return
			}
			if tt.wantErr {
				t.Fatal("ResolveToolAlias() succeeded unexpectedly")
			}
		})
	}
}

func TestRecipeDagVertex_BuildRequiresEdge_AddsHostVertexToInitGraph(t *testing.T) {
	host := newFixtureRecipe(recipe.KindHost, "org/host-tool")
	app := newFixtureRecipe(recipe.KindNode, "org/app", "org/host-tool")
	finder := newFakeRecipeFinder(host, app)

	ctx, err := planner.NewContext(recipe.OperationConstruct, finder).WithStage(state.MainStageName, newEmptyState(), newEmptyState(), nil)
	if err != nil {
		t.Fatalf("NewContext failed: %v", err)
	}

	appVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", app, nil, finder, nil, nil)
	if err != nil {
		t.Fatalf("failed to build fixture vertex: %v", err)
	}
	ctx.AddVertex(appVtx)

	if err := appVtx.BuildRequiresEdge(ctx); err != nil {
		t.Fatalf("BuildRequiresEdge() failed: %v", err)
	}

	hostId := workflow.MakeId(workflow.PhaseHost, host.Fqid(), "")
	initGraph := ctx.InitGraph().(*workflow.DagGraph)

	if !initGraph.HasVertex(hostId) {
		t.Errorf("expected the host vertex %q to be added to the init graph", hostId)
	}
	if ctx.Graph().HasVertex(hostId) {
		t.Errorf("expected the host vertex %q not to be added to the stage graph", hostId)
	}
	// the host vertex runs in another stage, so no edge links it to the node vertex
	if len(ctx.Graph().Edges) != 0 || len(initGraph.Edges) != 0 {
		t.Errorf("expected no edges, got stage graph %v, init graph %v", ctx.Graph().Edges, initGraph.Edges)
	}
}

func TestRecipeDagVertex_BuildRequiresEdge_SharesHostVertexAcrossStages(t *testing.T) {
	host := newFixtureRecipe(recipe.KindHost, "org/host-tool")
	app := newFixtureRecipe(recipe.KindNode, "org/app", "org/host-tool")
	finder := newFakeRecipeFinder(host, app)

	s := newEmptyState()
	s.Stages = state.Stages{"bootstrap": {Inventory: &state.Inventory{Nodes: map[string]*node.Node{}}}}
	root := planner.NewContext(recipe.OperationConstruct, finder)

	initGraph := root.InitGraph().(*workflow.DagGraph)
	for _, stage := range []string{"bootstrap", state.MainStageName} {
		ctx, err := root.WithStage(stage, s, nil, nil)
		if err != nil {
			t.Fatalf("WithStage(%q) failed: %v", stage, err)
		}
		appVtx, err := planner.NewRecipeDagVertex(workflow.PhaseNode, "node-1", app, nil, finder, nil, nil)
		if err != nil {
			t.Fatalf("failed to build fixture vertex: %v", err)
		}
		ctx.AddVertex(appVtx)
		if err := appVtx.BuildRequiresEdge(ctx); err != nil {
			t.Fatalf("BuildRequiresEdge() in stage %q failed: %v", stage, err)
		}
		if ctx.InitGraph() != root.InitGraph() {
			t.Errorf("stage %q must share the init graph of the root context", stage)
		}
	}

	hostId := workflow.MakeId(workflow.PhaseHost, host.Fqid(), "")
	if len(initGraph.Vertices) != 1 || !initGraph.HasVertex(hostId) {
		t.Errorf("init graph vertices = %v, want only %q", initGraph.Vertices, hostId)
	}
}

// newRecipeWithTasks returns a node recipe with one task for each operation.
func newRecipeWithTasks(id string, operations ...string) *recipe.Recipe {
	r := newFixtureRecipe(recipe.KindNode, id)
	for _, op := range operations {
		r.Spec.Tasks = append(r.Spec.Tasks, &recipe.Task{Name: op, Operation: op})
	}
	return r
}

// buildCapabilityVertices builds the vertices of the capabilities of node1 in
// a context of the operation, and returns the context.
func buildCapabilityVertices(t *testing.T, op string, caps cap.CapabilityList, diff map[string]state.DifferenceStatus) (planner.Context, error) {
	t.Helper()
	finder := newFakeRecipeFinder(
		newRecipeWithTasks("org/app", recipe.OperationConstruct, recipe.OperationUpdate, recipe.OperationDestruct),
		newRecipeWithTasks("org/no-update", recipe.OperationConstruct, recipe.OperationDestruct),
	)
	ctx, err := planner.NewContext(op, finder).WithStage(state.MainStageName, newEmptyState(), newEmptyState(), nil)
	if err != nil {
		t.Fatalf("WithStage() error = %v", err)
	}
	err = planner.BuildCapabilityVertices(ctx, workflow.PhaseNode,
		map[string]map[string]state.DifferenceStatus{"node1": diff},
		func(name string) (cap.CapabilityList, error) {
			if name != "node1" {
				return nil, fmt.Errorf("unexpected node %q", name)
			}
			return caps, nil
		})
	return ctx, err
}

func vertexData(g workflow.Graph) map[string]any {
	data := map[string]any{}
	for _, v := range g.GetVertices() {
		data[v.GetId()] = v.GetData()
	}
	return data
}

func TestBuildCapabilityVertices(t *testing.T) {
	appJob := workflow.MakeId(workflow.PhaseNode, "org/app@1.0.0", "node1")
	noUpdateJob := workflow.MakeId(workflow.PhaseNode, "org/no-update@1.0.0", "node1")
	caps := cap.CapabilityList{
		"org/app":       {Version: "1.0.0", Params: types.Params{"memory": "2048"}},
		"org/no-update": {Version: "1.0.0"},
	}

	tests := []struct {
		name string
		op   string
		diff map[string]state.DifferenceStatus
		// the data of each vertex built, keyed by vertex ID
		want        map[string]any
		wantSkipped []string
	}{
		{
			name: "construct without reason",
			op:   recipe.OperationConstruct,
			diff: map[string]state.DifferenceStatus{"org/app": {}, "org/no-update": {}},
			want: map[string]any{
				appJob:      types.Dict{"params": types.Dict{"memory": "2048"}},
				noUpdateJob: types.Dict{},
			},
		},
		{
			name: "update with an update task",
			op:   recipe.OperationConstruct,
			diff: map[string]state.DifferenceStatus{"org/app": {Reason: state.ReasonUpdate}},
			want: map[string]any{
				appJob: types.Dict{"reason": state.ReasonUpdate, "params": types.Dict{"memory": "2048"}},
			},
		},
		{
			name: "deferred with an update task",
			op:   recipe.OperationConstruct,
			diff: map[string]state.DifferenceStatus{"org/app": {Reason: state.ReasonDeferred}},
			want: map[string]any{
				appJob: types.Dict{"reason": state.ReasonDeferred, "params": types.Dict{"memory": "2048"}},
			},
		},
		{
			// the change cannot be applied, so it is pending instead of a vertex
			name:        "update without an update task",
			op:          recipe.OperationConstruct,
			diff:        map[string]state.DifferenceStatus{"org/no-update": {Reason: state.ReasonUpdate}},
			want:        map[string]any{},
			wantSkipped: []string{noUpdateJob},
		},
		{
			name: "construct and update in one diff",
			op:   recipe.OperationConstruct,
			diff: map[string]state.DifferenceStatus{
				"org/app":       {Reason: state.ReasonUpdate},
				"org/no-update": {},
			},
			want: map[string]any{
				appJob:      types.Dict{"reason": state.ReasonUpdate, "params": types.Dict{"memory": "2048"}},
				noUpdateJob: types.Dict{},
			},
		},
		{
			name: "destruct",
			op:   recipe.OperationDestruct,
			diff: map[string]state.DifferenceStatus{"org/app": {}, "org/no-update": {}},
			want: map[string]any{
				appJob:      types.Dict{"params": types.Dict{"memory": "2048"}},
				noUpdateJob: types.Dict{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, err := buildCapabilityVertices(t, tt.op, caps, tt.diff)
			if err != nil {
				t.Fatalf("BuildCapabilityVertices() error = %v", err)
			}
			if got := vertexData(ctx.Graph()); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("vertices = %v, want %v", got, tt.want)
			}
			skipped := ctx.(interface{ SkippedRecipe() []string }).SkippedRecipe()
			if !slices.Equal(skipped, tt.wantSkipped) {
				t.Errorf("skipped recipes = %v, want %v", skipped, tt.wantSkipped)
			}
		})
	}

	errorTests := []struct {
		name string
		diff map[string]state.DifferenceStatus
	}{
		{name: "unknown reason", diff: map[string]state.DifferenceStatus{"org/app": {Reason: "upgrade"}}},
		{name: "capability not on the node", diff: map[string]state.DifferenceStatus{"org/missing": {}}},
	}
	for _, tt := range errorTests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := buildCapabilityVertices(t, recipe.OperationConstruct, caps, tt.diff); err == nil {
				t.Errorf("BuildCapabilityVertices() error = nil, want an error")
			}
		})
	}
}
