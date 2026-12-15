package setup

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"

	"dagger/daggervals/internal/dagger"
)

// The ablation flags of Evals are off by default; with them off the setup, the run id and the
// setup id are the ones without the flags.
//
//   - --force-delegation appends the mandatory delegation section to AGENTS.md.
//   - --force-codegraph appends the mandatory CodeGraph discovery section to AGENTS.md.
//   - --force-scout appends the mandatory scout discovery section to AGENTS.md.
//   - --prebuilt-index builds the CodeGraph index of the discovery checkout before the agent starts.
//   - --global-skills stages skills at ~/.agents/skills in the eval image (one folder per skill).
//   - --without-skill removes one of those skills from the image (the skill ablation arm).
//   - --without-package removes one local package from the settings.json packages of the image.

// piAgentDir is the agent directory in the eval container.
const piAgentDir = "/root/.pi/agent"

// globalSkillsDir is where the global skills of the agent live in the eval container.
const globalSkillsDir = "/root/.agents/skills"

// forcedDelegationSection is appended to AGENTS.md by --force-delegation.
const forcedDelegationSection = "## Mandatory delegation (evaluation ablation)\n\n" +
	"For any task that edits code, the parent must delegate the implementation to a `worker` subagent " +
	"and have a `reviewer` subagent check the result before finishing. The final report must say that both happened.\n"

// forcedCodegraphSection is appended to AGENTS.md by --force-codegraph.
const forcedCodegraphSection = "## Mandatory: CodeGraph discovery (eval)\n\n" +
	"The repo has a CodeGraph index at its git root. BEFORE any grep, find, cat, ls -R or read of source files " +
	"you MUST call codegraph_explore (or codegraph_search) for the task area, then use codegraph_node, " +
	"codegraph_callers, codegraph_callees or codegraph_impact for symbol details and call paths. Use bash/grep " +
	"only for literal text and to read exact lines right before editing. If a codegraph call fails, report the " +
	"error and continue with bash.\n"

// forcedScoutSection is appended to AGENTS.md by --force-scout. It is the scout arm: the parent
// delegates discovery to the scout subagent, which must start with the codegraph tools.
const forcedScoutSection = "## Mandatory: scout discovery (eval)\n\n" +
	"Before exploring the repository yourself you MUST delegate discovery to the `scout` subagent " +
	"(subagent tool, agent scout) with the full task text. Tell scout to use the codegraph_* tools first: " +
	"the repo has a CodeGraph index at its git root. Base your answer on the scout handoff. Do not grep or " +
	"read the repo yourself except to verify specific lines.\n"

// skillNamePattern matches a skill folder name: a single path element, never a path.
var skillNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// packageNamePattern matches the name of a package, as packageName returns it: a plain name.
var packageNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// AblationRunIDSuffix is appended to the run id: @forced with forceDelegation, @forcecg with
// forceCodegraph and @forcescout with forceScout, in that order; empty when all are off.
func AblationRunIDSuffix(forceDelegation, forceCodegraph, forceScout bool) string {
	suffix := ""
	if forceDelegation {
		suffix += "@forced"
	}
	if forceCodegraph {
		suffix += "@forcecg"
	}
	if forceScout {
		suffix += "@forcescout"
	}
	return suffix
}

// PrebuiltIndexRunIDSuffix is appended to the run id for --prebuilt-index: @prebuilt. Empty when off.
func PrebuiltIndexRunIDSuffix(prebuiltIndex bool) string {
	if prebuiltIndex {
		return "@prebuilt"
	}
	return ""
}

// SkillRunIDSuffix is appended to the run id for the skill flags: @skills when skills are staged,
// and @noskill-<name> too when withoutSkill names the skill left out. Empty without skills.
func SkillRunIDSuffix(staged bool, withoutSkill string) string {
	switch {
	case !staged:
		return ""
	case withoutSkill != "":
		return "@skills@noskill-" + withoutSkill
	default:
		return "@skills"
	}
}

// WithoutPackageRunIDSuffix is appended to the run id for --without-package: @nopkg-<name>. Empty
// when no package is removed.
func WithoutPackageRunIDSuffix(withoutPackage string) string {
	if withoutPackage == "" {
		return ""
	}
	return "@nopkg-" + withoutPackage
}

// packageName is the name --without-package matches a settings.json packages entry by: the folder
// of a local path (./packages/pi-codegraph-ensure is pi-codegraph-ensure), or the package name of
// an npm entry without its version (npm:@vndv/pi-codegraph@1.0.0 is pi-codegraph).
func packageName(entry string) string {
	if strings.HasPrefix(entry, "./") || strings.HasPrefix(entry, "../") || strings.HasPrefix(entry, "/") {
		return path.Base(strings.TrimSuffix(entry, "/"))
	}
	name := strings.TrimPrefix(entry, "npm:")
	if at := strings.LastIndex(name, "@"); at > 0 {
		name = name[:at]
	}
	return path.Base(name)
}

