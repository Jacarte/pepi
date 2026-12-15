package setup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dagger/daggervals/internal/dagger"
	"dagger/daggervals/internal/evals/memory"
)

// Without memory flags and env file the container's settings.json is left as the profile has it.
func TestMemorySettingsCommand(t *testing.T) {
	if command := memorySettingsCommand(memory.Untouched); command != nil {
		t.Fatalf("untouched must not rewrite settings: %v", command)
	}
	for _, mode := range []memory.Mode{memory.On, memory.Off} {
		command := memorySettingsCommand(mode)
		if len(command) != 6 || command[0] != "node" || !slices.Equal(command[3:], []string{string(mode), "http://hippocampus:8000", "eval"}) {
			t.Fatalf("%s: %v", mode, command)
		}
	}
}

// runMemorySettings runs the rewrite on settings in a temporary file instead of SettingsPath.
func runMemorySettings(t *testing.T, mode memory.Mode, settings string) (map[string]any, error) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	command := memorySettingsCommand(mode)
	command[2] = strings.Replace(command[2], memory.SettingsPath, file, 1)
	if out, err := exec.Command(command[0], command[1:]...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if mode == memory.On {
		// The seeding user must be the one the extension derives from the rewritten settings.
		if id, err := memory.UserID(string(data)); err != nil || id != "default-user:project:4bdd6907e23c2e39e6a512fe" {
			t.Fatalf("user id of the rewritten settings: %q, %v", id, err)
		}
	}
	return result, nil
}

func TestMemorySettingsScript(t *testing.T) {
	profile := `{"extensions":["-builtin:mcp"],"hippocampus":{"enabled":true,"baseUrl":"http://localhost:8000","userId":"default-user","recallLimit":5,"recallLegacyCwd":true}}`

	on, err := runMemorySettings(t, memory.On, profile)
	if err != nil {
		t.Fatal(err)
	}
	hippocampus, _ := json.Marshal(on["hippocampus"])
	if string(hippocampus) != `{"baseUrl":"http://hippocampus:8000","enabled":true,"legacyUserIds":[],"projectId":"eval","recallLegacyCwd":false,"recallLimit":5,"requestTimeoutMs":30000,"userId":"default-user"}` {
		t.Errorf("on: %s", hippocampus)
	}
	if extensions, _ := json.Marshal(on["extensions"]); string(extensions) != `["-builtin:mcp"]` {
		t.Errorf("on must not change extensions: %s", extensions)
	}

	if _, err := runMemorySettings(t, memory.On, `{"pi-memory-mem0":{"mode":"self-hosted"}}`); err == nil {
		t.Error("on without a hippocampus section must fail")
	}

	off, err := runMemorySettings(t, memory.Off, profile)
	if err != nil {
		t.Fatal(err)
	}
	if enabled := off["hippocampus"].(map[string]any)["enabled"]; enabled != false {
		t.Errorf("off: enabled %v", enabled)
	}
	if extensions, _ := json.Marshal(off["extensions"]); string(extensions) != `["-builtin:mcp","-extensions/hippocampus.ts"]` {
		t.Errorf("off must exclude the parent entry point: %s", extensions)
	}
}

// The setup id must not move when the CI commits a baseline (.github, eval-baseline,
// .eval.track) or another profile changes, and must move with AGENTS.md and the profile.
func TestSetupFilesHashScript(t *testing.T) {
	for _, tool := range []string{"bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	dir := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hash := func() string {
		t.Helper()
		cmd := exec.Command("bash", "-c", setupFilesHashScript, "_", "plain")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write("AGENTS.md", "rules")
	write("profiles/plain/settings.json", "{}")
	write(".dagger/modules/daggervals/main.go", "package main")
	base := hash()
	if len(base) != 64 {
		t.Fatalf("not a sha256: %q", base)
	}
	for _, path := range []string{".github/workflows/eval.yml", "eval-baseline/fast/ci-fast-rust", ".eval.track", "profiles/other/settings.json", "README.md", "evals_cache/x"} {
		write(path, "new")
		if got := hash(); got != base {
			t.Fatalf("%s changed the setup hash", path)
		}
	}
	for _, path := range []string{"AGENTS.md", "profiles/plain/settings.json", "profiles/plain/new.md", ".dagger/modules/daggervals/main.go"} {
		write(path, "changed "+path)
		got := hash()
		if got == base {
			t.Fatalf("%s did not change the setup hash", path)
		}
		base = got
	}
}

// The ablation tests read the root AGENTS.md from the checkout. The
// test package is six directories below the repository root.
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "..", rel))
	if os.IsNotExist(err) {
		t.Skip(rel + " is not in the checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAblationRunIDSuffix(t *testing.T) {
	for _, tt := range []struct {
		name                        string
		forced, forcecg, forcescout bool
		want                        string
	}{
		{"flags off", false, false, false, ""},
		{"force-delegation", true, false, false, "@forced"},
		{"force-codegraph", false, true, false, "@forcecg"},
		{"force-scout", false, false, true, "@forcescout"},
		{"both flags, delegation first", true, true, false, "@forced@forcecg"},
		{"all three flags in order", true, true, true, "@forced@forcecg@forcescout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := AblationRunIDSuffix(tt.forced, tt.forcecg, tt.forcescout); got != tt.want {
				t.Fatalf("suffix %q, want %q", got, tt.want)
			}
		})
	}
}

