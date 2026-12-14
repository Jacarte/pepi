#!/usr/bin/env bash
# Full local evals. Arms, all on profile bedrock:
#   base    = profile bedrock (with SKILL set: the global skills of SKILLS_DIR staged, the skill's "with" arm)
#   forced  = profile bedrock + --force-delegation (mandatory worker/reviewer rule; run id suffix @forced).
#             With SKILL set it also stages the skills, like base: the arms differ in delegation only.
#   noskill = base without the skill SKILL (--without-skill; run id suffix @skills@noskill-<SKILL>)
#   nohook  = base without the local package pi-codegraph-ensure in settings.json (--without-package; run id
#             suffix @nopkg-pi-codegraph-ensure). The package is the auto-index hook: the codegraph tools stay.
#             With SKILL set it also stages the skills, like base.
#
# Subset: SUITES="all tasks" (default; all = rust + go, tasks = the tasks repo) and TASKS=<comma names> filter the
# tasks suite (--task-names). Example, base and nohook on two tasks, five runs each, one arm per terminal:
#   SUITES=tasks TASKS=legacy-monolith,memory-stale-doc ARMS="base nohook" RUN_ARMS=base RUNS=5 ./test_all.sh
#   SUITES=tasks TASKS=legacy-monolith,memory-stale-doc ARMS="base nohook" RUN_ARMS=nohook RUNS=5 ./test_all.sh
# Each invocation compares only when every cached run of ARMS exists, so the last one to finish prints the report.
# The fixed names (base-t, nohook-t) stay the same across both invocations, so the cache is shared.
#
# Skill ablation (SKILL = a global skill or a repo skills/<name>; the repo wins on a name clash): SKILL=<name> ARMS="base noskill" ./test_all.sh <ref>. The global skills (SKILLS_DIR,
# default ~/.agents/skills) are staged into the image; noskill removes SKILL. Local only: CI has no
# host skills (see docs/evals-tasks.md, "Skill ablation"). noskill runs RUNS_NOSKILL times (default RUNS).
# Noise: a difference between two identical arms is noise. Run the base arm twice under different
# FIXED_PREFIX values (e.g. FIXED_PREFIX=n1 ARMS=base RUN_ARMS=base, then FIXED_PREFIX=n2 ...), compare
# the two sets, and read any skill effect against that spread.
#
# Cache: a run is cached under its run id = <fixed>-<i><suite suffix><ablation suffix> in
# ./evals_cache and is served without rerunning (only the judge report is regenerated). Keep the
# fixed names and the tasks ref stable to reuse finished runs.
#
# Usage: ./test_all.sh [TASKS_REF]      env: RUNS=3  ARMS="base forced"  RUN_ARMS=forced  FIXED_PREFIX=v2
#   SKILL=<name> SKILLS_DIR=~/.agents/skills RUNS_NOSKILL=$RUNS  (skill ablation, see above)
#   SUITES="all tasks"  TASKS=<comma names>  (subset, see above; TASKS needs the tasks suite)
#   FIXED_PREFIX=<p> prefixes every cache id (<p>-base, ...): a guaranteed fresh run, no cache reuse.
set -euo pipefail
cd "$(dirname "$0")"

REF=${1:-$(tr -d '[:space:]' < eval-tasks.ref)}   # pinned ref = cache hits for existing arms
SHA12=${REF:0:12}
RUNS=${RUNS:-3}
ARMS=${ARMS:-"base forced"}   # arms in the comparison
RUN_ARMS=${RUN_ARMS:-$ARMS}   # arms to execute (cached ones are skipped by the engine anyway)
CACHE=./evals_cache
COMPARE_ORDER="base forced noskill nohook"   # first present arm = baseline
SUITES=${SUITES:-"all tasks"}   # suites to run: all (rust + go), tasks
TASKS=${TASKS:-}                # tasks-suite filter (comma-separated names); empty: every task
SKILLS_DIR=${SKILLS_DIR:-$HOME/.agents/skills}   # host dir of the global skills (local runs only)
REPO_SKILLS_DIR=${REPO_SKILLS_DIR:-$PWD/skills}  # this repo's skills: merged over SKILLS_DIR, so SKILL may be either
SKILL=${SKILL:-}                              # skill of the ablation: noskill removes it
RUNS_NOSKILL=${RUNS_NOSKILL:-$RUNS}

