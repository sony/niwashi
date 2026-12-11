// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: Copyright 2026 Sony Group Corporation

package planner

import (
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"github.com/sony/niwashi/internal/cmap"
	"github.com/sony/niwashi/internal/file"
	"github.com/sony/niwashi/internal/logger"
	"github.com/sony/niwashi/internal/plan"
	"github.com/sony/niwashi/internal/profile"
	"github.com/sony/niwashi/internal/recipe"
	"github.com/sony/niwashi/internal/state"
	"github.com/sony/niwashi/internal/types"
	"github.com/sony/niwashi/internal/workflow"
)

type Planner struct {
	finder          *cmap.NameMapper
	profile         *profile.Profile
	initial, target *state.State
	mode            plan.Mode
	filesystem      file.FileSystem
}

func NewPlanner(cfg *Config) (*Planner, error) {
	err := cfg.Validate()
	if err != nil {
		return nil, err
	}

	finder, err := cfg.LoadRecipeFinder()
	if err != nil {
		return nil, err
	}

	prof, err := cfg.LoadProfile()
	if err != nil {
		return nil, err
	}

	init, err := cfg.LoadInitialState()
	if err != nil {
		return nil, err
	}

	target, err := cfg.LoadTargetState()
	if err != nil {
		return nil, err
	}

	// setup name mapper with binding and alias of profile to create final map data

	return &Planner{
		finder: cmap.NewNameMapper(
			prof.CapabilityBinding,
			prof.ToolAlias,
			finder),
		profile:    prof,
		initial:    init,
		target:     target,
		mode:       cfg.GetMode(),
		filesystem: cfg.fs,
	}, nil
}

func (p *Planner) MakePlan() (*plan.Plan, error) {

	// Resolve target params/env
	if err := p.resolveTargetState(); err != nil {
		return nil, err
	}

	// Validate resolved target state
	if err := p.validateTargetState(); err != nil {
		return nil, err
	}

	// get stage order
	stages, err := p.stageOrder()
	if err != nil {
		return nil, err
	}

	planData := p.newPlanData()

	// compute all diffs for each stage
	diffMap, err := p.computeDiff(stages)
	if err != nil {
		return nil, err
	}
	planData.Diff = diffMap

	var operation string
	var targetState *state.State
	var baseState *state.State
	swapOrder := false
	switch p.mode {
	case plan.ModeDefault:
		operation = recipe.OperationConstruct
		targetState = p.target
		baseState = p.initial
	case plan.ModeDestroy, plan.ModePrune:
		operation = recipe.OperationDestruct
		targetState = p.initial
		baseState = nil
		swapOrder = true
	default:
		return nil, fmt.Errorf("invalid plan mode: %s", p.mode)
	}

	logger.Debug("Building plan", "operation", operation)

	rootCtx := NewContext(operation, p.finder)

	g, err := planData.Graph()
	if err != nil {
		return nil, err
	}

	// build DAG graph for each stage
	for _, stage := range stages {
		ctx, err := rootCtx.WithStage(stage, targetState, baseState, planData.Diff)
		if err != nil {
			return nil, err
		}

		err = CreateGraph(ctx)
		if err != nil {
			return nil, err
		}

		cg := ctx.DagGraph
		if swapOrder {
			cg.SwapOrder()
		}
		wf, err := workflow.BuildWorkflow(cg)
		if err != nil {
			return nil, err
		}

		g[stage] = wf
		planData.PendingUpdates = append(planData.PendingUpdates, ctx.SkippedRecipe()...)
	}

	// Create _init stage workflow
	ig := rootCtx.initGraph
	if swapOrder {
		ig.SwapOrder()
	}
	initWf, err := workflow.BuildWorkflow(ig)
	if err != nil {
		return nil, err
	}
	g[state.InitStageName] = initWf

	// compute hashes of referenced recipe.
	if err = computeRecipeHash(p.finder, planData.Metadata, p.filesystem); err != nil {
		return nil, err
	}

	return planData, nil
}

func (p *Planner) stageOrder() ([]string, error) {
	stages := []string{}

	if p.initial != nil {
		stages = append(stages, slices.Collect(maps.Keys(p.initial.Stages))...)
	}
	if p.target != nil {
		stages = append(stages, slices.Collect(maps.Keys(p.target.Stages))...)
	}

	slices.Sort(stages)
	stages = slices.Compact(stages)

	if len(stages) > 1 {
		return nil, fmt.Errorf("multiple stages are not supported")
	}

	return append(stages, state.MainStageName), nil
}

func (p *Planner) newPlanData() *plan.Plan {
	return &plan.Plan{
		Version: plan.Version,
		Mode:    p.mode,
		States: plan.States{
			Initial: plan.InitState{Hash: p.initial.Hash},
			Target:  p.target,
		},
		Runtime: plan.Runtime{
			Bindings:  p.finder.CapBounds,
			ToolAlias: p.finder.ToolBounds,
			Params:    p.profile.Params,
		},
		Metadata: plan.NewMetadata(),
		ExecutionPlan: plan.ExecutionPlan{
			ConstructGraph: make(map[string]*plan.Workflow),
			DestructGraph:  make(map[string]*plan.Workflow),
		},
	}
}

