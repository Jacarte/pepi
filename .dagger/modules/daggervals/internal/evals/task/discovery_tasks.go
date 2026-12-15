package task

import (
	"context"
	"dagger/daggervals/internal/dagger"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// discoveryInstruction is appended to the problem of every discovery task. The agent answers
// with the files, functions and dependents it would touch; it must not change the repo.
const discoveryInstruction = `Do NOT edit, create or delete any file in the repository. Investigate the code and finish with a final answer in exactly this format: a line ` + "`FILES:`" + ` then one repo-relative path per line (every file you would change to fix this, most important first, max 12), a line ` + "`SYMBOLS:`" + ` then one ` + "`path::FunctionOrMethodName`" + ` per line (functions/methods you would change, max 20), a line ` + "`IMPACT:`" + ` then one ` + "`path::FunctionOrMethodName`" + ` per line (callers or dependents that could break, max 20). No other text after the lists.`

// DiscoveryPrompt is the prompt of a discovery task: the problem, then the answer format.
func DiscoveryPrompt(problem string) string {
	return strings.TrimRight(problem, "\n") + "\n\n" + discoveryInstruction
}

// discoveryHistoryScrub replaces the cloned history (remotes, tags, reflog, packs, later commits)
// with one commit of the pinned tree, so the agent cannot read the fix commit. `add -f` keeps
// tracked files that .gitignore would hide; a fresh checkout has no untracked ignored files.
const discoveryHistoryScrub = "rm -rf .git && git init -q && git add -A -f && " +
	"git -c user.name=eval -c user.email=eval@example.com commit -qm base"

// DiscoveryTestEnv records the base tree without applying the test patch, so the agent does
// not see the failing tests. The golden patch is only used for scoring. It also scrubs the git
// history of the clone, so the commits after the pinned one are not visible to the agent.
type DiscoveryTestEnv struct {
	// Shallow, when set, fetches only Repo at Commit (depth 1) instead of relying on a full clone.
	Shallow bool
	Repo    string
	Commit  string
	// PrebuiltIndex, when set, builds the CodeGraph index of the checkout after the base tree is
	// recorded (see prebuiltIndexScript), so the agent starts with an index (--prebuilt-index).
	PrebuiltIndex bool
}

// prebuiltIndexScript builds the CodeGraph index of the workdir. It runs after the base tree is
// written: .codegraph is untracked and excluded from diffs. A failure stops the test env, so the
// agent does not start without the index.
const prebuiltIndexScript = "codegraph init " + goWorkdir + " >/dev/null || { echo 'codegraph init failed' >&2; exit 1; }\n"

func (e DiscoveryTestEnv) Script(ctx context.Context) (string, error) {
	script := fmt.Sprintf("cd %s\n%s\n%s\ngit write-tree > %s\n", goWorkdir, discoveryHistoryScrub, stageAgentWork, BaseTreeFile)
	if e.Shallow {
		script = fmt.Sprintf("mkdir -p %s && cd %s\ngit init -q\ngit remote add origin %s\ngit fetch -q --depth 1 origin %s\ngit checkout -q FETCH_HEAD\n%s\n%s\ngit write-tree > %s\n",
			goWorkdir, goWorkdir, e.Repo, e.Commit, discoveryHistoryScrub, stageAgentWork, BaseTreeFile)
	}
	if e.PrebuiltIndex {
		script += prebuiltIndexScript
	}
	return script, nil
}

// DiscoveryOracle validates a discovery answer: the run must have printed a FILES: section and
// the repo must be unchanged. It never runs the tests.
type DiscoveryOracle struct{}

// changedFilesScript lists the files the agent changed against the base tree: tracked files
// that differ from it, plus untracked files that are not git-ignored and not executable. The
// executables are the binaries of go build in a main package, which are not edits. .codegraph
// is excluded like GetFinalDiff does.
func changedFilesScript() string {
	return "cd " + goWorkdir + " && { git diff --name-only \"$(cat " + BaseTreeFile + ")\"; " +
		"git ls-files --others --exclude-standard -z | while IFS= read -r -d '' f; do [ -x \"$f\" ] || printf '%s\\n' \"$f\"; done; } " +
		"| grep -v '^\\.codegraph/' | sort -u"
}

func (DiscoveryOracle) ValidateFinalAnswer(ctx context.Context, container *dagger.Container) (bool, error) {
	changed, err := container.
		WithWorkdir(goWorkdir).
		WithExec([]string{"bash", "-c", changedFilesScript()}).
		Stdout(ctx)
	if err != nil {
		return false, err
	}
	answer, err := container.Stdout(ctx)
	if err != nil {
		return false, err
	}
	return ValidateDiscoveryAnswer(answer, nonEmptyLines(changed))
}

// discoveryErrorFileCap is how many changed file names the edited-files error lists.
const discoveryErrorFileCap = 10

func nonEmptyLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// discoverySectionName returns FILES, SYMBOLS or IMPACT when line opens an answer section. The
// rule is shared with bin/discovery-score (SECTION): optional `#`, `-`, `*`, backticks or spaces
// before the name, and `*`, backticks or spaces before the colon.
var discoverySectionPattern = regexp.MustCompile("^[#*`\\- \t]*(FILES|SYMBOLS|IMPACT)[*` \t]*:")

func discoverySectionName(line string) (string, bool) {
	m := discoverySectionPattern.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// editedFilesError is the error of a run that changed the repo, naming up to discoveryErrorFileCap
// changed files. agent is the suite name of the run (discovery, arch).
func editedFilesError(agent string, changed []string) error {
	if len(changed) == 0 {
		return nil
	}
	shown := changed
	more := ""
	if len(shown) > discoveryErrorFileCap {
		more = fmt.Sprintf(" and %d more", len(shown)-discoveryErrorFileCap)
		shown = shown[:discoveryErrorFileCap]
	}
	return fmt.Errorf("edited files: the %s agent changed the repository: %s%s", agent, strings.Join(shown, ", "), more)
}

// ValidateDiscoveryAnswer is the pure part of DiscoveryOracle: the answer must contain a FILES:
// section and no file may have changed. The error names up to discoveryErrorFileCap changed files.
func ValidateDiscoveryAnswer(answer string, changed []string) (bool, error) {
	if err := editedFilesError("discovery", changed); err != nil {
		return false, err
	}
	for _, line := range strings.Split(answer, "\n") {
		if name, ok := discoverySectionName(line); ok && name == "FILES" {
			return true, nil
		}
	}
	return false, fmt.Errorf("discovery answer has no FILES: section")
}

// discoveryTestEnvOf is the test env of a discovery task: shallow Go tasks fetch only their commit.
func discoveryTestEnvOf(env Environment) DiscoveryTestEnv {
	if g, ok := env.(GoTask); ok && g.Shallow {
		return DiscoveryTestEnv{Shallow: true, Repo: g.Repo, Commit: g.Commit}
	}
	return DiscoveryTestEnv{}
}

// DiscoveryTasks are the go fixtures (GoTasks) asked for discovery instead of a fix: the same
// repo, commit and problem, a different prompt, no test patch and no test run.
var DiscoveryTasks = discoveryTasksOf(append(slices.Clone(GoTasks), discoveryOnlyGoTasks...))

// discoveryOnlyGoTasks are fixtures that only discovery runs, so GoTasks (the fix suite) keeps
// its fixtures. g6 is a kubernetes task, cloned shallow at its pre-fix commit.
var discoveryOnlyGoTasks = []FixTask{
	shallowGoFixture("g6", "https://github.com/kubernetes/kubernetes.git", "1c18310db573bb430f2b9fd03413d1296388ed1f", "1.20.14"),
}

func discoveryTasksOf(tasks []FixTask) []FixTask {
	out := make([]FixTask, len(tasks))
	for i, t := range tasks {
		t.ProblemStatement = DiscoveryPrompt(t.ProblemStatement)
		t.TestEnv = discoveryTestEnvOf(t.Env)
		t.Oracle = DiscoveryOracle{}
		out[i] = t
	}
	return out
}
