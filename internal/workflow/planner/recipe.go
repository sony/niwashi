// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package planner

import (
	"errors"
	"fmt"
	"maps"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/cmap"
	"github.com/sony/niwashi/internal/logger"
	"github.com/sony/niwashi/internal/recipe"
	"github.com/sony/niwashi/internal/state"
	"github.com/sony/niwashi/internal/types"
	"github.com/sony/niwashi/internal/workflow"
)

type RecipeDagVertex struct {
	Id   string
	Data types.Dict
}

func (d *RecipeDagVertex) GetKind() (string, error) {
	kind, _, err := workflow.ParseId(d.GetId())
	if err != nil {
		return "", err
	}
	return kind, nil
}

func (d *RecipeDagVertex) GetId() string {
	return d.Id
}

func (d *RecipeDagVertex) GetData() any {
	return d.Data
}

func NewRecipeDagVertex(
	phase,
	target string,
	r *recipe.Recipe,
	params types.Dict,
	f cmap.RecipeFinder,
	baseVertexData map[string]any,
	imports types.Imports) (*RecipeDagVertex, error) {
	fqid := r.Fqid()

	data := maps.Clone(baseVertexData)
	if data == nil {
		data = make(map[string]any)
	}
	if params != nil {
		data["params"] = params
	}
	if imports != nil {
		data["import"] = imports
	}

	switch phase {
	case workflow.PhaseHost:
		target = ""
	case workflow.PhaseInfra, workflow.PhaseNode, workflow.PhaseCluster:
		if target == "" {
			return nil, fmt.Errorf("target is required for phase %q recipe %q", phase, fqid)
		}
	default:
		return nil, fmt.Errorf("unknown phase %q for recipe %q", phase, fqid)
	}

	return &RecipeDagVertex{
		Id:   workflow.MakeId(phase, fqid, target),
		Data: data,
	}, nil
}

func (v *RecipeDagVertex) GetRecipe(f cmap.RecipeFinder) (*recipe.Recipe, error) {
	phase, options, err := workflow.ParseId(v.GetId())
	if err != nil {
		return nil, err
	}
	switch phase {
	case workflow.PhaseHost, workflow.PhaseInfra, workflow.PhaseNode, workflow.PhaseCluster:
		return f.FindRecipe(options[0])
	default:
		return nil, fmt.Errorf("unknown vertex type: %T", v)
	}
}

func (v *RecipeDagVertex) GetTarget() string {
	phase, options, err := workflow.ParseId(v.GetId())
	if err != nil {
		return ""
	}

	switch phase {
	case workflow.PhaseHost:
		return ""
	case workflow.PhaseInfra, workflow.PhaseNode, workflow.PhaseCluster:
		return options[1]
	default:
		return ""
	}
}

func (v *RecipeDagVertex) GetRequireVertices(ctx Context, require string) ([]*RecipeDagVertex, error) {

	req, err := ctx.FindRecipe(require)
	if err != nil {
		return nil, errors.Join(err, fmt.Errorf("failed to find required recipe %q", require))
	}

	src, err := v.GetRecipe(ctx)
	if err != nil {
		return nil, err
	}
	if !workflow.CanDepends(src.Kind, req.Kind) {
		return nil, fmt.Errorf("recipe %q with scope %q cannot depend on recipe %q with scope %q", src.Fqid(), src.Kind, req.Fqid(), req.Kind)
	}

	switch req.Kind {
	case workflow.PhaseHost:
		vtx, err := NewRecipeDagVertex(workflow.PhaseHost, "", req, nil, ctx, nil, nil)
		if err != nil {
			return nil, err
		}
		return []*RecipeDagVertex{vtx}, nil
	case workflow.PhaseNode:
		switch src.Kind {
		case workflow.PhaseNode:
			// Case1: Node recipe -> Node recipe
			// Same node target
			vtx, err := NewRecipeDagVertex(workflow.PhaseNode, v.GetTarget(), req, nil, ctx, nil, nil)
			if err != nil {
				return nil, err
			}
			return []*RecipeDagVertex{vtx}, nil
		case workflow.PhaseCluster:
			// Case2: Cluster recipe -> Node recipe
			// when cluster recipe depends on node recipe, add for all nodes in the cluster
			t := v.GetTarget()
			cluster := ctx.StageView().GetCluster(t)
			if cluster == nil {
				return nil, fmt.Errorf("failed to find cluster %q in state", t)
			}

			vertices := make([]*RecipeDagVertex, 0, len(cluster.Nodes))
			for node := range cluster.Nodes {
				vtx, err := NewRecipeDagVertex(workflow.PhaseNode, node, req, nil, ctx, nil, nil)
				if err != nil {
					return nil, err
				}

				vertices = append(vertices, vtx)
			}
			return vertices, nil
		}
	case workflow.PhaseCluster:
		vtx, err := NewRecipeDagVertex(workflow.PhaseCluster, v.GetTarget(), req, nil, ctx, nil, nil)
		if err != nil {
			return nil, err
		}
		return []*RecipeDagVertex{vtx}, nil
	}

	return nil, fmt.Errorf("recipe %q has unknown kind %q", req.Fqid(), req.Kind)
}

