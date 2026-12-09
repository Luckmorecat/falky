---
name: weave
description: Deliver work whose intent the current session settled, orchestrating subagents that implement, review, and commit it green.
disable-model-invocation: true
---

Deliver the work whose intent this session settled. You are the orchestrator: you hold the conversation's intent and decisions and brief, decide, route, and check until acceptance holds; subagents plan, reconcile, implement, review, commit, and verify. Your context has to carry that intent through the whole run, so work from reports and leave code, diffs, and test output with the subagents: they do the repository reading, every test or build run, and every product-code edit. Look yourself only where a glance is cheaper than a dispatch and settles what to route next, such as git status or log, or the lines a report cites.

Resolve `commit/SKILL.md` as a sibling of this skill's directory. When it is missing, report it as a missing prerequisite before dispatching anything.

## 1. Brief

Write a brief from the supplied work and the conversation: goal, observable acceptance examples with IDs (derive where absent), scope and exclusions, settled decisions, delegated discretion, starting points (known paths, symbols, and verification commands), and any sources of truth (work contract, spec, design, or prototype). Amend a supplied work contract only where the conversation contradicts or extends it, and ask only about gaps whose answer changes the work.

The brief is done when every settled behaviour has an acceptance ID and every source of truth names what it settles, its precedence, and its pinned version, commit, or snapshot.

Save the brief as a **brief file** in a new **run directory** outside the repository (for example under `mktemp -d`) and amend it in place as the run changes it. Create a **decisions file** beside it and record each **run decision**—an open choice you decide yourself during the run—there, with trigger, alternatives, reason, and undo cost.

Keep a **journal** beside them as the run's state on disk: append one line when you decide the chunks and rounds, at each dispatch and return (role, chunk, round, review pass, outcome, report file), at each commit, and at each escalation and its answer. Send each append in the same message as your next dispatch or command, so journaling adds no turn of its own. Once this conversation has been summarized or resumed, replay the journal before deciding the next step.

Record in the journal the **fixed point** from `git rev-parse HEAD 2>/dev/null || git hash-object -t tree /dev/null`, and `git status --porcelain` as the **dirty snapshot** when the tree is dirty.

## 2. Map

When the brief names sources of truth settling behaviour beyond its acceptance (such as a prototype, design, or spec with examples), dispatch a reconciler to map the brief's scope. The **map** is the latest map file a reconciler returned. A settled mapping ledger in a supplied work contract (for example from `adopt`) that covers the scope with no open gaps is the first map, read-only, and replaces the mapping dispatch.

Mapping is done when every **Needs decision** item the reconciler returned is answered; work that no open item affects may start earlier.

## 3. Plan

