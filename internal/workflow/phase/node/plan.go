// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package phase_node

import (
	"fmt"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/workflow"
	"github.com/sony/niwashi/internal/workflow/planner"
)

type NodeCapPlanner struct{}

func (p *NodeCapPlanner) BuildVertices(ctx planner.Context) error {
	return planner.BuildCapabilityVertices(
		ctx,
		workflow.PhaseNode,
		ctx.Diff().Capability.Node,
		func(name string) (cap.CapabilityList, error) {
			node := ctx.StageView().GetNode(name)
			if node == nil {
				return nil, fmt.Errorf("failed to find node %q in state", name)
			}
			return node.Capabilities, nil
		},
	)
}

func (p *NodeCapPlanner) BuildEdges(ctx planner.Context, v workflow.Vertex) error {
	vtx := v.(*planner.RecipeDagVertex)
	return vtx.BuildRequiresEdge(ctx)
}

func (p *NodeCapPlanner) CanOmit() bool {
	return false
}