func (v *RecipeDagVertex) BuildRequiresEdge(ctx Context) error {
	recipe, err := v.GetRecipe(ctx)
	if err != nil {
		return errors.Join(err, fmt.Errorf("recipe is nil for vertex %q", v.GetId()))
	}

	worklist := make([]*RecipeDagVertex, 0, len(recipe.Spec.Requires))
	worklist = append(worklist, v)
	for len(worklist) > 0 {
		// pop
		current := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]

		r, err := current.GetRecipe(ctx)
		if err != nil {
			return errors.Join(err, fmt.Errorf("recipe is nil for vertex %q", current.GetId()))
		}

		for _, req := range r.Spec.Requires {
			// Create Vertex at first
			reqVertices, err := current.GetRequireVertices(ctx, req.Name)
			if err != nil {
				return err
			}

			for _, reqVtx := range reqVertices {
				if proceed, err := addVertexLink(ctx, current, reqVtx); err != nil {
					return err
				} else if proceed {
					worklist = append(worklist, reqVtx)
				}
			}
		}
	}

	return nil
}

func addVertexLink(ctx Context, current *RecipeDagVertex, vertex *RecipeDagVertex) (bool, error) {
	selfKind, err := current.GetKind()
	if err != nil {
		return false, err
	}
	targetKind, err := vertex.GetKind()
	if err != nil {
		return false, err
	}

	proceed := false

	// host <- host: add vertex and edge to the _init graph
	// host <- any: add vertex to the _init graph. no edge because the stage is different
	// any <- any: add vertex and edge to the current DagGraph

	if targetKind == workflow.PhaseHost {
		g := ctx.InitGraph()

		if !g.HasVertex(vertex.GetId()) {
			g.AddVertex(vertex)
			proceed = true
		}

		// Add edge if both are hosts
		if selfKind == workflow.PhaseHost {
			g.AddEdge(vertex, current)
		}

	} else {
		// no vertex exists in the current DagGraph
		if !ctx.HasVertex(vertex.GetId()) {

			// Recipe is already processed, so we don't need to handle it anymore.
			if vertex.isContainedIn(ctx) {
				return false, nil
			}

			ctx.AddVertex(vertex)
			proceed = true
		}
		ctx.AddEdge(vertex, current)
	}

	return proceed, nil
}

func (v *RecipeDagVertex) isContainedIn(ctx Context) bool {
	kind, err := v.GetKind()
	if err != nil {
		logger.Error("failed to get kind for vertex", "vertex", v.GetId(), "error", err)
		return false
	}

	switch kind {
	case workflow.PhaseNode:
		return v.isContainedInNodeCap(ctx)
	case workflow.PhaseCluster:
		return v.isContainedInClusterCap(ctx)
	default:
		// workflow.PhaseHost and workflow.PhaseInfra are not supported now
		return false
	}
}

