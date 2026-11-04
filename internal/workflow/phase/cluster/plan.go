// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package phase_cluster

import (
	"fmt"

	"github.com/sony/niwashi/internal/cap"
	"github.com/sony/niwashi/internal/workflow"
	"github.com/sony/niwashi/internal/workflow/planner"
)

type ClusterCapPlanner struct{}

func (p *ClusterCapPlanner) BuildVertices(ctx planner.Context) error {
	return planner.BuildCapabilityVertices(
		ctx,
		workflow.PhaseCluster,
		ctx.Diff().Capability.Cluster,
		func(name string) (cap.CapabilityList, error) {
			cluster := ctx.StageView().GetCluster(name)
			if cluster == nil {
				return nil, fmt.Errorf("failed to find cluster %q in state", name)
			}
			return cluster.Capabilities, nil
		},
	)
}

func (p *ClusterCapPlanner) BuildEdges(ctx planner.Context, v workflow.Vertex) error {
	vtx := v.(*planner.RecipeDagVertex)
	return vtx.BuildRequiresEdge(ctx)
}

func (p *ClusterCapPlanner) CanOmit() bool {
	return false
}
