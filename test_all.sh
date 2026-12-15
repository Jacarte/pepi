#!/usr/bin/env bash
# Full local evals. Arms, all on profile bedrock:
#   base    = profile bedrock (with SKILL set: the global skills of SKILLS_DIR staged, the skill's "with" arm)
#   forced  = profile bedrock + --force-delegation (mandatory worker/reviewer rule; run id suffix @forced).
#             With SKILL set it also stages the skills, like base: the arms differ in delegation only.
#   noskill = base without the skill SKILL (--without-skill; run id suffix @skills@noskill-<SKILL>)
#   nohook  = base without the local package pi-codegraph-ensure in settings.json (--without-package; run id
#             suffix @nopkg-pi-codegraph-ensure). The package is the auto-index hook: the codegraph tools stay.
#             With SKILL set it also stages the skills, like base.
#   forcecg = profile bedrock + --force-codegraph (mandatory codegraph-first discovery rule in AGENTS.md; run id
#             suffix @forcecg). Compare it with base and nohook; the nohook+forcecg combination has no index.
#   scoutnohook = forcescout without the codegraph hook (scout subagent with no index; run id @forcescout@nopkg-pi-codegraph-ensure)
#   forcescout = profile bedrock + --force-scout (the parent must delegate discovery to the scout subagent, which
#             starts with the codegraph tools; run id suffix @forcescout). Discovery suite: the scout children's
#             tool calls are counted apart (codegraphCallsChildren in bin/discovery-score).
#   archnoindex / archindexed / archforced = arch suite (one architecture question per repo, answered by the
#             main agent, no subagents; measured, not graded). archnoindex: no codegraph hook, no index (run id
#             suffix @nopkg-pi-codegraph-ensure). archindexed: --prebuilt-index (@prebuilt). archforced:
#             --prebuilt-index --force-codegraph (@forcecg@prebuilt). Scored by bin/arch-score, not compare-runs.
#   scoutprebuilt = forcescout with the CodeGraph index built before the agent starts (--prebuilt-index; run id
#             suffix @forcescout@prebuilt). Discovery suite only: the best case of a warm index. The build (codegraph
#             init in the task env, after the checkout) runs before pi starts, but in the same exec as the measured run.
#
# Subset: SUITES="all tasks" (default; all = rust + go, tasks = the tasks repo, go = the Go tasks g1..g5) and
# TASKS=<comma names> filter the tasks suite or the go suite (--task-names). Example, base and nohook on two tasks,
# five runs each, one arm per terminal:
#   SUITES=tasks TASKS=legacy-monolith,memory-stale-doc ARMS="base nohook" RUN_ARMS=base RUNS=5 ./test_all.sh
#   SUITES=tasks TASKS=legacy-monolith,memory-stale-doc ARMS="base nohook" RUN_ARMS=nohook RUNS=5 ./test_all.sh
# Go suite on one task, base and nohook, three runs each (the same run-id suffix @go@only=g1 for both arms):
#   SUITES=go TASKS=g1 ARMS="base nohook" RUN_ARMS=base RUNS=3 ./test_all.sh
# Codegraph-first arm against cached base and nohook (the compare reads their cached files):
#   SUITES=go TASKS=g1 ARMS="base nohook forcecg" RUN_ARMS=forcecg RUNS=3 ./test_all.sh
# Scout-delegation arm against cached base (discovery suite, one task, one run):
#   SUITES=discovery TASKS=g3 ARMS="base forcescout" RUN_ARMS=forcescout RUNS=1 ./test_all.sh
# Discovery (no fix: the agent lists the files, functions and dependents to change; scored after the runs
# against the golden patches by bin/discovery-score, no LLM; the report is a markdown table, not compare-runs):
#   SUITES=discovery TASKS=g1,g2,g3,g4,g5 ARMS="base nohook" RUN_ARMS=base RUNS=3 ./test_all.sh
# Arch (one architecture question per repo, main agent only, no grading; mean, min-max and the README-style
# median table by bin/arch-score). Arms archnoindex, archindexed, archforced (see above):
#   SUITES=arch TASKS=a2 ARMS="archnoindex archindexed archforced" RUN_ARMS="archnoindex archindexed archforced" RUNS=1 FIXED_PREFIX=archpilot ./test_all.sh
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
#   SUITES="all tasks"  TASKS=<comma names>  (subset, see above; TASKS needs the tasks, go or discovery suite)
#   FIXED_PREFIX=<p> prefixes every cache id (<p>-base, ...): a guaranteed fresh run, no cache reuse.
set -euo pipefail
cd "$(dirname "$0")"

