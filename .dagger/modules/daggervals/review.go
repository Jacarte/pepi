package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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
	// SHA-256 of the full manifest from `cli.mjs verify`. Required for dev because dev runs omit holdout cases.
	// +optional
	datasetHash string,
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
	hashPattern := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if split == "dev" && !hashPattern.MatchString(datasetHash) {
		return nil, fmt.Errorf("dev runs need --dataset-hash from cli.mjs verify")
	}
	if split == "holdout" && datasetHash != "" {
		return nil, fmt.Errorf("holdout runs compute the dataset hash from the full manifest")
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
	// Dev containers must not receive holdout cases, labels or diffs, so filter before copying.
	casesJSON, err := casesForSplit(ctx, cases, split)
	if err != nil {
		return nil, err
	}
	container := rootImage().With(pi.Setup()).
		WithDirectory("/review", scripts).
		WithNewFile("/inputs/cases.json", casesJSON).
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
	container = container.WithEnvVariable("REVIEW_EVAL_NONCE", hex.EncodeToString(nonce[:]))
	if datasetHash != "" {
		container = container.WithEnvVariable("REVIEW_EVAL_DATASET_HASH", datasetHash)
	}
	return container.WithExec(args).File("/output/report.json").Sync(ctx)
}

// casesForSplit keeps the full manifest for holdout and only the dev cases otherwise.
// Errors are generic so manifest contents never reach logs.
func casesForSplit(ctx context.Context, cases *dagger.File, split string) (string, error) {
	raw, err := cases.Contents(ctx)
	if err != nil {
		return "", fmt.Errorf("read cases: %w", err)
	}
	if split == "holdout" {
		return raw, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return "", fmt.Errorf("cases must be a JSON array")
	}
	kept := []json.RawMessage{}
	for _, entry := range entries {
		var row struct {
			Split string `json:"split"`
		}
		if err := json.Unmarshal(entry, &row); err != nil {
			return "", fmt.Errorf("cases must be JSON objects")
		}
		if row.Split == split {
			kept = append(kept, entry)
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return "", fmt.Errorf("encode cases: %w", err)
	}
	return string(out), nil
}