// The full ablation suffix puts @prebuilt after the force suffixes and before the skill and
// package suffixes, and is empty with every flag off.
func TestAblationSuffixOrderWithPrebuiltIndex(t *testing.T) {
	if got := PrebuiltIndexRunIDSuffix(false); got != "" {
		t.Fatalf("flag off: %q", got)
	}
	if got := PrebuiltIndexRunIDSuffix(true); got != "@prebuilt" {
		t.Fatalf("flag on: %q", got)
	}
	all := &PiSetup{ForceScout: true, PrebuiltIndex: true, GlobalSkills: &dagger.Directory{}, WithoutPackage: "pi-codegraph-ensure"}
	want := "@forcescout@prebuilt@skills@nopkg-pi-codegraph-ensure"
	if got := all.ablationSuffix(); got != want {
		t.Fatalf("suffix %q, want %q", got, want)
	}
	if got := (&PiSetup{}).ablationSuffix(); got != "" {
		t.Fatalf("flags off: suffix %q", got)
	}
}

// The judge never runs with --prebuilt-index.
func TestJudgeDropsPrebuiltIndex(t *testing.T) {
	agent := &PiSetup{Profile: "bedrock", PrebuiltIndex: true}
	if agent.WithoutAblations().PrebuiltIndex {
		t.Fatal("judge keeps --prebuilt-index")
	}
	if !agent.PrebuiltIndex {
		t.Fatal("agent lost --prebuilt-index")
	}
}

// With the flag off the setup id is the sha256 of the same bytes as before the flag existed, and
// the flag has its own id.
func TestSetupIdWithoutAblationIsUnchanged(t *testing.T) {
	filesHash, envContent, profile := "0123abcd", "KEY=value\n", "bedrock"
	before := sha256.Sum256([]byte(filesHash + envContent + profile))
	if got := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, AblationRunIDSuffix(false, false, false)))); got != before {
		t.Fatal("setup id with the flags off changed")
	}
	if forced := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, AblationRunIDSuffix(true, false, false)))); forced == before {
		t.Fatal("setup id with the flag on is the id without it")
	}
	if cg := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, AblationRunIDSuffix(false, true, false)))); cg == before {
		t.Fatal("setup id with --force-codegraph is the id without it")
	}
}

// --force-codegraph appends its section after a blank line, and with --force-delegation the
// delegation section comes first, then the codegraph section.
func TestAppendForcedCodegraph(t *testing.T) {
	if !strings.HasPrefix(forcedCodegraphSection, "## Mandatory: CodeGraph discovery (eval)\n\n") {
		t.Fatal("the section heading changed")
	}
	for input, want := range map[string]string{
		"# Rules\n": "# Rules\n\n" + forcedCodegraphSection,
		"# Rules":   "# Rules\n\n" + forcedCodegraphSection,
		"":          forcedCodegraphSection,
	} {
		if got := appendSection(input, forcedCodegraphSection); got != want {
			t.Fatalf("input %q: %q, want %q", input, got, want)
		}
	}
	both := appendSection(appendForcedDelegation("# Rules\n"), forcedCodegraphSection)
	if !strings.HasSuffix(both, "\n\n"+forcedCodegraphSection) || strings.Index(both, forcedDelegationSection) > strings.Index(both, forcedCodegraphSection) {
		t.Fatal("both sections are not in the order delegation, codegraph")
	}
}