REF=${1:-$(tr -d '[:space:]' < eval-tasks.ref)}   # pinned ref = cache hits for existing arms
SHA12=${REF:0:12}
RUNS=${RUNS:-3}
ARMS=${ARMS:-"base forced"}   # arms in the comparison
RUN_ARMS=${RUN_ARMS:-$ARMS}   # arms to execute (cached ones are skipped by the engine anyway)
CACHE=./evals_cache
COMPARE_ORDER="base forced noskill nohook forcecg forcescout scoutnohook scoutprebuilt archnoindex archindexed archforced"   # first present arm = baseline
SUITES=${SUITES:-"all tasks"}   # suites to run: all (rust + go), tasks, go, discovery
TASKS=${TASKS:-}                # tasks or go suite filter (comma-separated names); empty: every task
SKILLS_DIR=${SKILLS_DIR:-$HOME/.agents/skills}   # host dir of the global skills (local runs only)
REPO_SKILLS_DIR=${REPO_SKILLS_DIR:-$PWD/skills}  # this repo's skills: merged over SKILLS_DIR, so SKILL may be either
SKILL=${SKILL:-}                              # skill of the ablation: noskill removes it
RUNS_NOSKILL=${RUNS_NOSKILL:-$RUNS}

# bash 3.2 (macOS) has no associative arrays: map arms with case.
arm_check() { case $1 in base|forced|noskill|nohook|forcecg|forcescout|scoutnohook|scoutprebuilt|archnoindex|archindexed|archforced) ;; *) echo "unknown arm: $1" >&2; exit 1;; esac; }
profile_of() { echo bedrock; }
fixed_of()   { printf %s "${FIXED_PREFIX:+$FIXED_PREFIX-}$1"; }
# The skill arms stage the global skills; noskill also removes SKILL. Empty SKILL: no skill staging.
flags_of()   { case $1 in
  forced) if [[ -n $SKILL ]]; then echo "--force-delegation --global-skills=$SKILLS_DIR"; else echo "--force-delegation"; fi;;
  base) if [[ -n $SKILL ]]; then echo "--global-skills=$SKILLS_DIR"; fi;;
  forcecg) if [[ -n $SKILL ]]; then echo "--force-codegraph --global-skills=$SKILLS_DIR"; else echo "--force-codegraph"; fi;;
  forcescout) if [[ -n $SKILL ]]; then echo "--force-scout --global-skills=$SKILLS_DIR"; else echo "--force-scout"; fi;;
  scoutnohook) echo "--force-scout --without-package=pi-codegraph-ensure";;
  scoutprebuilt) echo "--force-scout --prebuilt-index";;
  archnoindex) echo "--without-package=pi-codegraph-ensure";;
  archindexed) echo "--prebuilt-index";;
  archforced) echo "--prebuilt-index --force-codegraph";;
  noskill) echo "--global-skills=$SKILLS_DIR --without-skill=$SKILL";;
  nohook) if [[ -n $SKILL ]]; then echo "--global-skills=$SKILLS_DIR --without-package=pi-codegraph-ensure"; else echo "--without-package=pi-codegraph-ensure"; fi;;
  *) echo "";; esac; }
# Run id suffix the module appends for the flags.
suffix_of()  { case $1 in
  forced) if [[ -n $SKILL ]]; then echo "@forced@skills"; else echo "@forced"; fi;;
  base) if [[ -n $SKILL ]]; then echo "@skills"; fi;;
  forcecg) if [[ -n $SKILL ]]; then echo "@forcecg@skills"; else echo "@forcecg"; fi;;
  forcescout) if [[ -n $SKILL ]]; then echo "@forcescout@skills"; else echo "@forcescout"; fi;;
  scoutnohook) echo "@forcescout@nopkg-pi-codegraph-ensure";;
  scoutprebuilt) echo "@forcescout@prebuilt";;
  archnoindex) echo "@nopkg-pi-codegraph-ensure";;
  archindexed) echo "@prebuilt";;
  archforced) echo "@forcecg@prebuilt";;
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

for s in $SUITES; do case $s in all|tasks|go|discovery|arch) ;; *) echo "unknown suite: $s (all, tasks, go, discovery or arch)" >&2; exit 1;; esac; done
[[ -z $TASKS || " $SUITES " == *" tasks "* || " $SUITES " == *" go "* || " $SUITES " == *" discovery "* || " $SUITES " == *" arch "* ]] || { echo "TASKS needs the tasks, go, discovery or arch suite in SUITES" >&2; exit 1; }
# The task filter as the module names it: sorted, unique (the run id suffix @only=<names>).
ONLY=$(tr ',' '\n' <<< "$TASKS" | sed '/^[[:space:]]*$/d; s/^[[:space:]]*//; s/[[:space:]]*$//' | LC_ALL=C sort -u | paste -sd, -)

