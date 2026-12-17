# Replay historical code reviews

From the Pepi root, use `/eval-builder` in Pi or the commands below with
Node.js 24, Git and Dagger. This measures whether frozen lessons help a
diff-only reviewer. Production `/pr-review` also examines repository context
and uses a different orchestration. Replay neither tests Hippocampus retrieval
nor publishes comments.

## Curate one repository per manifest

Use a full Git checkout. Keep cases, lessons, credentials and reports in a
private directory outside both repositories. The examples assume the target
is at `$HOME/src/project` and your private directory is `$HOME/review-evals`.

```bash
node scripts/review-evals/cli.mjs discover "$HOME/src/project" 20
```

Discovery examines fix and revert commits reachable from HEAD. Blame and
revert links produce leads. Verify the introducing change, symptom and fix
yourself. Select comparable clean controls by hand. Assign related changes to
the same split before tuning, reserving later examples for holdout.

Save a case as `$HOME/review-evals/case.json`. Replace the illustrative Git
revisions, file and line with real values. Use the original merge base and
reviewed head, with a later fix descended from that head. Each expected defect
needs a unique ID and an added line in the post-change file.

```json
{
  "id": "cache-1", "split": "dev",
  "base": "abc1234^", "head": "abc1234", "fix": "def5678",
  "expected": [
    {"id": "stale", "file": "cache.go", "line": 42,
     "description": "Replacing an entry preserves its expired deadline, so the next read drops the replacement."}
  ]
}
```

For a clean control use `"fix": null` and `"expected": []`. Repeat for each
approved case, including cases with `"split": "holdout"`.

```bash
node scripts/review-evals/cli.mjs add "$HOME/src/project" "$HOME/review-evals/cases.json" "$HOME/review-evals/case.json"
```

`add` freezes the diff and revisions. It computes each target's `priorFixes`
from dev fixes that are ancestors of the target base. Keep this generated
manifest intact. Replay trusts that ancestry information, so verify it before
every run. `verify` recomputes each pinned diff and `priorFixes` from Git and
prints the full-manifest `datasetHash`:

```bash
node scripts/review-evals/cli.mjs verify "$HOME/src/project" "$HOME/review-evals/cases.json"
```

## Compare a baseline with lessons

Use the same profile, model, Pepi revision, dataset and trial count in both
runs. Obtain explicit approval before spending model credits. Each trial
calls Pi five times for correctness, tests, maintainability, code-only and
synthesis, then once more when both expected and reported findings exist.
Pi runs without tools, memory or GitHub access. It loads no extensions except
the npm provider packages listed in the profile's `packages` (names starting
with `pi-provider-`), passed with `-e` so the model provider resolves. The model
provider receives diffs and eligible hints. Only the matching judge receives
expected labels. Use data you can share with that provider.

Regenerate the Dagger bindings after changing the daggervals module, and commit
them with it. A stale `dagger.gen.go` hides new functions: `review-evals` was
unknown until the bindings were regenerated.

```bash
DAGGER_NO_NAG=1 dagger generate --go-sdk -y
```

```bash
dagger call daggervals review-evals \
  --auth="file://$HOME/.pi/agent/auth.json" --agent-env="file://$HOME/review-evals/agent.env" \
  --agent-profile=codex --cases="$HOME/review-evals/cases.json" --trials=3 --split=dev \
  --dataset-hash=<datasetHash from verify> \
  export --path="$HOME/review-evals/before.json"
```

For `--split=dev` the function copies only dev cases into the container, so
holdout diffs and labels never leave the host. Because the container cannot
see the full manifest, pass the `datasetHash` printed by `verify` so reports
from both arms still pin the whole curated set. `--split=holdout` takes no
`--dataset-hash` and copies the full manifest.

```bash
node scripts/review-evals/cli.mjs tune "$HOME/review-evals/before.json"
```

Check dev misses against their fixes. Freeze manually approved, generalized
Hippocampus lessons in `lessons.json`. Give the trigger, failure mode and
check. Omit raw evidence, answers, and details of future changes.

```json
[
  {"sourceId": "cache-1", "text": "When replacing a cache entry, check that its expiry is refreshed so a previous deadline cannot evict the replacement."}
]
```

The first three eligible texts in file order go to every lane except code-only
and to synthesis. Each source must be a buggy dev case whose fix appears in
the target's `priorFixes`. A case cannot teach itself. If no later cases
qualify, the lessons arm receives no hints.

Repeat the Dagger command with `--lessons="$HOME/review-evals/lessons.json"`
before `export` and change the export filename to `after.json`.

```bash
node scripts/review-evals/cli.mjs compare "$HOME/review-evals/before.json" "$HOME/review-evals/after.json"
```

`compare` requires equal `datasetHash`, `selectedHash` (the hash of the split's
cases), profile, trials and split. `lessonsHash` must be a valid digest on both
reports. A baseline without frozen lessons records the hash of an empty lesson
list; the lessons arm may then differ from it, but two lessons arms must match.
`compare` prints `failedLanes` and `rejectedMatches` for each report and fails if
any trial had every reviewer lane fail.

Each trial records `failedLanes`, the reviewer lanes whose output had an
unanchored or malformed finding. Such a lane contributes no candidates, but the
run continues. The report totals these as `failedLanes`; check that count before
reading recall. Synthesis and non-JSON output still abort the run. A
judge match counts only when its finding is in the labelled file and within
ten lines of the expected line. Other proposed matches are dropped and counted
as `rejectedMatches`.

Read the selected split's deltas as after minus before. Recall is the fraction
of known defects matched at P0 or P1 in a strict majority of trials (two of
three). Trial numbers start at 1. Noise averages findings per clean review,
with important noise limited to P0 and P1. A clean case can still contain a
real issue. Audit dev findings and judge matches before interpreting changes.
A null metric has no applicable cases.

Once lessons are fixed, repeat both arms with `--split=holdout` and fresh
output paths. Compare aggregate scores only. Keep holdout examples out of
tuning. Reports omit individual holdout runs, but the manifest contains
the answers. Small differences may reflect sampling variation.
