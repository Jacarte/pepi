package setup

import (
	"context"
	"crypto/sha256"
	"dagger/daggervals/internal/dagger"
	"dagger/daggervals/internal/evals/memory"
	"encoding/hex"
	"strings"
)

type PiSetup struct {
	Workspace *dagger.Directory
	Auth      *dagger.Secret
	Env       *dagger.EnvFile
	Profile   string
	// Bake copies the workspace into the image filesystem (instead of mounting it)
	// and skips the auth mount; Auth and Env may then be nil. A baked image carries
	// no ablation: ForceDelegation with Bake fails.
	Bake bool
	// Memory rewrites the hippocampus section (and, off, the extensions list) in the
	// container's settings.json only; the profiles on disk are not touched.
	Memory memory.Mode
	// ForceDelegation appends the mandatory delegation section to AGENTS.md (see
	// appendForcedDelegation). Resolve must run first.
	ForceDelegation bool
	// ForceCodegraph appends the mandatory CodeGraph discovery section to AGENTS.md (see
	// forcedCodegraphSection). It runs after ForceDelegation's section. Resolve must run first.
	ForceCodegraph bool
	// ForceScout appends the mandatory scout discovery section to AGENTS.md (see forcedScoutSection).
	// It runs after ForceCodegraph's section. Resolve must run first.
	ForceScout bool
	// PrebuiltIndex builds the CodeGraph index of the discovery checkout before the agent starts
	// (see task.DiscoveryTestEnv). Eval-only, like ForceDelegation; it changes no AGENTS.md.
	PrebuiltIndex bool
	// GlobalSkills are the skills staged at ~/.agents/skills, one folder per skill with a SKILL.md
	// (see applySkills). Nil stages none. Eval-only, like ForceDelegation.
	GlobalSkills *dagger.Directory
	// WithoutSkill names the skill of GlobalSkills that is left out of the image (--without-skill).
	WithoutSkill string
	// WithoutPackage names the local package (its folder, e.g. pi-codegraph-ensure) whose settings.json
	// packages entry is removed from the image (--without-package). Eval-only, like ForceDelegation.
	WithoutPackage string
	// ablationAgents is the AGENTS.md text Resolve computed for the forced sections.
	ablationAgents *string
	// withoutPackageEntry is the exact packages entry Resolve found for WithoutPackage.
	withoutPackageEntry string
}

// memorySettingsScript is run by node with the mode, the base URL and the project id. On needs
// the profile's hippocampus section. The maximum timeout keeps a slow server LLM from cutting
// the capture pi waits for before exiting, or the recall; legacy scopes are empty on a fresh
// server, and one failed scope fails the whole recall. Off, enabled:false stops recall and
// capture but leaves the parent's tool registered, so its auto-discovered entry point is
// excluded; children keep the read-only tool, which pi-subagents requires.
const memorySettingsScript = `
const fs = require('fs');
const [mode, baseUrl, projectId] = process.argv.slice(1);
const file = '` + memory.SettingsPath + `';
const settings = JSON.parse(fs.readFileSync(file, 'utf8'));
const hippocampus = settings.hippocampus;
if (mode === 'on') {
  if (!hippocampus) {
    console.error(file + ': no hippocampus section to use the memory service');
    process.exit(1);
  }
  settings.hippocampus = { ...hippocampus, enabled: true, baseUrl, projectId, requestTimeoutMs: 30000, recallLegacyCwd: false, legacyUserIds: [] };
} else {
  settings.hippocampus = { ...hippocampus, enabled: false };
  settings.extensions = [...(settings.extensions ?? []), '-extensions/hippocampus.ts'];
}
fs.writeFileSync(file, JSON.stringify(settings, null, 2) + '\n');
`

// withoutPackageScript is run by node with the packages entry to remove. It removes exactly one
// entry equal to it from the container's settings.json and fails otherwise, so the ablation
// cannot run with the package still loaded.
const withoutPackageScript = `
const fs = require('fs');
const [entry] = process.argv.slice(1);
const file = '` + piAgentDir + `/settings.json';
const settings = JSON.parse(fs.readFileSync(file, 'utf8'));
const packages = settings.packages ?? [];
const kept = packages.filter((p) => p !== entry);
if (packages.length - kept.length !== 1) {
  console.error(file + ': expected one packages entry ' + entry + ', removed ' + (packages.length - kept.length));
  process.exit(1);
}
settings.packages = kept;
fs.writeFileSync(file, JSON.stringify(settings, null, 2) + '\n');
`

// withoutPackageCommand is the settings rewrite of the packages entry, passed as an argument.
func withoutPackageCommand(entry string) []string {
	return []string{"node", "-e", withoutPackageScript, entry}
}