for a in $RUN_ARMS; do
  p=$(profile_of "$a"); f=$(fixed_of "$a"); fl=$(flags_of "$a"); n=$(runs_of "$a")
  for s in $SUITES; do
    if [[ $s == all ]]; then
      echo "=== $a ($p $fl): rust + go ===";  evals "$p" "$f" "$fl" "$n" --suite=all
    elif [[ $s == go ]]; then
      echo "=== $a ($p $fl): go${TASKS:+ ($TASKS)} ===";  evals "$p" "$f" "$fl" "$n" --suite=go ${TASKS:+--task-names="$TASKS"}
    elif [[ $s == discovery ]]; then
      echo "=== $a ($p $fl): discovery${TASKS:+ ($TASKS)} ===";  evals "$p" "$f-d" "$fl" "$n" --suite=discovery ${TASKS:+--task-names="$TASKS"}
    elif [[ $s == arch ]]; then
      echo "=== $a ($p $fl): arch${TASKS:+ ($TASKS)} ===";  evals "$p" "$f-a" "$fl" "$n" --suite=arch ${TASKS:+--task-names="$TASKS"}
    else
      echo "=== $a ($p $fl): tasks${TASKS:+ ($TASKS)} ===";  evals "$p" "$f-t" "$fl" "$n" --suite=tasks --tasks-ref="$REF" ${TASKS:+--task-names="$TASKS"}
    fi
  done
done

# Compare per suite. compare-runs needs --labels: same label = repeats of one arm, the first label is
# the baseline. File names are exactly the cached run ids. Reports are timestamped, never overwritten.
compare() { # $1=suite name  $2=run id template: %s=fixed id, %s=run part, then the arm's suffix is appended
  local files=() labels=() a f i n run file base cmp_dir="" missing="" missing_ran=""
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
  if [[ $1 == arch ]]; then
    # The arch runs are measured on their cached files (no LLM, no compare-runs); the files keep their names.
    local out="$CACHE/arch-score-$(date +%Y%m%d-%H%M%S).md" arm_args=() idx
    for idx in "${!files[@]}"; do arm_args+=(--arm "${labels[$idx]}=${files[$idx]}"); done
    bin/arch-score "${arm_args[@]}" > "$out"
    echo "report: $out"
    return 0
  fi
  if [[ $1 == discovery ]]; then
    # The discovery runs are scored on their cached files (no LLM, no compare-runs); the files keep their names.
    local out="$CACHE/discovery-score-$(date +%Y%m%d-%H%M%S).md" arm_args=() idx
    for idx in "${!files[@]}"; do arm_args+=(--arm "${labels[$idx]}=${files[$idx]}"); done
    bin/discovery-score "${arm_args[@]}" > "$out"
    echo "report: $out"
    return 0
  fi
  local IFS=,; local joined_labels="${labels[*]}"; unset IFS
  # dagger splits --files on commas: a name with a comma (a task filter of two or more names) is copied
  # to a comma-free name in a temp dir first.
  local args=(); for x in "${files[@]}"; do
    base=$(basename "$x")
    if [[ $base == *,* ]]; then
      [[ -n $cmp_dir ]] || { mkdir -p "$CACHE/_cmp"; cmp_dir=$(mktemp -d "$CACHE/_cmp/compare.XXXXXX"); }
      cp "$x" "$cmp_dir/${base//,/_}"; x="$cmp_dir/${base//,/_}"
    fi
    args+=(--files="$x")
  done
  local out="$CACHE/compare-$1-$(date +%Y%m%d-%H%M%S).md" status=0
  dagger call daggervals compare-runs \
    --auth=file://./auth.json --agent-env=file://./.env --agent-profile=bedrock \
    "${args[@]}" --labels="$joined_labels" > "$out" || status=$?
  [[ -z $cmp_dir ]] || rm -rf "$cmp_dir"
  [[ $status == 0 ]] || exit "$status"
  echo "report: $out"
}
for s in $SUITES; do
  if [[ $s == all ]]; then compare all '%s%s@all'
  elif [[ $s == go ]]; then compare go "%s%s@go${ONLY:+@only=$ONLY}"
  elif [[ $s == discovery ]]; then compare discovery "%s-d%s@discovery${ONLY:+@only=$ONLY}"
  elif [[ $s == arch ]]; then compare arch "%s-a%s@arch${ONLY:+@only=$ONLY}"
  else compare tasks "%s-t%s@tasks@$SHA12${ONLY:+@only=$ONLY}"; fi
done
