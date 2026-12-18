# Replay historical code reviews

From the Pepi root, use `/eval-builder` in Pi or the commands below with
Node.js 24, Git and Dagger. This measures whether frozen lessons help a
diff-only reviewer. Production `/pr-review` also examines repository context
and uses a different orchestration. Replay neither tests Hippocampus retrieval
nor publishes comments.

## Start here (the short version)

Question answered: *if I teach the reviewer one lesson from an old bug, does it
catch more bugs later?* Everything below is one loop:

```text
 old bug fixes in git            you check them by hand
        |                               |
        v                               v
  discover  ------>  case.json  ---->  add  ---->  cases.json (frozen diffs)
                                                       |
                       +-------------------------------+
                       v
        run 1: no lessons  --> before.json --> tune --> misses
                                                          |
                         you write a lesson from a miss   |
                                                          v
        run 2: with lessons.json --> after.json --> compare (after minus before)
```

1. **Pick a repo** with a full Git clone and many small bug-fix commits.
2. **Mine and check cases.** `discover` only suggests leads. A case is good only
   if the diff itself introduces the bug. Moved or refactored old code is not a
   case. Add 2 or more clean changes too, to measure noise.
3. **Run the baseline** (`--split=dev`, no lessons). Each case and trial costs
   5 to 6 Pi calls, plus a judge call when the reviewer found anything.
4. **Read the misses** with `tune`. Check each one against its fix.
5. **Write a lesson** only from a confirmed miss. A lesson needs a trigger, a
   failure mode and a check. A case never receives its own lesson, so only
   later cases can benefit.
6. **Rerun with `--lessons`**, then `compare`. Compare only runs that used the
   same cases, profile and trials.
7. **Repeat on `--split=holdout`** once the lessons are frozen. Never tune on it.

Things that bite:

- Recall counts only P0 and P1 findings. A bug the reviewer reports as P2 is a
  miss, so the lesson may need to be about severity.
- With only a few cases one trial moves recall a lot. Treat small differences
  as noise.
- After changing `.dagger/modules/daggervals/review.go`, run
  `dagger generate --go-sdk -y` and commit the regenerated bindings, or the
  `review-evals` command will not exist.
- Profiles whose model comes from a provider package (for example `bedrock`
  with `litellm`) work; replay loads only that package. A profile name must be
  one of the directories under `profiles/`.
- An empty `agent.env` file is enough for the `bedrock` profile; credentials
  come from the auth file you pass.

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
Hippocampus lessons in `lessons.json`. Lessons live in Hippocampus as rows
whose text is `[review-lesson owner/repo] sourceId:<case id> <lesson>`. The
host-side `pull-lessons` command reads those rows, keeps only this project's
tagged rows, and writes the frozen snapshot with a sibling `lessons.json.sha256`:

```bash
node scripts/review-evals/cli.mjs pull-lessons "$HOME/src/project" "$HOME/review-evals/cases.json" "$HOME/review-evals/lessons.json"
node scripts/review-evals/cli.mjs pull-lessons "$HOME/src/project" "$HOME/review-evals/cases.json" "$HOME/review-evals/lessons.json" --approved <lessonsHash>
```

This is the only permitted read of live memory. Without `--approved` the command
prints the lesson texts and their `lessonsHash`, and writes nothing. Read them, then
rerun with `--approved <lessonsHash>` only after the user explicitly approves that
exact hash. The write recalls memory again and refuses, writing nothing, if the
re-recalled lessons hash differently from the approved one. It requires a
github.com origin and enabled Hippocampus settings. It refuses unknown or holdout
`sourceId`s, sources without a fix or labelled bugs, rows over 1000 characters,
rows auto-captured as `completed_activity`, conflicting texts for one source, and
recall where any scope returned 20 or more raw rows (skipped rows count). Identical
duplicates collapse. Both output paths must be absent; writes are exclusive. The
`.sha256` sidecar holds the same canonical hash as the `lessonsHash` in reports.
There is no `push-lesson`; add or promote memories by hand through the normal
Hippocampus workflow. Review the snapshot text before replay, because only the
`sourceId` is checked against the manifest. Omit raw evidence, answers, and
details of future changes.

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
`compare` prints `failedLanes`, `rejectedMatches` and `synthesisFailedTrials` for each
report and fails if any trial had every reviewer lane fail.

Each trial records `failedLanes`, the reviewer lanes whose output had an
unanchored or malformed finding. Such a lane contributes no candidates, but the
run continues. The report totals these as `failedLanes`; check that count before
reading recall. An unanchored synthesis finding is recorded as
`synthesisFailed` with no findings, so that trial is a miss and the judge is not
called; the report totals these as `synthesisFailedTrials`. A failed synthesis
records no findings, so on a clean control it lowers noise. Check that
`synthesisFailedTrials` is similar in both arms before reading noise as well as
recall. Non-JSON output still aborts the run. A judge match counts only when its
finding is in the labelled file and within ten lines of the expected line. Other proposed matches are dropped and counted
as `rejectedMatches`.

Read the selected split's deltas as after minus before. Recall is the fraction
of known defects matched at P0 or P1 in a strict majority of trials (two of
three). Trial numbers start at 1. Noise averages findings per clean review,
with important noise limited to P0 and P1. A clean case can still contain a
real issue. Audit dev findings and judge matches before interpreting changes.
A null metric has no applicable cases.

Once lessons are fixed, repeat both arms with `--split=holdout` and fresh
output paths. Holdout runs omit `--dataset-hash` because the container sees the
full manifest. Compare aggregate scores only. Keep holdout examples out of
tuning. Reports omit individual holdout runs, but the manifest contains
the answers. Small differences may reflect sampling variation.

Promote a lesson to a pinned Hippocampus memory only after holdout improves
without more noise. This is a human decision, and the repository performs no
automated promotion.