func (v *RecipeDagVertex) isContainedInNodeCap(ctx Context) bool {
	baseState := ctx.BaseStageView()
	if baseState == nil {
		return false
	}

	r, err := v.GetRecipe(ctx)
	if err != nil {
		return false
	}

	node := baseState.GetNode(v.GetTarget())
	if node == nil {
		return false
	}

	_, ok := node.Capabilities[r.Metadata.Id]
	return ok
}

func (v *RecipeDagVertex) isContainedInClusterCap(ctx Context) bool {
	baseState := ctx.BaseStageView()
	if baseState == nil {
		return false
	}

	r, err := v.GetRecipe(ctx)
	if err != nil {
		return false
	}

	cluster := baseState.GetCluster(v.GetTarget())
	if cluster == nil {
		return false
	}

	_, ok := cluster.Capabilities[r.Metadata.Id]
	return ok
}

func ResolveToolAlias(operation string, finder cmap.RecipeFinder, r *recipe.Recipe) error {

	tasks := r.FilterTasks(func(t *recipe.Task) bool {
		return t.Operation == operation && t.Action.ActionType == recipe.ToolRunActionType
	})

	var err error

	// tool alias resolution
	for _, t := range tasks {

		if t.Action.Spec == nil {
			err = errors.Join(err, fmt.Errorf("tool.run is nil for task %q in recipe %q", t.Name, r.Fqid()))
			continue
		}

		spec, ok := t.Action.Spec.(*recipe.ToolRunSpec)
		if !ok {
			err = errors.Join(err, fmt.Errorf("invalid tool run action spec for task %q in recipe %q", t.Name, r.Fqid()))
			continue
		}

		// Validation
		ar, e := finder.FindRecipeAsAdapter(spec.ToolRef)
		if e != nil {
			err = errors.Join(err, fmt.Errorf("failed to find adapter recipe %q for task %q in recipe %q: %w", spec.ToolRef, t.Name, r.Fqid(), e))
			continue
		}

		_, err = ar.GetAdapter().FindTaskByCommand(spec.Command)
		if err != nil {
			err = errors.Join(err, fmt.Errorf("failed to find task by command %q in adapter recipe %q for task %q in recipe %q: %w", spec.Command, spec.ToolRef, t.Name, r.Fqid(), err))
			continue
		}
	}

	return err
}

func GetTaskCount(op string, r *recipe.Recipe) int {
	count := 0

	for _, t := range r.Spec.Tasks {
		if t.Operation == op {
			count++
		}
	}

	return count
}

func BuildCapabilityVertices(
	ctx Context,
	phase string,
	capsDiff map[string]map[string]state.DifferenceStatus,
	getCapabilityList func(string) (cap.CapabilityList, error)) error {

	// Capabilities
	for name, caps := range capsDiff {

		capabilities, err := getCapabilityList(name)
		if err != nil {
			return err
		}

		for capId, status := range caps {

			c := capabilities.Find(capId)
			if c == nil {
				return fmt.Errorf("failed to find capability %q in %s %q", capId, phase, name)
			}

			r, err := ctx.FindRecipe(c.SearchId(capId))
			if err != nil {
				return err
			}

			operation, err := state.OperationFor(ctx.Operation(), status.Reason)
			if err != nil {
				return err
			}

			// if no tasks are generated, skip this vertex
			if operation == recipe.OperationUpdate &&
				GetTaskCount(operation, r) == 0 {
				logger.Warn("capability changed but its recipe has no update tasks; the change is not applied", "capability", capId, phase, name)
				ctx.AddSkippedRecipe(phase, name, r.Fqid())
				continue
			}

			err = ResolveToolAlias(operation, ctx, r)
			if err != nil {
				return err
			}

			vtx, err := NewRecipeDagVertex(
				phase,
				name,
				r,
				c.Params,
				ctx,
				status.ToVertexData(),
				c.Import)
			if err != nil {
				return err
			}

			ctx.AddVertex(vtx)
		}
	}

	return nil
}