// memorySettingsCommand is the settings rewrite of mode, nil for memory.Untouched.
func memorySettingsCommand(mode memory.Mode) []string {
	if mode == memory.Untouched {
		return nil
	}
	return []string{"node", "-e", memorySettingsScript, string(mode), memory.BaseURL, memory.ProjectID}
}

// Copy needed files, setup
// the needed for pi and return a new Container setup function
func (c *PiSetup) Setup() dagger.WithContainerFunc {
	if err := c.validateAblations(); err != nil {
		panic(err)
	}

	return func(container *dagger.Container) *dagger.Container {

		// install pi
		container = container.WithExec([]string{"npm", "install", "-g", "--ignore-scripts", "@earendil-works/pi-coding-agent"})
		// install codegraph
		container = container.WithExec([]string{"npm", "install", "-g", "@colbymchenry/codegraph"})

		if c.Bake {
			container = container.WithDirectory("/root/.pi/agent", c.Workspace).
				WithExec([]string{"/root/.pi/agent/profile.sh", c.Profile})
		} else {
			// Copy the workspace to the container
			// A repo skill (workspace skills/<name>) is ablated too: --without-skill drops it from the workspace.
			workspace := c.Workspace
			if c.WithoutSkill != "" {
				workspace = workspace.WithoutDirectory("skills/" + c.WithoutSkill)
			}
			container = container.WithMountedDirectory("/root/.pi/agent", workspace).
				WithMountedSecret("/root/.pi/agent/auth.json", c.Auth).
				WithExec([]string{"/root/.pi/agent/profile.sh", c.Profile})
			// The eval-only ablation writes AGENTS.md after profile.sh; a baked image never has it.
			container = c.applyAblations(container)
			container = c.applySkills(container)
			container = c.applyWithoutPackage(container)
			// TODO install ketch
			// TODO install herdr
		}
		// FIXME
		// remove the current /Users/<user/.pi in the settings.json fixed extension paths
		// in favor of /root/.pi after copying settings.json to the root folder
		container = container.WithExec([]string{"bash", "-c", `
					sed -i 's|/Users/[^/]*/.pi|/root/.pi|g' /root/.pi/agent/settings.json
			`})
		if command := memorySettingsCommand(c.Memory); command != nil {
			container = container.WithExec(command)
		}

		if c.Env != nil {
			container = container.WithEnvFileVariables(c.Env)
		}

		// TODO Set some MCPs as services

		// Return the container with the setup done
		return container
	}
}

// setupFilesHashScript hashes, from the current directory, only the files that define the
// agent setup; $1 is the profile. Volatile workspace files (budget history, caches, run
// history, ...) and CI files (.github, eval-baseline, .eval.track) must not change the run ID.
// Root settings.json/mcp.json are overlaid by the profile, so the profile directory is hashed
// instead.
const setupFilesHashScript = `
paths=()
for p in AGENTS.md profile.sh extensions skills prompts workflows "profiles/$1" .dagger; do
  [ -e "$p" ] && paths+=("$p")
done
find "${paths[@]}" -type f -not -path '*/node_modules/*' -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1
`

// skillsHashScript hashes, from the current directory, every file of the global skills. Unlike
// Directory.Digest, its output does not change between Dagger releases.
const skillsHashScript = `find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1`

func (c *PiSetup) GetSetupId(ctx context.Context, container *dagger.Container) (string, error) {

	withFilesContainer := container.WithDirectory("/root/.pi/agent", c.Workspace)

	shaFolder, err := withFilesContainer.WithWorkdir("/root/.pi/agent").WithExec([]string{"bash", "-c", setupFilesHashScript, "_", c.Profile}).Stdout(ctx)
	if err != nil {
		return "", err
	}

	envContent, err := c.Env.AsFile().Contents(ctx)
	if err != nil {
		return "", err
	}
	// The staged skills are not in the workspace: their digest joins the files hash.
	filesHash := strings.TrimSpace(shaFolder)
	if c.GlobalSkills != nil {
		skillsDigest, err := container.WithDirectory("/skills", c.GlobalSkills).WithWorkdir("/skills").
			WithExec([]string{"bash", "-c", skillsHashScript}).Stdout(ctx)
		if err != nil {
			return "", err
		}
		filesHash += strings.TrimSpace(skillsDigest)
	}
	// The final id is sha256(files hash + env content + profile name + ablation suffix), hex, no newline.
	sum := sha256.Sum256([]byte(setupIdInput(filesHash, envContent, c.Profile, c.ablationSuffix())))
	return hex.EncodeToString(sum[:]), nil

}