// setupIdInput is what GetSetupId hashes: the workspace files hash (with the staged skills
// digest), the env content, the profile and the ablation suffixes. The suffixes are empty with
// the flags off, so the input is unchanged.
func setupIdInput(filesHash, envContent, profile, ablations string) string {
	return filesHash + envContent + profile + ablations
}

// checkAblationFlags rejects the flags that a baked agent image (PiSetup.Bake) cannot carry, and
// a skill to remove that is not staged or not a plain name, and a package name that is not plain.
func checkAblationFlags(forceDelegation, forceCodegraph, forceScout, prebuiltIndex, staged bool, withoutSkill, withoutPackage string, bake bool) error {
	if bake && forceDelegation {
		return fmt.Errorf("--force-delegation is eval-only: a baked agent image (PiSetup.Bake) cannot carry it")
	}
	if bake && forceCodegraph {
		return fmt.Errorf("--force-codegraph is eval-only: a baked agent image (PiSetup.Bake) cannot carry it")
	}
	if bake && forceScout {
		return fmt.Errorf("--force-scout is eval-only: a baked agent image (PiSetup.Bake) cannot carry it")
	}
	if bake && prebuiltIndex {
		return fmt.Errorf("--prebuilt-index is eval-only: a baked agent image (PiSetup.Bake) cannot carry it")
	}
	if bake && (staged || withoutSkill != "") {
		return fmt.Errorf("--global-skills and --without-skill are eval-only: a baked agent image (PiSetup.Bake) cannot carry them")
	}
	if bake && withoutPackage != "" {
		return fmt.Errorf("--without-package is eval-only: a baked agent image (PiSetup.Bake) cannot carry it")
	}
	if withoutPackage != "" && !packageNamePattern.MatchString(withoutPackage) {
		return fmt.Errorf("--without-package=%q must be a package name", withoutPackage)
	}
	if withoutSkill != "" && !staged {
		return fmt.Errorf("--without-skill=%s needs --global-skills: there is no skill to remove", withoutSkill)
	}
	if withoutSkill != "" && !skillNamePattern.MatchString(withoutSkill) {
		return fmt.Errorf("--without-skill=%q must be a skill folder name", withoutSkill)
	}
	return nil
}

// validateAblations checks the flags of the setup (see checkAblationFlags).
func (c *PiSetup) validateAblations() error {
	return checkAblationFlags(c.ForceDelegation, c.ForceCodegraph, c.ForceScout, c.PrebuiltIndex, c.GlobalSkills != nil, c.WithoutSkill, c.WithoutPackage, c.Bake)
}

// ablationSuffix is the run id suffix of the flags: the ablation, the skill and the package suffixes.
func (c *PiSetup) ablationSuffix() string {
	return AblationRunIDSuffix(c.ForceDelegation, c.ForceCodegraph, c.ForceScout) + PrebuiltIndexRunIDSuffix(c.PrebuiltIndex) +
		SkillRunIDSuffix(c.GlobalSkills != nil, c.WithoutSkill) + WithoutPackageRunIDSuffix(c.WithoutPackage)
}

// WithoutAblations returns a copy of the setup with the flags off and no resolved AGENTS.md. The
// judge uses it: it grades the agent under test and must not run with its ablation.
func (c *PiSetup) WithoutAblations() *PiSetup {
	judge := *c
	judge.ForceDelegation = false
	judge.ForceCodegraph = false
	judge.ForceScout = false
	judge.PrebuiltIndex = false
	judge.ablationAgents = nil
	judge.GlobalSkills = nil
	judge.WithoutSkill = ""
	judge.WithoutPackage = ""
	judge.withoutPackageEntry = ""
	return &judge
}

