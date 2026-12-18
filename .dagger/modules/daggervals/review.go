package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"

	"dagger/daggervals/internal/dagger"
	"dagger/daggervals/internal/evals/memory"
	"dagger/daggervals/internal/evals/setup"
)

// ReviewEvals replays frozen review cases without connecting to live Hippocampus.
func (m *Daggervals) ReviewEvals(
	ctx context.Context,
	auth *dagger.Secret,
	agentEnv *dagger.File,
	agentProfile string,
	// Frozen review cases, including grader-only labels.
	cases *dagger.File,
	// Frozen review lessons for the comparison arm.
	// +optional
	lessons *dagger.File,
	// Independent trials per case.
	// +default=3
	trials int,
	// Dataset partition to evaluate.
	// +default="dev"
	split string,
) (*dagger.File, error) {
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`).MatchString(agentProfile) {
		return nil, fmt.Errorf("invalid agent profile %q", agentProfile)
	}
	if split != "dev" && split != "holdout" {
		return nil, fmt.Errorf("split must be dev or holdout")
	}
	if trials < 1 {
		return nil, fmt.Errorf("trials must be positive")
	}

	// Keep local runtime overlays, previous runs and evaluation data out of Pi's home.
	workspace := m.Source.Filter(dagger.DirectoryFilterOpts{
		Include: []string{
			"AGENTS.md", "profile.sh", "profiles/" + agentProfile + "/**",
			"extensions/**", "skills/**", "prompts/**", "workflows/**",
		},
		Exclude: []string{"**/node_modules/**", "**/auth.json", "**/.env*"},
	})
	pi := &setup.PiSetup{
		Workspace: workspace,
		Auth:      auth,
		Env:       agentEnv.AsEnvFile(),
		Profile:   agentProfile,
		Memory:    memory.Off,
	}
	scripts := m.Source.Directory("scripts/review-evals").Filter(dagger.DirectoryFilterOpts{
		Include: []string{"*.mjs"},
		Exclude: []string{"*.test.mjs"},
	})
	container := rootImage().With(pi.Setup()).
		WithDirectory("/review", scripts).
		WithFile("/inputs/cases.json", cases).
		WithWorkdir("/output")
	args := []string{"node", "/review/replay.mjs", "/inputs/cases.json", agentProfile, strconv.Itoa(trials), split}
	if lessons != nil {
		container = container.WithFile("/inputs/lessons.json", lessons)
		args = append(args, "/inputs/lessons.json")
	}

	// Reuse installation layers but always sample fresh model responses.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("generate review nonce: %w", err)
	}
	return container.WithEnvVariable("REVIEW_EVAL_NONCE", hex.EncodeToString(nonce[:])).
		WithExec(args).File("/output/report.json").Sync(ctx)
}
