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

// InstallCap caps the `go install` of gremlins; killGrace is how long timeout waits after its
// signal before it kills the command.
const (
	InstallCap = 5 * time.Minute
	killGrace  = 30 * time.Second
)

// timeoutExitCode is what coreutils `timeout` exits with when it stops the command.
const timeoutExitCode = 124

// Run mutates the changed production files of the Go module at workdir in ws and returns the
// result. ws must have a Go toolchain on PATH; this installs gremlins at GremlinsVersion. Only
// the workspace's own tests run: nothing is overlaid. goFiles are the module's .go files
// (module-relative), changedFiles the production files the agent changed.
func Run(ctx context.Context, ws *dagger.Container, workdir string, goFiles, changedFiles []string) (Result, error) {
	args := []string{"timeout", "-k", strconv.Itoa(int(killGrace.Seconds())), strconv.Itoa(int(RunCap.Seconds())), "gremlins", "unleash", "--output", reportPath}
	for _, re := range ExcludeFlags(goFiles, changedFiles) {
		args = append(args, "--exclude-files="+re)
	}
	install := fmt.Sprintf("go install github.com/go-gremlins/gremlins/cmd/gremlins@%s", GremlinsVersion)
	run := ws.
		WithWorkdir(workdir).
		WithExec([]string{"timeout", "-k", strconv.Itoa(int(killGrace.Seconds())), strconv.Itoa(int(InstallCap.Seconds())), "sh", "-c", install}).
		WithExec(args, dagger.ContainerWithExecOpts{Expect: dagger.ReturnTypeAny})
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