// Resolve checks the flags, reads AGENTS.md with the profile applied to compute the text
// --force-delegation writes into it, and finds the settings.json entry --without-package removes.
// It must run before Setup; Setup fails otherwise.
func (c *PiSetup) Resolve(ctx context.Context) error {
	if err := c.validateAblations(); err != nil {
		return err
	}
	if c.WithoutSkill != "" {
		// A missing skill would be removed as nothing, and the arm would not be an ablation.
		found, err := c.GlobalSkills.Exists(ctx, c.WithoutSkill+"/SKILL.md", dagger.DirectoryExistsOpts{ExpectedType: dagger.ExistsTypeRegularType})
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("--without-skill=%s: --global-skills has no %s/SKILL.md", c.WithoutSkill, c.WithoutSkill)
		}
	}
	if c.WithoutPackage != "" {
		entry, err := c.packageEntry(ctx)
		if err != nil {
			return err
		}
		c.withoutPackageEntry = entry
	}
	if !c.ForceDelegation && !c.ForceCodegraph && !c.ForceScout {
		return nil
	}
	agents, err := c.effectiveFile(ctx, "AGENTS.md")
	if err != nil {
		return err
	}
	if c.ForceDelegation {
		agents = appendForcedDelegation(agents)
	}
	if c.ForceCodegraph {
		agents = appendSection(agents, forcedCodegraphSection)
	}
	if c.ForceScout {
		agents = appendSection(agents, forcedScoutSection)
	}
	c.ablationAgents = &agents
	return nil
}

// packageEntry is the one packages entry of the profile's settings.json that WithoutPackage names.
// It fails when none or more than one entry has that name, so the ablation always removes one.
func (c *PiSetup) packageEntry(ctx context.Context) (string, error) {
	text, err := c.effectiveFile(ctx, "settings.json")
	if err != nil {
		return "", err
	}
	return findPackageEntry(text, c.Profile, c.WithoutPackage)
}

// findPackageEntry returns the one packages entry of settings.json text (of profile) whose name
// (see packageName) is name. It fails when none or more than one entry has it.
func findPackageEntry(settingsText, profile, name string) (string, error) {
	var settings struct {
		Packages []string `json:"packages"`
	}
	if err := json.Unmarshal([]byte(settingsText), &settings); err != nil {
		return "", fmt.Errorf("settings.json of profile %s: %w", profile, err)
	}
	var found []string
	for _, entry := range settings.Packages {
		if packageName(entry) == name {
			found = append(found, entry)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("--without-package=%s: profile %s has no packages entry named %s", name, profile, name)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("--without-package=%s: profile %s has %d packages entries named %s: %q", name, profile, len(found), name, found)
	}
}

// applyAblations writes the AGENTS.md Resolve computed into the container of an eval, after
// profile.sh has applied the profile.
func (c *PiSetup) applyAblations(container *dagger.Container) *dagger.Container {
	if !c.ForceDelegation && !c.ForceCodegraph && !c.ForceScout {
		return container
	}
	if c.ablationAgents == nil {
		panic("PiSetup: Resolve must run before Setup when an ablation flag is set")
	}
	return container.WithNewFile(piAgentDir+"/AGENTS.md", *c.ablationAgents)
}

// applySkills stages the global skills at ~/.agents/skills, without the skill --without-skill names.
func (c *PiSetup) applySkills(container *dagger.Container) *dagger.Container {
	if c.GlobalSkills == nil {
		return container
	}
	skills := c.GlobalSkills
	if c.WithoutSkill != "" {
		skills = skills.WithoutDirectory(c.WithoutSkill)
	}
	return container.WithDirectory(globalSkillsDir, skills)
}

// applyWithoutPackage removes the packages entry Resolve found from the container's settings.json,
// after profile.sh has overlaid the profile.
func (c *PiSetup) applyWithoutPackage(container *dagger.Container) *dagger.Container {
	if c.WithoutPackage == "" {
		return container
	}
	if c.withoutPackageEntry == "" {
		panic("PiSetup: Resolve must run before Setup when --without-package is set")
	}
	return container.WithExec(withoutPackageCommand(c.withoutPackageEntry))
}

// appendForcedDelegation appends forcedDelegationSection to AGENTS.md text after a blank line.
func appendForcedDelegation(text string) string {
	return appendSection(text, forcedDelegationSection)
}

// appendSection appends section to AGENTS.md text after a blank line.
func appendSection(text, section string) string {
	base := text
	if base != "" && !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	if base != "" {
		base += "\n"
	}
	return base + section
}

// effectiveFile is the text of an agent file as profile.sh leaves it: the profile's file when the
// profile has one, else the workspace root file.
func (c *PiSetup) effectiveFile(ctx context.Context, name string) (string, error) {
	if c.Profile == "" || strings.Contains(c.Profile, "/") || strings.HasPrefix(c.Profile, ".") {
		return "", fmt.Errorf("invalid profile name %q", c.Profile)
	}
	path := "profiles/" + c.Profile + "/" + name
	overlaid, err := c.Workspace.Exists(ctx, path, dagger.DirectoryExistsOpts{ExpectedType: dagger.ExistsTypeRegularType})
	if err != nil {
		return "", err
	}
	if !overlaid {
		path = name
	}
	return c.Workspace.File(path).Contents(ctx)
}