// --force-scout appends its section last, after the codegraph section.
func TestAppendForcedScout(t *testing.T) {
	if !strings.HasPrefix(forcedScoutSection, "## Mandatory: scout discovery (eval)\n\n") {
		t.Fatal("the section heading changed")
	}
	all := appendSection(appendSection(appendForcedDelegation("# Rules\n"), forcedCodegraphSection), forcedScoutSection)
	if !strings.HasSuffix(all, "\n\n"+forcedScoutSection) || strings.Index(all, forcedCodegraphSection) > strings.Index(all, forcedScoutSection) {
		t.Fatal("the scout section is not last")
	}
}

// --force-delegation appends the section after a blank line.
func TestAppendForcedDelegation(t *testing.T) {
	if !strings.HasPrefix(forcedDelegationSection, "## Mandatory delegation (evaluation ablation)\n") {
		t.Fatal("the section heading changed")
	}
	for input, want := range map[string]string{
		"# Rules\n": "# Rules\n\n" + forcedDelegationSection,
		"# Rules":   "# Rules\n\n" + forcedDelegationSection,
		"":          forcedDelegationSection,
	} {
		if got := appendForcedDelegation(input); got != want {
			t.Fatalf("input %q: %q, want %q", input, got, want)
		}
	}
}

// The real root AGENTS.md with the delegation section appended: the file text is kept and the
// section comes last.
func TestForcedDelegationOnRepositoryAgents(t *testing.T) {
	agents := readRepoFile(t, "AGENTS.md")
	forced := appendForcedDelegation(agents)
	if !strings.HasPrefix(forced, agents) || !strings.HasSuffix(forced, "\n\n"+forcedDelegationSection) {
		t.Fatal("forced AGENTS.md is not the root file with the delegation section last")
	}
}

// --force-delegation is eval-only: a baked image with the flag fails at the first check, before
// any dagger call (Workspace is nil in these tests), and a baked image without it is accepted.
func TestBakeRejectsAblations(t *testing.T) {
	c := &PiSetup{Bake: true, Profile: "bedrock", ForceDelegation: true}
	if err := c.validateAblations(); err == nil {
		t.Error("validateAblations must fail on a baked image")
	}
	if err := c.Resolve(context.Background()); err == nil {
		t.Error("Resolve must fail on a baked image")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Setup must panic on a baked image")
			}
		}()
		c.Setup()
	}()
	for _, c := range []*PiSetup{
		{Bake: true, Profile: "bedrock"},
		{Profile: "bedrock", ForceDelegation: true},
	} {
		if err := c.validateAblations(); err != nil {
			t.Errorf("bake=%v force=%v: %v", c.Bake, c.ForceDelegation, err)
		}
	}
	if setupFunc := (&PiSetup{Bake: true, Profile: "bedrock"}).Setup(); setupFunc == nil {
		t.Fatal("a baked image without ablations must set up")
	}
}

// The judge is not the agent under test: its copy of the setup has the flag off and no resolved
// AGENTS.md, and keeps the package, so its container chain takes no ablation step, while the agent's keeps them.
// The sentinel container is never used: applyAblations returns it unchanged for the judge.
func TestJudgeSetupHasNoAblations(t *testing.T) {
	rules := "# Rules\n"
	agent := &PiSetup{Profile: "bedrock", ForceDelegation: true, ablationAgents: &rules}
	judge := agent.WithoutAblations()
	if judge.ForceDelegation || judge.ForceCodegraph || judge.ablationAgents != nil || judge.WithoutPackage != "" || judge.withoutPackageEntry != "" {
		t.Fatalf("judge keeps the ablation: force=%v resolved=%v", judge.ForceDelegation, judge.ablationAgents != nil)
	}
	if judge.Profile != agent.Profile {
		t.Fatalf("judge profile %q, want %q", judge.Profile, agent.Profile)
	}
	if !agent.ForceDelegation || agent.ablationAgents == nil {
		t.Fatal("WithoutAblations changed the agent setup")
	}
	sentinel := new(dagger.Container)
	if got := judge.applyAblations(sentinel); got != sentinel {
		t.Fatal("the judge container chain takes an ablation step")
	}
	if err := judge.validateAblations(); err != nil {
		t.Fatal(err)
	}
}

