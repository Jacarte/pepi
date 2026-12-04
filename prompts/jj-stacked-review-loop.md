---
description: Watch stacked PRs (jj bookmarks) for new bot or human reviews, fix, push, reply and resolve in a loop
argument-hint: "<PR numbers or bookmark names> [reviewer login]"
---

Run a review loop over these stacked PRs: $@

The PRs are jj bookmarks stacked on each other (PR N+1 is based on PR N). Fix review findings, push, reply and resolve. Stop when I say so.

## 0. Plan first

Tell me the plan in a few lines and wait for "go" before touching anything. Name the reviewer login to watch (default: ask), the bookmark per PR, and the order of the stack (base first).

## 1. Set up (once)

- Do the work in a separate jj workspace so other sessions on the checkout do not collide: `jj workspace add /tmp/<name> -r <top bookmark>`. Check `agents.peers` and tell any peer working on the same PR not to push these bookmarks.
- Map each bookmark to its PR: `gh pr view <n> --json baseRefName,headRefName`. Confirm the stack order with `jj log -r 'main..<top>'`.
- Take a baseline of review and comment IDs from the reviewer, so only newer ones count.

## 2. Watch

Run a background `fabric_exec` that polls `gh api repos/<o>/<r>/pulls/<n>/reviews` and `.../comments` every 5 minutes, filters by reviewer login, and returns the new IDs. One program is capped at about 15 minutes (`executor.maxTimeoutMs`), so use `timeoutMs` under 900000 with 2 polls per run, and start a new one each time it ends. Seed the baseline inside the program (not an empty set), or the first result lists everything. The result wakes you; do not poll in the foreground.

## 3. Triage each new finding

- Fix the clear ones. Read the code first; do not assume.
- Ask me about anything that is a design, security, or production-behavior decision. Do not guess. Leave those threads open and say so in the reply.
- A finding that contradicts an earlier decision or an existing test: ask me before changing it.
- Prefer the smallest fix that removes the failure mode. Add or adjust a test for each fix.

## 4. Fix, restack, push

Put each fix in a new commit on the bookmark of the PR it belongs to, then restack the PRs above it.

```bash
jj commit -m "<ticket> fix(<area>): <what>"          # or jj split <paths> to separate PR scopes
X=$(jj log -r @- --no-graph -T 'change_id.short(8)')
jj rebase -r $X -d <base bookmark>                    # move only X onto its PR
jj bookmark set <base bookmark> -r $X
jj rebase -s <first commit of the next PR> -d $X      # restack everything above it
jj bookmark set <next bookmark> -r <its tip>
jj log -r 'main..<top bookmark>'                      # check the chain is linear
```

Watch out for these:

- `jj rebase -s <bookmark>` moves only the commits at and above that revision. If the next PR has several commits, rebase from its first commit, not from its tip, or you will detach the lower ones.
- If `jj commit` runs while the working copy is the tip of a PR, it rewrites that commit instead of adding a new one. Run `jj new <bookmark>` first when you want a separate commit.
- After a rebase, check for `(conflict)` in `jj log` and resolve before pushing.
- Run formatting, vet, and the targeted tests per fix. Run the full checks before the final push. Do not push with a failing check.
- Push only the bookmarks you changed: `jj git push -b <base> -b <next>`. Never push other bookmarks. Pushing needs my approval unless I already said so for this loop.

## 5. Reply and resolve

For each handled finding, reply on its thread with the commit short SHA and one line on the fix, then resolve it. For findings I decided not to fix, reply with the decision and resolve.

```bash
gh api repos/<o>/<r>/pulls/<n>/comments/<comment_id>/replies -F body=@/tmp/reply.txt
gh api graphql -f query='query{repository(owner:"<o>",name:"<r>"){pullRequest(number:<n>){reviewThreads(first:100){nodes{id isResolved comments(first:1){nodes{databaseId}}}}}}}'
gh api graphql -f query='mutation($t:ID!){resolveReviewThread(input:{threadId:$t}){thread{isResolved}}}' -f t=<thread id>
```

Write the reply body to a file (`pi.write`) instead of inlining it in the shell, so quotes and newlines survive.

## 6. Loop

Restart the watcher. Keep a short list of open questions for me, and repeat my open questions only when a new finding touches them. End each round with a few lines: what was fixed and pushed (SHAs), what is waiting on me, and the test result.
