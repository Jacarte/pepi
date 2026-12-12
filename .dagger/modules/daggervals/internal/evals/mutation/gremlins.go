package mutation

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"dagger/daggervals/internal/dagger"
)

// reportPath is where gremlins writes its -o JSON inside the workspace container.
const reportPath = "/tmp/gremlins-report.json"

// gremlinsBin is where the pinned gremlins binary is installed in the workspace container.
const gremlinsBin = "/usr/local/bin/gremlins"

// installToolchain builds gremlins with this Go release. gremlins v0.8.0 needs Go 1.27, while
// the task's own toolchain (GOTOOLCHAIN=local) is older, so the install alone may fetch a newer
// toolchain. The tests and gremlins' go calls keep the task's toolchain.
const installToolchain = "go1.27.0"

// InstallCap caps the `go install` of gremlins; killGrace is how long timeout waits after its
// signal before it kills the command.
const (
	InstallCap = 5 * time.Minute
	killGrace  = 30 * time.Second
)

// timeoutExitCode is what coreutils `timeout` exits with when it stops the command.
const timeoutExitCode = 124

// Run mutates the changed production files of the Go module at workdir in ws and returns the
// result. ws must have a Go toolchain on PATH; this installs gremlins at GremlinsVersion first.
// Only the workspace's own tests run: nothing is overlaid. goFiles are the module's .go files
// (module-relative), changedFiles the production files the agent changed.
func Run(ctx context.Context, ws *dagger.Container, workdir string, goFiles, changedFiles []string) (Result, error) {
	if len(changedFiles) == 0 {
		return NoProdChangesResult(), nil
	}
	install := fmt.Sprintf("GOBIN=/usr/local/bin GOTOOLCHAIN=%s go install github.com/go-gremlins/gremlins/cmd/gremlins@%s",
		installToolchain, GremlinsVersion)
	installed := ws.
		WithWorkdir(workdir).
		WithExec(timeoutArgs(InstallCap, "sh", "-c", install), dagger.ContainerWithExecOpts{Expect: dagger.ReturnTypeAny})
	installCode, err := installed.ExitCode(ctx)
	if err != nil {
		return Result{}, err
	}
	if installCode != 0 {
		stderr, err := installed.Stderr(ctx)
		if err != nil {
			return Result{}, err
		}
		return Classify(nil, installCode, "gremlins install failed: "+stderr, false, changedFiles), nil
	}

	args := timeoutArgs(RunCap, gremlinsBin, "unleash", "--output", reportPath)
	for _, re := range ExcludeFlags(goFiles, changedFiles) {
		args = append(args, "--exclude-files="+re)
	}
	run := installed.WithExec(args, dagger.ContainerWithExecOpts{Expect: dagger.ReturnTypeAny})
	exitCode, err := run.ExitCode(ctx)
	if err != nil {
		return Result{}, err
	}
	stderr, err := run.Stderr(ctx)
	if err != nil {
		return Result{}, err
	}
	// A missing report is not an error here: Classify reports it with the reason.
	report, err := run.File(reportPath).Contents(ctx)
	if err != nil {
		report = ""
	}
	capped := exitCode == timeoutExitCode
	return Classify([]byte(report), exitCode, stderr, capped, changedFiles), nil
}

// timeoutArgs wraps command in coreutils timeout: SIGTERM at limit, SIGKILL killGrace later.
func timeoutArgs(limit time.Duration, command ...string) []string {
	args := []string{"timeout", "-k", strconv.Itoa(int(killGrace.Seconds())), strconv.Itoa(int(limit.Seconds()))}
	return append(args, command...)
}
