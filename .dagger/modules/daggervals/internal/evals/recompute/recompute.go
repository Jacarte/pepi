// Package recompute rebuilds a cached run's workspace from its FinalDiff and the task seed,
// so its metrics can be computed without rerunning the agent. The cache stores no workspace,
// only the diff against the seed (see engine.TaskOutcome.FinalDiff).
package recompute

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dagger/daggervals/internal/evals/metrics"
)

// Workspace rebuilds the agent's final workspace: a copy of seedDir with finalDiff applied.
// The caller removes dir. A diff that does not apply is an error, never a partial workspace.
func Workspace(seedDir, finalDiff string) (dir string, err error) {
	dir, err = os.MkdirTemp("", "recompute-")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	if out, err := exec.Command("cp", "-R", seedDir+string(filepath.Separator)+".", dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("copy seed %s: %w: %s", seedDir, err, out)
	}
	if strings.TrimSpace(finalDiff) == "" {
		return dir, nil
	}
	apply := exec.Command("git", "apply", "--whitespace=nowarn", "-")
	apply.Dir = dir
	apply.Stdin = strings.NewReader(finalDiff)
	if out, err := apply.CombinedOutput(); err != nil {
		return "", fmt.Errorf("apply final diff to %s: %w: %s", seedDir, err, out)
	}
	return dir, nil
}

// Metrics recomputes the verbosity metrics of one cached run from its FinalDiff and seed.
// It runs no mutation: the mutation score needs the Dagger toolchain (see package mutation).
func Metrics(seedDir, finalDiff string) (metrics.Metrics, error) {
	dir, err := Workspace(seedDir, finalDiff)
	if err != nil {
		return metrics.Metrics{}, err
	}
	defer os.RemoveAll(dir)
	sources := map[string]string{}
	for _, file := range metrics.ParseDiff(finalDiff) {
		if !strings.HasSuffix(file.Path, ".go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Path))
		if err != nil {
			return metrics.Metrics{}, fmt.Errorf("read %s: %w", file.Path, err)
		}
		sources[file.Path] = string(data)
	}
	return metrics.Compute(finalDiff, sources)
}