// --without-skill and --global-skills are eval-only, and the skill to remove must be staged.
// --without-package is eval-only too, and its name must be plain.
func TestSkillFlagChecks(t *testing.T) {
	for _, tt := range []struct {
		name                                         string
		force, forcecg, forcescout, prebuilt, staged bool
		without, withoutPackage                      string
		bake, wantError                              bool
	}{
		{"flags off", false, false, false, false, false, "", "", false, false},
		{"skills staged", false, false, false, false, true, "", "", false, false},
		{"skill removed", false, false, false, false, true, "grill-me", "", false, false},
		{"skill removed without staged skills", false, false, false, false, false, "grill-me", "", false, true},
		{"invalid skill name", false, false, false, false, true, "../grill-me", "", false, true},
		{"baked skills", false, false, false, false, true, "", "", true, true},
		{"baked without-skill", false, false, false, false, true, "grill-me", "", true, true},
		{"package removed", false, false, false, false, false, "", "pi-codegraph-ensure", false, false},
		{"package removed with skills and force", true, false, false, false, true, "grill-me", "pi-codegraph-ensure", false, false},
		{"force-codegraph with the package removed", false, true, false, false, false, "", "pi-codegraph-ensure", false, false},
		{"force-codegraph with both forced sections", true, true, false, false, false, "", "", false, false},
		{"baked without-package", false, false, false, false, false, "", "pi-codegraph-ensure", true, true},
		{"baked force-codegraph", false, true, false, false, false, "", "", true, true},
		{"invalid package name", false, false, false, false, false, "", "../pi-codegraph-ensure", false, true},
		{"package name with a version", false, false, false, false, false, "", "pi-subagents@0.78.0", false, true},
		{"prebuilt index", false, false, false, true, false, "", "", false, false},
		{"baked prebuilt index", false, false, false, true, false, "", "", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := checkAblationFlags(tt.force, tt.forcecg, tt.forcescout, tt.prebuilt, tt.staged, tt.without, tt.withoutPackage, tt.bake)
			if (err != nil) != tt.wantError {
				t.Fatalf("error %v, want error %v", err, tt.wantError)
			}
		})
	}
}

// The skill suffix names the staged skills, and the removed one when there is one.
func TestSkillRunIDSuffix(t *testing.T) {
	for _, tt := range []struct {
		staged        bool
		without, want string
	}{
		{false, "", ""},
		{true, "", "@skills"},
		{true, "grill-me", "@skills@noskill-grill-me"},
	} {
		if got := SkillRunIDSuffix(tt.staged, tt.without); got != tt.want {
			t.Fatalf("staged=%v without=%q: %q, want %q", tt.staged, tt.without, got, tt.want)
		}
	}
}

// The setup id moves with the skill suffix and the staged skills digest, and not without them.
func TestSkillsChangeSetupId(t *testing.T) {
	filesHash, envContent, profile := "0123abcd", "KEY=value\n", "bedrock"
	before := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, "")))
	if got := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, (&PiSetup{}).ablationSuffix()))); got != before {
		t.Fatal("setup id without skills changed")
	}
	staged := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, SkillRunIDSuffix(true, ""))))
	removed := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, SkillRunIDSuffix(true, "grill-me"))))
	if staged == before || removed == staged {
		t.Fatal("staged and removed skills must have their own setup ids")
	}
}

// The package name of a settings.json entry: the folder of a local path, the package name of an
// npm entry without its version.
func TestPackageName(t *testing.T) {
	for entry, want := range map[string]string{
		"./packages/pi-codegraph-ensure": "pi-codegraph-ensure",
		"npm:@vndv/pi-codegraph":         "pi-codegraph",
		"npm:pi-subagents@0.78.0":        "pi-subagents",
		"npm:@dietrichgebert/ponytail":   "ponytail",
		"npm:pi-ketch":                   "pi-ketch",
	} {
		if got := packageName(entry); got != want {
			t.Fatalf("%s: %q, want %q", entry, got, want)
		}
	}
}