# bash 3.2 (macOS) has no associative arrays: map arms with case.
arm_check() { case $1 in base|forced|noskill|nohook) ;; *) echo "unknown arm: $1" >&2; exit 1;; esac; }
profile_of() { echo bedrock; }
fixed_of()   { printf %s "${FIXED_PREFIX:+$FIXED_PREFIX-}$1"; }
# The skill arms stage the global skills; noskill also removes SKILL. Empty SKILL: no skill staging.
flags_of()   { case $1 in
  forced) if [[ -n $SKILL ]]; then echo "--force-delegation --global-skills=$SKILLS_DIR"; else echo "--force-delegation"; fi;;
  base) if [[ -n $SKILL ]]; then echo "--global-skills=$SKILLS_DIR"; fi;;
  noskill) echo "--global-skills=$SKILLS_DIR --without-skill=$SKILL";;
  nohook) if [[ -n $SKILL ]]; then echo "--global-skills=$SKILLS_DIR --without-package=pi-codegraph-ensure"; else echo "--without-package=pi-codegraph-ensure"; fi;;
  *) echo "";; esac; }
# Run id suffix the module appends for the flags.
suffix_of()  { case $1 in
  forced) if [[ -n $SKILL ]]; then echo "@forced@skills"; else echo "@forced"; fi;;
  base) if [[ -n $SKILL ]]; then echo "@skills"; fi;;
  noskill) echo "@skills@noskill-$SKILL";;
  nohook) if [[ -n $SKILL ]]; then echo "@skills@nopkg-pi-codegraph-ensure"; else echo "@nopkg-pi-codegraph-ensure"; fi;;
  *) echo "";; esac; }
runs_of()    { case $1 in noskill) echo "$RUNS_NOSKILL";; *) echo "$RUNS";; esac; }

[[ -f auth.json && -f .env ]] || { echo "need auth.json and .env here" >&2; exit 1; }
for a in $ARMS $RUN_ARMS; do arm_check "$a"; [[ -d profiles/$(profile_of "$a") ]] || { echo "missing profiles/$(profile_of "$a")" >&2; exit 1; }; done
if [[ " $ARMS $RUN_ARMS " == *" noskill "* || -n $SKILL ]]; then
  [[ -n $SKILL && ( -f $REPO_SKILLS_DIR/$SKILL/SKILL.md || -f $SKILLS_DIR/$SKILL/SKILL.md ) ]] || { echo "SKILL=<name> with $REPO_SKILLS_DIR/<name>/SKILL.md or $SKILLS_DIR/<name>/SKILL.md is needed for the skill arms" >&2; exit 1; }
  # One staged dir: global skills, then this repo's skills over them (same name = repo wins).
  MERGED_SKILLS=$(mktemp -d); trap 'rm -rf "$MERGED_SKILLS"' EXIT
  cp -RL "$SKILLS_DIR/." "$MERGED_SKILLS/" 2>/dev/null || true
  cp -RL "$REPO_SKILLS_DIR/." "$MERGED_SKILLS/"
  SKILLS_DIR=$MERGED_SKILLS
fi
echo "tasks ref: $REF (cache suffix @tasks@$SHA12), runs: $RUNS (noskill: $RUNS_NOSKILL), arms: $ARMS"
# Skill lint (./skills and ~/.agents/skills): non-fatal, so lint errors never block the evals.
bin/skill-lint || echo "skill-lint reported errors (non-fatal; see above)"

