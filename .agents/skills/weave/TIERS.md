# Tiers

Dispatch each role at its tier, capped at the session's own model: when the session runs below a tier's model, use the session's.

| Tier | Roles | Claude Code (model · effort) |
|---|---|---|
| judgment, where mistakes pass unseen | reconciler mapping a scope; `Plan compliance` reviewer | `fable` · `high` |
| build, where tests and review catch mistakes | planner; worker, parallel worker, integration worker; reconciler classifying discrepancies or checking a result; verifier | `opus` · `high` |
| mechanical, following written rules | `Standards` reviewer; committer | `sonnet` · `medium` |

On another runtime, map the tiers to its strongest model, its main coding model, and its cheapest model that follows instructions reliably.