// findPackageEntry returns the one packages entry with the name, and fails on no entry or on more
// than one.
func TestFindPackageEntry(t *testing.T) {
	settings := `{"packages":["npm:pi-ketch","./packages/pi-codegraph-ensure","npm:@vndv/pi-codegraph"]}`
	entry, err := findPackageEntry(settings, "bedrock", "pi-codegraph-ensure")
	if err != nil || entry != "./packages/pi-codegraph-ensure" {
		t.Fatalf("entry %q, %v", entry, err)
	}
	if _, err := findPackageEntry(settings, "bedrock", "pi-web-access"); err == nil {
		t.Error("a name without an entry must fail")
	}
	if _, err := findPackageEntry(`{"packages":["npm:@vndv/pi-codegraph","./x/pi-codegraph"]}`, "bedrock", "pi-codegraph"); err == nil {
		t.Error("two entries with the name must fail")
	}
	if _, err := findPackageEntry(`{"theme":"dark"}`, "bedrock", "pi-codegraph"); err == nil {
		t.Error("settings without packages must fail")
	}
}

// runWithoutPackage runs the removal on settings in a temporary file instead of the container path.
func runWithoutPackage(t *testing.T, entry, settings string) (map[string]any, error) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	file := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(file, []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	command := withoutPackageCommand(entry)
	command[2] = strings.Replace(command[2], piAgentDir+"/settings.json", file, 1)
	if out, err := exec.Command(command[0], command[1:]...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result, nil
}

// The removal drops exactly the entry and keeps the other settings; it fails when the entry is
// absent, since the arm would then not be an ablation.
func TestWithoutPackageScript(t *testing.T) {
	settings := `{"theme":"dark","packages":["npm:@vndv/pi-codegraph","./packages/pi-codegraph-ensure"]}`
	out, err := runWithoutPackage(t, "./packages/pi-codegraph-ensure", settings)
	if err != nil {
		t.Fatal(err)
	}
	packages, _ := json.Marshal(out["packages"])
	if string(packages) != `["npm:@vndv/pi-codegraph"]` || out["theme"] != "dark" {
		t.Fatalf("packages %s, theme %v", packages, out["theme"])
	}
	if _, err := runWithoutPackage(t, "./packages/pi-missing", settings); err == nil {
		t.Error("an entry that is not in packages must fail")
	}
}

// The package suffix names the removed package, and is empty without one.
func TestWithoutPackageRunIDSuffix(t *testing.T) {
	if got := WithoutPackageRunIDSuffix(""); got != "" {
		t.Fatalf("no package: %q, want empty", got)
	}
	if got := WithoutPackageRunIDSuffix("pi-codegraph-ensure"); got != "@nopkg-pi-codegraph-ensure" {
		t.Fatalf("package removed: %q", got)
	}
}

// The setup id is unchanged without the package flag, and has its own id with it.
func TestWithoutPackageChangesSetupId(t *testing.T) {
	filesHash, envContent, profile := "0123abcd", "KEY=value\n", "bedrock"
	before := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, "")))
	if got := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, (&PiSetup{}).ablationSuffix()))); got != before {
		t.Fatal("setup id without the package flag changed")
	}
	removed := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, profile, (&PiSetup{WithoutPackage: "pi-codegraph-ensure"}).ablationSuffix())))
	if removed == before {
		t.Fatal("removed package must have its own setup id")
	}
}

// The judge drops the skill flags with the ablations: it grades without them.
func TestJudgeSetupDropsSkills(t *testing.T) {
	agent := &PiSetup{Profile: "bedrock", GlobalSkills: new(dagger.Directory), WithoutSkill: "grill-me"}
	judge := agent.WithoutAblations()
	if judge.GlobalSkills != nil || judge.WithoutSkill != "" {
		t.Fatalf("judge keeps the skills: %v %q", judge.GlobalSkills != nil, judge.WithoutSkill)
	}
	if agent.GlobalSkills == nil || agent.WithoutSkill != "grill-me" {
		t.Fatal("WithoutAblations changed the agent setup")
	}
}

// The skills hash moves with any file of the global skills, and only with them.
func TestSkillsHashScript(t *testing.T) {
	for _, tool := range []string{"bash", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	dir := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hash := func() string {
		t.Helper()
		cmd := exec.Command("bash", "-c", skillsHashScript)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write("grill-me/SKILL.md", "skill")
	base := hash()
	if len(base) != 64 {
		t.Fatalf("not a sha256: %q", base)
	}
	if hash() != base {
		t.Fatal("the skills hash is not stable")
	}
	write("grill-me/notes.md", "extra")
	if hash() == base {
		t.Fatal("a new skill file did not change the skills hash")
	}
	write("grill-me/SKILL.md", "changed")
	if hash() == base {
		t.Fatal("a changed skill file did not change the skills hash")
	}
}