evals() { # $1=profile $2=fixed id $3=flags (word-split on purpose) $4=runs, rest = extra args
  local p=$1 id=$2 flags=$3 runs=$4; shift 4
  # shellcheck disable=SC2086
  dagger call daggervals evals \
    --auth=file://./auth.json --agent-env=file://./.env \
    --cache-dir="$CACHE" --agent-profile="$p" --runs="$runs" --fixed="$id" $flags "$@" \
    cache export --path="$CACHE"
}

for s in $SUITES; do case $s in all|tasks) ;; *) echo "unknown suite: $s (all or tasks)" >&2; exit 1;; esac; done
[[ -z $TASKS || " $SUITES " == *" tasks "* ]] || { echo "TASKS needs the tasks suite in SUITES" >&2; exit 1; }
# The task filter as the module names it: sorted, unique (the run id suffix @only=<names>).
ONLY=$(tr ',' '\n' <<< "$TASKS" | sed '/^[[:space:]]*$/d; s/^[[:space:]]*//; s/[[:space:]]*$//' | LC_ALL=C sort -u | paste -sd, -)

for a in $RUN_ARMS; do
  p=$(profile_of "$a"); f=$(fixed_of "$a"); fl=$(flags_of "$a"); n=$(runs_of "$a")
  for s in $SUITES; do
    if [[ $s == all ]]; then
      echo "=== $a ($p $fl): rust + go ===";  evals "$p" "$f" "$fl" "$n" --suite=all
    else
      echo "=== $a ($p $fl): tasks${TASKS:+ ($TASKS)} ===";  evals "$p" "$f-t" "$fl" "$n" --suite=tasks --tasks-ref="$REF" ${TASKS:+--task-names="$TASKS"}
    fi
  done
done

# Compare per suite. compare-runs needs --labels: same label = repeats of one arm, the first label is
# the baseline. File names are exactly the cached run ids. Reports are timestamped, never overwritten.
compare() { # $1=suite name  $2=run id template: %s=fixed id, %s=run part, then the arm's suffix is appended
  local files=() labels=() a f i n run file missing="" missing_ran=""
  for a in $COMPARE_ORDER; do
    [[ " $ARMS " == *" $a "* ]] || continue
    f=$(fixed_of "$a"); n=$(runs_of "$a")
    for i in $(seq 1 "$n"); do
      run="-$i"
      if [[ $n == 1 ]]; then run=""; fi   # engine.RunID: a single run has no -<i>
      file="$CACHE/$(printf "$2" "$f" "$run")$(suffix_of "$a")"
      files+=("$file"); labels+=("$a")
      if [[ ! -f $file ]]; then
        missing+=" $file"
        if [[ " $RUN_ARMS " == *" $a "* ]]; then missing_ran+=" $file"; fi
      fi
    done
  done
  # An arm run in another invocation is not cached yet: skip, the other one compares. A missing file of an arm
  # this invocation ran will not appear, so fail.
  if [[ -n $missing_ran ]]; then echo "compare $1: cached run missing for an arm run here:$missing_ran" >&2; exit 1; fi
  if [[ -n $missing ]]; then echo "compare $1 skipped, not cached yet:$missing"; return 0; fi
  local IFS=,; local joined_labels="${labels[*]}"; unset IFS
  local args=(); for x in "${files[@]}"; do args+=(--files="$x"); done
  local out="$CACHE/compare-$1-$(date +%Y%m%d-%H%M%S).md"
  dagger call daggervals compare-runs \
    --auth=file://./auth.json --agent-env=file://./.env --agent-profile=bedrock \
    "${args[@]}" --labels="$joined_labels" > "$out"
  echo "report: $out"
}
for s in $SUITES; do
  if [[ $s == all ]]; then compare all '%s%s@all'
  else compare tasks "%s-t%s@tasks@$SHA12${ONLY:+@only=$ONLY}"; fi
done
