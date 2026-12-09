# Parallel chunks

## Orchestrator

Run independent chunks as a parallel batch only when all hold; otherwise run them sequentially in the current checkout without stashing pre-existing changes:

- isolated worktrees are available;
- the tree is clean and the round's fixed point is a commit, not the empty tree;
- the chunks own disjoint paths and none depends on another;
- each chunk can be assigned its own instances of the resources its verification needs, such as a port, database, or cache.

Create each worktree outside the repository (for example under `mktemp -d`) on its own branch from the round's fixed point, or let the harness isolate the worker. Give each parallel worker this file's path for its [Parallel worker](#parallel-worker) section, the round's fixed point, its assigned resources, and, when known, its worktree's absolute path and branch.

After the batch's non-paused chunks return—and again once any paused chunk later completes—dispatch an integration worker with this file's path for its [Integration worker](#integration-worker) section, only the completed parallel workers' reports, and any integration acceptance reachable at that batch (deferring final integration acceptance if downstream chunks remain). Deliver every update to the integration worker too.

When uncommitted changes from this round are all that keeps the tree from being clean, run step 5 (review and commit) first, then start the batch.

## Parallel worker

Follow [WORKER.md](WORKER.md) with these changes.

Before editing, confirm you are in your worktree (assigned or harness-isolated) and that `git rev-parse HEAD` equals the round's fixed point, and bootstrap the worktree (for example, a frozen-lockfile install) without changing tracked files; stop and report if any of these fails. Run every check on your assigned resources.

Once green, instead of leaving changes uncommitted, stage only your owned paths and create a single temporary WIP commit on the worktree branch (`--no-verify` allowed; amend if reworking in the worktree) so integration transfers them cleanly. Name the worktree's path and branch (or commit SHA) and your assigned resources in your report.

## Integration worker

Follow [WORKER.md](WORKER.md), free to edit any path the integrated chunks own:

- apply each completed worktree's WIP commit into the current checkout uncommitted (`git cherry-pick --no-commit <branch-or-sha>`), resolving and staging any conflict within the brief;
- verify the combined result green, including any integration acceptance you were given;
- then force-remove the integrated worktrees, their WIP branches, and their resource instances, keeping those of paused chunks.