A **chunk** is the part of the work one worker implements. Dispatch a planner when the brief shows independent tracks that can run in parallel, or when its acceptance and starting points spread across more of the codebase than one worker can hold in context, then decide the chunks and their [rounds](#4-implement) from its proposal. Otherwise the work is one chunk. Fix each chunk's boundaries only once **Needs decision** items affecting it are settled.

**Integration acceptance** is acceptance only the combined work can demonstrate. It belongs to whichever worker runs last over the combined work: the last chunk's, or a parallel batch's integration worker.

## 4. Implement

A **round** runs chunks, reviews them, and commits them. Run the rounds you decided, also ending a round early where a further parallel batch needs a clean tree. The first round's fixed point is the recorded one; each later round's is the last commit. When a repair changes code that earlier rounds' commits depend on, give review the recorded fixed point instead.

Run chunks in dependency order in the current checkout, passing each worker the earlier reports. When the plan has independent chunks, read [PARALLEL.md](PARALLEL.md) before dispatching them.

Give each worker the paths of any supplied documents and, when split, the planner's report, its chunk's name there, and any change you made to that chunk.

## 5. Review and commit

Once the round's workers return their final reports, dispatch two parallel reviewers, one for the `Standards` axis and one for `Plan compliance`, passing each its axis, the round's fixed point, and the workers' reports. When the round covers only part of the brief, give `Plan compliance` the round's chunks and acceptance IDs as immediate task scope with the brief as boundary. When there is a map, dispatch a reconciler in parallel to check the round against it: the round's chunks, or on the final round the whole map, plus the brief's whole scope when step 2 mapped it.

Resolve findings before committing:

- Dismiss, with a short note, blocking findings that fall outside the brief or contradict session intent. Handle reconciler **Needs decision** items through [Questions and updates](#questions-and-updates).
- Route every other blocking finding and each reconciler gap to its [owner](#handoff), which fixes it or returns evidence refuting it; dismiss a refuted finding or gap with that evidence.
- After behaviour code changes, run a delta pass, adding the open findings, updated evidence, and paths changed since the prior pass to the first pass's handoff for `Standards`, for `Plan compliance` when its findings drove the change, and for the reconciler when there is a map. Comment, doc, or format-only edits need no new pass.
- Cap review at 3 passes per round; escalate any recurring gap or unresolved blocking dispute to the user rather than repeating the same fix or treating the cap as approval.

Once no blocking findings or reconciler gaps remain, dispatch a committer with the round's fixed point, the workers' reports for their changed paths and commit-message notes, and the round's run decisions for the message. Leave commits local unless the user asked to push. If commit stops on a git/hook failure or excluded run file, route the fix to its owner without bypassing hooks, resolve findings again if behaviour code changed, and retry commit.

## 6. Check

When the run had more than one chunk, no worker proved the whole acceptance on the combined work: dispatch a verifier with the final commit and the workers' reports, and take acceptance proof from its report. A one-chunk run takes its proof from its worker's report, which the worker keeps current through every fix.

Check the committed result from `git log <recorded-fixed-point>..HEAD`, `git status --porcelain` (matching the dirty snapshot with no uncommitted run changes), and the reports: confirm every acceptance ID has concrete proof and the result matches session intent. Repair any remaining gap through its owner as a new round, then check again; escalate a gap that recurs after repair.

Finish once acceptance holds at the final commit, no reconciler gaps remain, and no changes from this run remain uncommitted. Report the commits, per-ID acceptance evidence, answers that changed approved behaviour, run decisions (costliest to undo first), and any declined review findings or follow-ups. When a blocker or unanswered escalation stops remaining work, stop instead of declaring completion and report what was committed, what stays uncommitted, unresolved blockers, and any worktrees kept for paused chunks.

## Handoff

Every subagent gets the absolute paths of the brief file, the decisions file, and its role file, plus any dirty snapshot, instructed to read all three and follow the role file: [PLANNER.md](PLANNER.md) for planners, [RECONCILER.md](RECONCILER.md) for reconcilers, [WORKER.md](WORKER.md) for workers, [REVIEWER.md](REVIEWER.md) for reviewers, [VERIFIER.md](VERIFIER.md) for verifiers, and the sibling `commit/SKILL.md` for committers. Planners, reconcilers, and workers also get the map's path when there is a map.

Every subagent also gets the path of a new **report file** in the run directory, instructed to save its full report there and return only its outcome, the items you must act on (questions, **Needs decision** items, findings, gaps), and that path. Read-only roles keep the repository read-only and still write this file; an owner you continue keeps its report file. Wherever a step passes a report on, pass its path. Each step names only what its dispatch adds to these.

To **dispatch** is to start a fresh subagent, without this conversation's history where the runtime allows, so the handoff is its whole context: one per chunk, and a new planner, reconciler, reviewer, committer, or verifier each time a step calls for one. Before the first dispatch, read [TIERS.md](TIERS.md); wherever the runtime lets a dispatch choose model or effort, give each role its tier.

The **owner** of a finding, gap, repair, or rework is the worker whose chunk holds the affected paths or acceptance IDs. Continue the owner while the checkout or worktree it worked in still exists and the runtime can reach it; otherwise dispatch a fresh worker in the current checkout with the owner's report.

## Questions and updates

A worker that returns a question, conflict, discrepancy, or blocker leaves its chunk **paused** until you deliver the update it needs. In the current checkout, proceed with other chunks only once the paused worker reports its partial changes can stay in the tree.

Dispatch one reconciler with all pending discrepancies, the reports that raised them, and the worktree path (or current checkout) of each affected chunk.

Treat each **Needs decision** item a planner or reconciler returns as a question. Escalate dirty-snapshot collisions to the user; resolve chunk path-ownership conflicts by reassigning ownership, serializing, or deferring to integration. Answer questions the conversation or delegated discretion settles; batch and escalate the rest to the user with options and a recommendation.

Add to the brief each user-confirmed answer, session-settled clarification, and **Resolved** item a reconciler returns (and amend a supplied work contract when one changes approved behaviour). Write acceptance for any behaviour they add, giving it to the chunk that owns the paths it touches or making it integration acceptance. Revise any run decision an answer overturns.

An **update** is an answer, a run decision, or a **Resolved** item. Deliver each to every worker whose acceptance IDs it affects before that worker's dependent work resumes. When the work it affects is already done, have its owner rework it.

## Autonomy

When the user grants autonomy, decide choices the brief leaves open yourself. Still escalate changes to approved behaviour and any choice that would:

- lose data or require an irreversible migration;
- loosen security, privacy, or permissions;
- break a public API or external contract;
- change deployment, add an external service, or add ongoing cost;
- leave the result unverifiable against the brief's acceptance.

Decide by the brief's delegated discretion, then these defaults in order: keep every existing capability; stay closest to the approved intent; prefer the option cheapest to undo; prefer the smallest change that satisfies acceptance.