func (p *Planner) computeDiff(stages []string) (map[string]*state.Diff, error) {
	diffMap := make(map[string]*state.Diff)

	exports := map[string]state.ExportStatus{}

	for _, stage := range stages {
		var diff *state.Diff
		var err error
		initial, _ := p.initial.FindStage(stage)
		target, _ := p.target.FindStage(stage)
		switch p.mode {
		case plan.ModeDefault:
			if diff, err = state.NewDiffForConstruct(initial, target, exports); err != nil {
				return nil, err
			}
			diffMap[stage] = diff

			for exportName, exp := range initial.ExportMerge(target) {
				if !diff.Construct.Contains(exp) {
					v, err := initial.GetExportValue(exp)
					if err != nil {
						return nil, err
					}

					exports[exportName] = state.ExportStatus{
						Resolved: true,
						Hash:     types.MakeHash(v),
					}
				} else {
					exports[exportName] = state.ExportStatus{
						Resolved: false,
					}
				}
			}

		case plan.ModeDestroy, plan.ModePrune:
			if diff, err = state.NewDiffForDestruct(initial, target); err != nil {
				return nil, err
			}
			diffMap[stage] = diff
		default:
			return nil, fmt.Errorf("invalid plan mode: %s", p.mode)
		}
	}

	return diffMap, nil
}

func (p *Planner) resolveTargetState() error {

	// Apply templates before normalization
	if err := p.target.ApplyTemplates(); err != nil {
		logger.Error("failed to apply templates in target state:", "error", err)
		return err
	}

	// Resolve params before normalization without binding/alias
	// only direct matching is applied here
	if err := p.target.ResolveParams(p.profile); err != nil {
		logger.Error("failed to resolve params in target state:", "error", err)
		return err
	}

	if err := p.target.Normalize(p.finder); err != nil {
		logger.Error("failed to normalize target state:", "error", err)
		return err
	}

	return nil
}

func (p *Planner) validateTargetState() error {

	// validate exports and imports
	switch p.mode {
	case plan.ModeDefault:
		if err := p.target.ValidateExportReferences(p.initial); err != nil {
			return err
		}

		stages, err := p.stageOrder()
		if err != nil {
			return err
		}

		if err := p.target.ValidateImports(stages, p.initial); err != nil {
			return err
		}

	case plan.ModePrune:
		if err := p.target.ValidatePrunedExportReferences(p.initial); err != nil {
			return err
		}
	case plan.ModeDestroy:
		// don't validate export references in destroy mode
	}

	return nil
}

func CreateGraph(ctx Context) error {

	if ctx.Diff() == nil {
		return nil
	}

	phasePlanners := GetPhasePlanners()
	phases := workflow.GetOrderedPhase()

	// Build vertices
	for _, phase := range phases {
		if planner := phasePlanners[phase]; planner != nil {
			if err := planner.BuildVertices(ctx); err != nil {
				return err
			}
		}
	}

	// Resolve dependencies and build edges
	vertices := ctx.GetVertices()

	omit := true
	// keep the order of phases
	for _, phase := range phases {
		for _, v := range vertices {
			vPhase, _, _ := workflow.ParseId(v.GetId())
			if vPhase != phase {
				// skip vertices of other phases
				continue
			}
			if planner := phasePlanners[phase]; planner != nil {
				if err := planner.BuildEdges(ctx, v); err != nil {
					return err
				}

				// If the vertex cannot be omitted, the whole plan cannot be omitted
				if !planner.CanOmit() {
					logger.Debug("Phase cannot be omitted:", "phase", phase)
					omit = false
				}
			}
		}
	}

	if omit {
		// Reset graph to indicate that no changes are needed
		logger.Debug("No changes detected, skipping plan generation")
		ctx.Reset()
		return nil
	}

	return nil
}

func computeRecipeHash(finder *cmap.NameMapper, metadata *plan.Metadata, fs file.FileSystem) error {
	// Reload referenced recipes to compute their hashes.
	// And update the metadata with the computed hashes.

	for fqid, r := range finder.ReferenceRecipes {
		hash := r.Hash
		if hash == "" {
			basedir := filepath.Dir(r.FilePath)
			f, err := fs.Open(r.FilePath)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()

			rWithHash, err := recipe.LoadWithHash(
				f,
				func(path string) (io.ReadCloser, error) {
					return fs.Open(filepath.Join(basedir, path))
				},
				r.FilePath)
			if err != nil {
				return err
			}
			hash = rWithHash.Hash
		}

		metadata.Recipes = append(metadata.Recipes, plan.RecipeFingerprint{
			Fqid: fqid,
			Hash: hash,
		})
	}

	return nil
}
