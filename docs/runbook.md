# Runbook

How to run the Falky stack on one host: deploying it, checking its health,
the operator commands, snapshots and restoring them, logs, and what else to
keep safe.

The stack is `deploy/compose.yaml` (Compose project `falky`). Caddy serves
HTTPS and proxies the API and guarded RTC signalling to Falky, LiveKit carries voice and
screen share, and the server (service `falky`) keeps the rooms, chat and
visitors. Run every `docker compose` command below in `deploy/`, where Compose
finds `compose.yaml` and `.env` without flags.

The server image has no shell and no `sqlite3`. Everything goes through
`/falky` in the server's container, `docker compose cp`, or a throwaway
container with a volume mounted.

## Deploy

1. Point the domain's DNS at the host. Open TCP 80 and 443, UDP 443 (HTTP/3),
   TCP 7881 and UDP 7882 (voice and screen-share media) to the host. Nothing
   else needs to be reachable.
2. Write `deploy/.env` from the template, and keep it readable by you only:

   ```sh
   cp .env.example .env
   chmod 600 .env
   ```

   Fill in:
   - `FALKY_DOMAIN`, the domain visitors use. Caddy gets its certificate.
   - `LIVEKIT_NODE_IP`, the host's public address, where clients send media.
   - The LiveKit key pair that LiveKit and the server share. The secret must
     be at least 32 characters, letters and digits only:

     ```sh
     echo "FALKY_LIVEKIT_API_KEY=falky$(openssl rand -hex 6)"
     echo "FALKY_LIVEKIT_API_SECRET=$(openssl rand -hex 32)"
     ```

3. Build and start the stack, waiting until every service is up and the
   server is ready:

   ```sh
   docker compose up -d --build --wait
   ```

   On its first start the server creates the database and the access link.

4. Print the access link and hand it to the people who should get in. Create
   the rooms:

   ```sh
   docker compose exec falky /falky link show
   docker compose exec falky /falky room create "Living room"
   ```

To upgrade, take a snapshot first (see *Snapshots*). Then update the checkout
and run `docker compose up -d --build --wait` again. The server applies new
database migrations when it starts. An older `falky` cannot restore a
snapshot taken after an upgrade that added migrations.

## VPS environment releases

Production and development run independently behind a shared HTTPS edge. Staging
uses the same package after its separately authorized first installation:

| Environment | Domain | Directory / project | Media ports |
| --- | --- | --- | --- |
| Production | `falky.lunari.win` | `/srv/falky` / `falky` | TCP 7881, UDP 7882 |
| Development | `dev.falky.lunari.win` | `/srv/falky-dev` / `falky-dev` | TCP 7891, UDP 7892 |
| Staging | `staging.falky.lunari.win` | `/srv/falky-staging` / `falky-staging` | TCP 7901, UDP 7902 |

Preserve existing settings, credentials and data. Each project has its own
`<project>_falky_data` volume for the database and `/data/attachments`, and its own
`<project>_falky_snapshots` volume. Staging therefore uses
`falky-staging_falky_data` and `falky-staging_falky_snapshots`; it starts empty
with fresh LiveKit credentials, without copying another instance's database.
Never rename a project to change its domain. The external networks are
`falky_default`, `falky-dev_default` and `falky-staging_default` (override with
`FALKY_NETWORK` only when coordinating host routing). The app publishes only
LiveKit media ports. The edge reaches `<project>-api:8080`, `<project>-voice:7880`
and `<project>-web:80` directly, keeping one trusted proxy hop.

The production package assigns both `-api` and the **unique** `-voice` alias to
Falky. `FALKY_SIGNALLING_ADDR=:7880` enables its private RTC-only listener;
the default is empty (disabled), useful on a bare development host where
LiveKit already binds loopback 7880. Falky's upstream remains the independent
service name `http://livekit:7880`, never the `-voice` alias. Local Caddy routes
`/rtc` and `/rtc/*` through Falky8080. Public URLs, services, networks, volumes
and published media ports remain the same. Keep raw LiveKit signalling/API
private: exposing it to clients bypasses admission.

The first separately authorized rollout of this package must remove the old
LiveKit `-voice` alias as it gives it to Falky. Do not allow old and new alias
owners to coexist; drain/block RTC through that transition. This Compose change
requires a one-time LiveKit container recreation and interrupts voice. Subsequent
unchanged LiveKit packages retain the normal no-recreation behavior. These are
future rollout instructions, not evidence that any instance has been deployed.
Ordinary release health checks database, direct LiveKit API and public web/API;
it alone does not prove RTC guard routing. The package's configuration/listener
tests separately cover unique aliases for all three projects, unchanged edge targets,
startup failures and management-path refusal.

[Private netcup-infra](https://github.com/Luckmorecat/netcup-infra) owns the edge,
networks, host setup and backup timers. Falky owns its runtime package and app
operations. For a new staging instance follow its current
[staging first-install procedure](https://github.com/Luckmorecat/netcup-infra/blob/main/README.md#staging-first-install).
It covers exact artifact/source verification, operator bootstrap, health/RTC and
restricted-key checks before enabling automatic staging deploys. `MIGRATION.md`
records historical adoption of existing data; it is not the staging install procedure.
The local tests prove configuration behavior; they do not prove live activation.
Changing a timer or another hosted site needs no Falky release or release-state edit.

`Deploy VPS` validates backend, frontend and deployment inputs. The stable
aggregate `Check` succeeds only when all three jobs pass. PR checks also validate
every incoming non-merge commit, including bot commits, with read-only permissions;
fork code never runs through `pull_request_target`. `make check` runs the two
application suites locally; `make check-deploy` adds deployment/release-policy
checks and actionlint (Python, Compose CLI, Node 24 and npm required).

Master pushes target development; `staging` pushes target staging once the
repository variable `STAGING_DEPLOY_ENABLED` equals `true` (GitHub compares
strings case insensitively, so `True` and `TRUE` also enable it); `v*` tag pushes
target production. Leave this staging gate unset during branch creation and
first install. Checks on staging pushes and PRs targeting staging, plus manual
artifact preparation, remain available while the gate is closed. Any changed
runtime/application/unknown input builds **both** images. Docs-only development
and staging revisions compare the complete tracked release inputs against the last successful
release, so failed or coalesced runs cannot hide a change. Known documentation
and root release metadata alone do not rebuild development or staging. Every new
version tag builds both images. Frontend statistics are enabled only on master.
Both the server (`ghcr.io/luckmorecat/falky`) and web
(`ghcr.io/luckmorecat/falky-web`) images use the full source commit SHA as the
development/staging image tag and the Git version tag (for example, `v1.2.3`)
as the production image tag. For Docker compatibility, `+` in version tags becomes `_`
(for example, `v1.2.3+build.1` becomes `v1.2.3_build.1`), and image tags are
limited to the first 128 characters. Images are built for `linux/amd64`; CI pins
deployments to their actual digests. Both GHCR packages must support anonymous
pulls.

Backend validation may be reused on PR/master runs only from an ancestor's
successful master check with unchanged backend/shared inputs. Changes confined to
`web/`, documentation (`docs/`, `.agents/`, `.claude/`, `GLOSSARY.md`) or root
release metadata or the five existing `deploy/*_test.py` suites allow reuse.
API/server/runtime deployment code/tooling/workflows/release policy and
unknown paths force validation. Missing history/API results or no candidate among
the latest 30 successful master runs also force it. Reuse includes that check's
vulnerability scan.

Deployment validation uses the same successful-master ancestor rule, comparing
complete trees. Changes confined to `server/`, `web/`, `api/`, documentation
(including root `README.md`) or root release metadata allow reuse because these
suites use fixture applications and Git trees. Deployment/release code and tests,
shared tooling, workflows, and unknown paths force fresh validation. Incoming PR
commits and the current PR body are always validated, even when deployment
validation is reused. Reuse skips component test steps, not the required jobs;
the aggregate `Check` still requires every job to succeed. Tags and prepare
dispatches run fresh backend and deployment checks; frontend checks always run.

Pull requests restore Go caches only from their own ref and master, and GitHub
evicts a cache unread for seven days, so the daily **Warm Go caches** workflow
reads or rebuilds master's copies. A newer run for a pull request cancels the one
before it.

Each environment serializes checks/build/install without cancelling an active
run. The source must descend from the durable highest successful CI revision,
even after manual recovery of an older release. Eligibility does not fingerprint
host configuration, container IDs or old web health. On the host, a single
instance lock verifies the current baseline, package, images and backup, installs
the package, applies the **full** Compose stack and verifies database, LiveKit,
public API, HTML and assets before recording success. Failed pulls cannot activate
the package. An existing database requires a verified backend snapshot even if
its old containers were removed. Health failure leaves the attempted runtime;
there is no automatic database rollback. LiveKit configuration uses a stable
mount and content label: changed bytes recreate it, an unchanged package move
does not.

The installable package contains `bootstrap.py`, `release.py`, `manage.sh`,
`compose.sh`, `ci-deploy.sh`, `prune-backups.py`, `compose.production.yaml`,
`livekit.yaml` and an inventory. Static serving policy is baked into the web image.
It excludes secrets, source builds, local HTTPS, host edge/timers and CI tools.
Settings stay in the instance's mode-0600 `.env`. The `active` symlink selects an
immutable runtime; `.deploy/` retains package archives, runtime directories,
durable successful/attempted history and the stable LiveKit configuration.
Do not edit installed runtime files or delete `.deploy/` to unblock CI.

Actions uploads `runtime.tar` and `manifest.json` before activation, named
`falky-runtime-ENVIRONMENT-FULL_SHA-RUN_ID-RUN_ATTEMPT`, retained for 90 days.
Host caches/backups preserve exact artifacts independently. `workflow_dispatch`
prepares these artifacts with all checks and both builds but **never contacts or
changes the VPS**. Use actual `master` for development, `staging` for staging,
and an existing `v*` tag containing the new workflow for production; feature refs
cannot masquerade as these sources. Concrete staging download, verification,
baseline/request and bootstrap commands are in the current host first-install
procedure linked above. A fresh instance has no `manage.sh` or `ci-deploy.sh`;
its restricted CI key cannot perform the first install. Use operator SSH with
an independently verified bootstrap and archive instead. Do not pre-create its
database volume: the fresh-install guard refuses a retained database without a
snapshot path. The shared edge must already be running for public health checks.

### Pending attempts

Use the selected instance's stable commands as `deployer`:

```sh
cd /srv/falky-dev                    # production: /srv/falky
./manage.sh release > /tmp/falky-state.json
./manage.sh status
./compose.sh logs --since 10m falky livekit caddy
```

`release` reads durable state without probing old public health. A pending attempt
records the exact request, original backup and stage. Rerun the whole original
CI run to retry that source: CI reuses the cached immutable package/images and
skips publishing. A different source refuses before builds. Do not rebuild a
pending target or remove its journal. For a local retry using its recorded request:

```sh
request=$(python3 - /tmp/falky-state.json <<'PY'
import base64, json, sys
state = json.load(open(sys.argv[1]))
assert state['pending'], 'No pending attempt'
raw = json.dumps(state['pending']['request'], sort_keys=True, separators=(',', ':')).encode()
print(base64.urlsafe_b64encode(raw).decode())
PY
)
./manage.sh retry-release "$request"
```

A pending operator restore must be resumed as recovery, not relabeled a CI retry.
To deliberately abandon an attempt before selecting another target or restore,
inspect its request/backup and acknowledge its exact request hash:

```sh
pending_sha=$(python3 - /tmp/falky-state.json <<'PY'
import hashlib, json, sys
request = json.load(open(sys.argv[1]))['pending']['request']
print(hashlib.sha256(json.dumps(request, sort_keys=True, separators=(',', ':')).encode()).hexdigest())
PY
)
./manage.sh resolve-pending "$pending_sha"
```

Resolution performs no rollback and keeps history/ancestry. Take a fresh snapshot
for subsequent planning. A newer CI release can repair broken installed files or
old web/signalling health if the backend snapshot path is still usable.

### Release PRs and version policy

Merge ordinary PRs into `master` with merge commits, preserving their individual
semantic commits. Their normal development checks/build/deployment still run.
Release Please accumulates the releasable commits into one PR, proposing the
root `version.txt`, `.release-please-manifest.json` and `CHANGELOG.md`. Server
and web share that application version; `web/package.json` is not an independent
release version. Release PRs are refreshed from master even when a later push
only changes documentation. All accumulated source ships with the release,
including changes omitted from its notes. There is no frozen candidate branch.

Review the version and notes, wait for the required `Check`, then merge the
release PR. There is no auto-merge. Release Please publishes `vX.Y.Z` and a
GitHub Release at the **merged release PR commit**, even if master has advanced.
Publication does not wait for that push's development deployment. The App's tag
push starts `Deploy VPS`, which runs all production checks and builds both images
from the tagged commit before deploying. Publication and successful deployment
are separate outcomes; a published GitHub Release is not proof the VPS is healthy.

Use `type(scope): description` or `type: description` on individual commits.
Types are lowercase; supported types are `feat`, `fix`, `perf`, `docs`, `ci`,
`chore`, `build`, `refactor`, `style`, `test`, and `revert`. Optional scopes use
letters, numbers, `.`, `_`, `/`, or `-`, starting with a letter or number (for
example `server`, `web`, `deploy`, `deps`, `server/http`, or `UP-123`). The PR
title alone does not determine the release. Actual merge commits are exempt
from linting; ordinary commits whose subjects happen to say "Merge" are not.
Only commits with zero or one Git parent contribute version changes and notes.
The policy reads parents by exact SHA through GitHub, caching each candidate's
lookup. This prevents semantic PR titles embedded in merge bodies from adding
duplicate notes or inflating versions, even when master advances after checkout.
Merge identities remain available for Release Please's release discovery. Failed
or invalid parent lookups stop the proposal; retry after fixing the API failure.

| Changes since the last release | Next version from 1.2.3 |
| --- | --- |
| `fix(server): ...`, `fix(deploy): ...`, `perf(web): ...` | 1.2.4 |
| Runtime dependency update: `fix(deps): update LiveKit` | 1.2.4 |
| `feat(voice): ...` | 1.3.0 |
| `fix(api)!: ...` or a `BREAKING CHANGE: ...` body/footer | 2.0.0 |
| `docs: ...`, `ci: ...`, any `ci`/`docs` scope (case-insensitive), including `perf(ci): ...` | No release |
| Other maintenance such as `chore(deps): update test tooling`, without a breaking change | No release |

The largest applicable bump wins. CI/docs maintenance is excluded before both
version calculation and notes, including in mixed releases. Use `fix(deploy)`
for operational corrections that should independently release. Runtime dependency
fixes must use **`fix(deps)`**; `deps:` is not a supported type and
`chore(deps)` intentionally does not release. `!` and `BREAKING CHANGE:` use
the same upstream parser in validation and release generation. `Release-As:`
commit directives and PR-body `BEGIN_COMMIT_OVERRIDE` sections are rejected:
they bypass the automatic version policy or the validated individual commits.
PR body edits rerun checks for this reason.
Release generation also checks associated PR bodies before parsing unreleased
commits, since bodies can be edited after merge. An override then stops the
proposal with the PR number and commit SHA. Remove the override from that PR's
body and rerun Release Please; the original Git messages determine the release.

The first release is exactly **v1.0.0**. The initial empty manifest means no
previous release; `version.txt` starts at `0.0.0` only as an unreleased placeholder.
Do not seed a previous version, add a bootstrap SHA, or create a baseline tag.
The initial notes collect releasable history from the beginning, including
individual commits preserved by merge commits. The configured history search
limit is raised far beyond Release Please's default 500 commits. Later releases
start at the previous release commit and use the normal bump rules. `initial-version`
is only a bootstrap default; it does not pin every release to 1.0.0.

### Activating release automation

These are required setup steps, **not a claim that the live repository is already
configured**. This change does not create an App, install secrets, modify branch
rules, publish a release, or change VPS files.

1. Register a GitHub App and install it for **only `Luckmorecat/falky`**. Webhooks
   are unnecessary. Grant repository **Contents: read/write**, **Pull requests:
   read/write**, and **Workflows: read/write**; Metadata read is implicit. PR
   permission covers the labels and comments used by Release Please, so separate
   Issues write permission is unnecessary. Workflows write is needed when an
   exact release commit has older workflow files than later master; GitHub's
   [release API permission rules](https://docs.github.com/en/rest/releases/releases#create-a-release)
   require it in that case. No organization, administration, Actions, or package
   permission is needed by this App.
2. Set repository variable `RELEASE_APP_CLIENT_ID` to the App's client ID and
   repository secret `RELEASE_APP_PRIVATE_KEY` to its generated PEM private key.
   Keep the key out of commits and logs. The workflow requests only this
   repository and those three permissions; the token action revokes its
   short-lived token after the job. There is no PAT or `GITHUB_TOKEN` fallback.
   [App-authenticated events](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow)
   let release PR checks run automatically and let the tag push trigger deployment.
3. Protect `master`: require PRs, require the existing aggregate **`Check`**, and
   require branches to be up to date before merge. Keep merge commits enabled;
   don't require squash-only merges. The release bot must pass the same checks
   and has no auto-merge or branch-protection bypass. Protect version tags against
   movement/deletion while allowing this App to create them. Confirm repository
   Actions policy allows the pinned actions in the workflows.
4. Retain the environment restrictions and secrets below.
   Follow the [current host setup](https://github.com/Luckmorecat/netcup-infra/blob/main/README.md)
   and its staging first-install procedure; release automation does not install
   host files. Existing-data migration remains a historical procedure.
   Release metadata alone does not rebuild development; a new tag builds both images.
5. Merge the automation change. Once the App is configured, a master push or
   manual **Release Please → Run workflow → master** reconciles release state.
   Verify the first PR proposes 1.0.0 with the historical notes, and that its
   `Check` runs under the App. Merging that release PR is the production
   authorization; do not merge it merely to test setup.

Release Please's pinned npm library, parser and small CI/docs policy adapter live
in `release/`; the lockfile is installed with `npm ci --ignore-scripts`. The
official library owns PR/tag/label/retry state. `make check-deploy` tests its real
manifest, version and changelog behavior against a substituted GitHub boundary,
including full initial history, rolling updates and retry after publication
failure. The historical regression test needs full Git history (CI fetches it).
Hosted App permissions, bot-triggered checks and tag-triggered deployment
must still be verified after activation; local tests cannot prove live settings.

### Publication and deployment failures

Release publication is serialized separately from development and production
deployment. Runs are never cancelled while active; pending runs may coalesce.
Release Please only responds to master pushes or a manual retry on master, so
its PR-branch pushes and version tags cannot recursively start itself. The next
run discovers current master and pending merged release PRs.

If PR creation/publication fails, fix the reported cause and rerun **Release
Please** (or dispatch it on master). Keep its `autorelease: pending` and
`autorelease: tagged` labels intact. It discovers the merged PR and its exact
commit again. A partial publication may reconcile labels on one retry and need
another retry to resume proposals; never delete or move a published version.

If production checks, image builds or deployment fail, the tag and GitHub Release
remain published. Once the cause is resolved, rerun the **whole original tag's
Deploy VPS workflow**, not just a failed deployment job with old outputs. Existing
ancestry and baseline checks reject a stale retry after a newer deployment.
A matching pending attempt retries its exact cached package and images. A different
source or operator recovery requires explicit [pending resolution](#pending-attempts).
No automatic rollback is added. All three environments retain separate
concurrency, and pending production runs may coalesce: publishing a version does not guarantee every intermediate version
will reach the VPS.

Do not move or reuse a release tag. The tagged commit must contain these
workflows; a tag on an older commit uses that older commit's workflow files.

### GitHub environments and SSH

Configure three GitHub environments with **selected branches and tags**:

| Environment | Allowed ref | Secret | Variables |
| --- | --- | --- | --- |
| `development` | Branch `master` only | `VPS_SSH_KEY` | `APP_URL`, `VPS_HOST`, `VPS_KNOWN_HOSTS` |
| `staging` | Branch `staging` only (no tag rule) | `VPS_SSH_KEY` | `APP_URL`, `VPS_HOST`, `VPS_KNOWN_HOSTS` |
| `production` | Tags `v*` only (remove branch `master`) | `VPS_SSH_KEY` | `APP_URL`, `VPS_HOST`, `VPS_KNOWN_HOSTS` |

Set `APP_URL=https://dev.falky.lunari.win` in `development`,
`APP_URL=https://staging.falky.lunari.win` in `staging` and
`APP_URL=https://falky.lunari.win` in `production`. The workflow uses this
environment variable for GitHub's deployment link. It is separate from the SSH
host and does not configure VPS routing, certificates or application origins.

Use a different dedicated SSH key for each environment. All three use
`VPS_HOST=falky.lunari.win` and the verified host key in `VPS_KNOWN_HOSTS`.
Bind each public key in `/home/deployer/.ssh/authorized_keys` to its own path:

```text
restrict,command="/srv/falky/ci-deploy.sh" ssh-ed25519 <production-public-key> falky-github-actions-production
restrict,command="/srv/falky-dev/ci-deploy.sh" ssh-ed25519 <development-public-key> falky-github-actions-development
restrict,command="/srv/falky-staging/ci-deploy.sh" ssh-ed25519 <staging-public-key> falky-github-actions-staging
```

Verify the host fingerprint through a trusted administrative channel before
writing `VPS_KNOWN_HOSTS`; an unverified `ssh-keyscan` alone is insufficient.
Keep the staging private key only in its environment's `VPS_SSH_KEY` secret and
the operator's private key store. After first-install status, public API/web,
RTC/browser media pass, verify a `release` baseline read through this forced key,
then set the **repository** variable `STAGING_DEPLOY_ENABLED=true`. The gate is
not a secret or an environment variable. GitHub compares its value to `true` case
insensitively; leave it unset or set it to `false` to keep automatic staging
deploys closed. This does not change development or production activation.

The wrapper accepts only `status`, `release` (a non-secret baseline snapshot),
`deploy-release <encoded request>` with the bounded runtime archive on stdin,
or `retry-release <encoded request>` without an archive.
It cannot select another instance, deploy a moving tag, or execute arbitrary
shell commands. Old CI commands such as `deploy frontend` and unguarded digest
pairs are rejected. The snapshot reads durable release history and does not require old public health.
Application secrets stay in each instance's private `.env`.

## VPS TURN rollout

Once the edge and coturn are ready, enable TURN on one instance at a time. Start
with staging, or dev if staging is inactive. Use the same root-managed coturn
key file for each instance on the VPS. Keep it at mode `0600` and back it up
with the host's other secrets. LiveKit reads the key from a read-only mount and
issues short-lived HMAC credentials.

In that instance's `.env`, set `FALKY_TURN_HOST=turn.falky.lunari.win` and
`FALKY_TURN_SECRET_FILE=/etc/netcup-turn/secret`. From the instance directory, run:

```sh
./compose.sh up --detach --no-deps --no-build --wait livekit
./manage.sh status
```

LiveKit restarts, so active voice calls may be interrupted. Verify a forced
TURN/TLS call, a TURN/UDP call and a normal direct call before enabling the
remaining instances, with production last. To disable TURN, remove both
settings and apply the same command. If the secret is replaced in place on
the host, use `--force-recreate` in the `up` command so LiveKit loads it again.

## VPS operations and recovery

Run these as `deployer` from `/srv/falky-dev`, `/srv/falky-staging` or `/srv/falky`.
Use `./compose.sh` for all app Compose operations: it selects the installed package/settings and
protects mutations with the same lock as deployment and backup.

```sh
./manage.sh status
./compose.sh logs --since 10m falky livekit caddy
./compose.sh exec falky /falky health ready
./compose.sh exec falky /falky link show
./compose.sh exec falky /falky room create "Living room"
./compose.sh exec falky /falky room rename ROOM_ID "New name"
./manage.sh backup
```

Room names are unique ignoring case and surrounding spaces. `link show` and
`link rotate` reveal the access link; keep output private. Health `live` means
that the process answers; `ready` fails if the database is unusable. LiveKit may
be reported `degraded` while database readiness remains good: chat works but
voice does not. Full deployment/status verification also requires LiveKit and
public web/API checks. Internal health, metrics and webhook listeners are not
public edge routes.

### Backups

`manage.sh backup` obtains a consistent snapshot through the running backend,
copies it to `backups/<UTC timestamp>-<suffix>/database.db` and checks SQLite
integrity. It saves the exact `runtime.tar`, immutable `manifest.json`, private
`.env`, durable `state.json`, instance identity and snapshot path. `bundle.json`
and `complete` seal the inventory; incomplete or changed bundles cannot restore.
No old web container is needed. A pinned immutable helper handles retention
without network, as an unprivileged user, with restricted snapshot mounts and
without the application data volume.

Successful backup retains ten complete bundles and ten source snapshots per
instance, protecting any original bundle referenced by a pending attempt.
Unrelated files and incomplete bundles are left alone. Pruning failure preserves
the new complete backup and reports failure; after successful deployment it is
a warning rather than a false deployment failure. Keep complete bundles off the
VPS too. They contain the access link and LiveKit secret, and keep removed rooms
and what a later wipe deleted until they rotate out (see *Private rooms* and
*Removed rooms*).
Runtime caches currently have no automatic garbage collection; monitor disk
usage.

Host-owned timers call the stable `/srv/<instance>/manage.sh backup`, wait up to
15 minutes for the lock and have a 20-minute timeout. Production runs at 03:00 UTC,
development at 03:30 UTC, each with up to 15 minutes randomized delay. Timer files
and installation commands live in netcup-infra. Staging has no scheduled backups;
deployments still take recovery snapshots and manual backups remain available.
Inspect with:

```sh
systemctl list-timers falky-backup.timer falky-dev-backup.timer
journalctl -u falky-dev-backup.service --since yesterday
```

### Restore a packaged release

Restoring intentionally loses writes after the selected snapshot. Preserve the
current data first if needed and choose a completed bundle from the **same**
instance. Resolve any pending different attempt explicitly as above, then:

```sh
cd /srv/falky-dev
./manage.sh restore 20261106T120000Z-a1b2c3  # replace with the actual backup basename
./manage.sh status
./compose.sh exec falky /falky link show
```

Restore verifies the sealed bundle and instance/volume identity, stops only that
app, restores its exact package/settings/images and database, applies the full
stack and checks health. It preserves the highest successful CI ancestry and
records recovery history. The shared edge, external network and other instance
stay up. Never stop the edge for an app restore or use `down --volumes`.
An interrupted restore retains its exact bundle and request. Check
`./manage.sh release` before deciding how to continue. If it reports a pending
restore, extract the encoded `pending.request` as shown under
[Pending attempts](#pending-attempts), save it privately, and retry that request:

```sh
# request is the exact encoded pending.request from a fresh release snapshot.
umask 077
printf '%s\n' "$request" > .restore-request.txt
./manage.sh retry-release "$request"
# If the response is lost, reuse the saved request rather than starting a restore:
./manage.sh retry-release "$(cat .restore-request.txt)"
```

Exact retries do not recopy the database after the restored stage and remain
harmless after that request has completed. If there is no pending request, inspect
status and recovery history rather than blindly issuing another restore. A new
`./manage.sh restore BACKUP` after completion intentionally starts a new restore
and discards writes made since that backup, even when it names the same bundle.

Legacy bundles contain `legacy.tar`/`legacy.json` instead of `runtime.tar`.
They require the explicit [one-time legacy recovery](https://github.com/Luckmorecat/netcup-infra/blob/main/MIGRATION.md#legacy-application-and-database-recovery)
procedure. Do not run restored old `manual-finish` or delete either old or new
release records. A replacement host must restore the private instance directory
(including `.deploy/` and backups) at the same path, provision external networks
and edge, and make immutable registry images available before recovery. A bare
database snapshot alone does not contain the application's recovery history or
runtime package.

### Rotate guest access

`link rotate` immediately refuses old guest cookies and guarded RTC admission,
closes guest live updates and ends guest voice. Accounts, reserved account names
and their sessions/live/voice remain. Distribute the new shared guest link only
to intended guests:

```sh
./compose.sh exec falky /falky link rotate
```

An admin can rotate the link from the app with the same effects; see
[Admins](#admins). An account is excluded with `account disable`, below.
Rotation cannot exclude an account, and disabling an account cannot prevent its
holder using a valid shared link to enter as a new guest. Preserve the raw
LiveKit private-network boundary; bypassing Falky's RTC guard defeats immediate
token fencing.

To replace a compromised LiveKit signing pair as well, generate new values:

```sh
openssl rand -hex 6                  # append to "falky" for the new API key
openssl rand -hex 32                 # new API secret; keep this output private
```

Edit this instance's `.env` and private saved copy with the new
`FALKY_LIVEKIT_API_KEY` and `FALKY_LIVEKIT_API_SECRET`, then:

```sh
./compose.sh up --detach --no-build --wait
./manage.sh status
./compose.sh exec falky /falky link show
```

Both the server and LiveKit restart, briefly interrupting voice. Both account and
guest browsers can reconnect using a valid original or LiveKit-refreshed JWT,
provided its exact persisted grant and authoritative session/room/name binding
remain valid. Missing/revoked grants are never synthesized from old tokens.
Admission still validates JWT signatures and claims against the exact session,
identity, kind, generation, room and absolute expiry, plus current name/access
authorization.
Never copy credentials or a database from production to development.

Migration `0010_voice_grants.sql` records durable voice permissions and cleanup
work independently of session deletion. It does not record occupancy. The first
upgrade cannot backfill historical in-memory permissions: unknown participants
and old tokens fail closed, and everyone must explicitly rejoin voice once.
Existing browser sessions and original 90-day account/400-day guest deadlines
remain unchanged. Subsequent backend restarts preserve exact valid grants.

Migration `0011_independent_voice_connections.sql` removes only the unique index
that limited an identity to one active grant. Existing grants and cleanup work
remain intact, and transport IDs remain unique. This upgrade needs no explicit
rejoin for grants already persisted by `0010`. Migration
`0012_voice_idle_grace.sql` adds nullable `disconnected_since` authorization
metadata (UTC Unix nanoseconds). Existing grants begin with unknown absence:
a successful listing preserves present participants and starts a full grace for
absent ones, rather than guessing historical activity.

Every explicit `POST /api/rooms/{id}/voice` creates an independent grant. One
identity can use several sessions, and each session can have several connections
in the same or different rooms. Join does not evict or transfer another connection;
the deprecated `confirmTransfer` field is accepted and ignored whether omitted,
false or true. Reconnect reuses its exact existing grant rather than calling Join.
Capacity counts every connection, including another of the joining identity;
LiveKit's hard participant cap also covers racing admissions.

REST and live occupancy list every connection separately with a stable
`connectionId` (the returned `grantId` and LiveKit transport identity), permanent
`visitorId` and current name. The room list and participant tiles retain separate
entries even before the viewer joins. Profile appearance and colour belong to
`visitorId`; media, microphone levels, active speakers and playback volume use
`connectionId`. Only the exact local connection receives local controls and camera
mirroring, so another connection of the same person can share its screen or camera
independently. Playback preferences use `connectionVolume.<connectionId>` for a
participant's voice and `shareVolume.<connectionId>` for the sound of their screen
share, each set on its own; legacy person-wide `volume.<visitorId>` preferences are
ignored and new grants start at normal volume (1). Existing join-muted and audio
defaults remain, with one local connection per app instance and no companion mode
or device registry.

One internal scheduler owns heartbeat (20 seconds), maintenance (startup and every
30 seconds), and attachment cleanup (60 seconds). Each job runs independently and
skips overlapping triggers; no external cron or new deployment service is needed.
Maintenance closes expired/invalid local live and signalling access before slow
LiveKit work, retries persisted exact-transport removals even when participants
are absent, then reconciles occupancy. Failed cleanup survives restart and session
deletion; successful obsolete work is retired. Established session expiry closes
at the next maintenance pass, normally within 30 seconds; requests and reconnects
reject expired sessions immediately. Shutdown cancels and joins jobs before
closing their dependencies.

Explicit browser Leave immediately stops this app instance's microphone, camera
and screen tracks and disconnects its SDK room, including while offline. It sends
no backend revocation request and keeps no retry queue or pending notice. Older
pending-Leave browser storage is ignored. Local disconnect, reload and temporary
network disconnection preserve grant authorization during its idle grace: an
original or LiveKit-refreshed valid JWT can reconnect its exact connection before
ten continuous minutes of confirmed absence, while its session and room access
remain valid. Actual successful reconnect cancels the countdown; subsequent
confirmed absence starts another full grace. At or after the known deadline,
guarded signalling refuses the old grant immediately, including still-valid JWTs.
An explicit Join or normal UI retry retrieves a fresh grant under the unchanged
valid login session; idle voice expiry never logs out the browser or silently
rejoins after deliberate Leave.
Logout, recovery, disablement, guest-link rotation and access expiry still fence
their affected grants and use durable server cleanup.

When switching rooms, the browser keeps its previous connection if the new Join
is refused, including a full room. After successful admission it disconnects only
its previous local media before setting up the new room; both grants remain
authorized. Canceled/late Join credentials are discarded, and failed or obsolete
SDK setup tears down its captured room and tracks without affecting a newer local
connection. Unused grants start a ten-minute idle grace at issuance. Other app
instances' connections stay independent.

Only successful full LiveKit listings establish absence; signed webhooks update
the occupancy view without changing idle deadlines. Absence detection normally
lags departure by up to the 30-second maintenance cadence. Expiry and exact-target
cleanup run on the next successful pass at or after the ten-minute deadline,
normally about 10–10.5 minutes after departure; listing duration, scheduling and
outages can add delay. A failed listing does not establish absence or authorize
idle destruction. A known deadline survives restart/outages and still refuses new
admission; a fresh listing of an actually present participant clears stale absence.
Pre-upgrade or previously active NULL timestamps remain unknown across restart
until a successful list establishes absence. Revocation is durable before media
removal, and failures retain immutable cleanup targets for later retries.

The voice idle lease and the JWT lifetime are distinct: LiveKit renews tokens for
connected participants, whose grant does not expire merely from age. Validation
probes, failed handshakes and stale events cannot renew an idle lease. A successful
actual handshake begun before the deadline can finish within its existing
ten-second bound even if the clock crosses that deadline during admission.

### Accounts, invitations and recovery

These commands use the existing owner-only Unix admin socket in the running
server (`FALKY_ADMIN_SOCKET`, default `falky-admin.sock`, container-configured).
Use the selected instance's `./compose.sh`; in local Compose use
`docker compose exec` instead:

```sh
./compose.sh exec falky /falky invitation create
./compose.sh exec falky /falky invitation list
./compose.sh exec falky /falky invitation revoke INVITATION_ID
./compose.sh exec falky /falky account list
./compose.sh exec falky /falky account disable ACCOUNT_ID
./compose.sh exec falky /falky account recover ACCOUNT_ID
./compose.sh exec falky /falky admin grant ACCOUNT_ID
./compose.sh exec falky /falky admin revoke ACCOUNT_ID
./compose.sh exec falky /falky overseer grant ACCOUNT_ID
./compose.sh exec falky /falky overseer revoke ACCOUNT_ID
```

An account the operator makes an admin or an overseer can also do part of this
work from the app, through the public admin API under `/api/admin/*`; see
[Admins](#admins) and [Overseers](#overseers) for what each can and cannot do.
Everything else needs the host.

Creation prints one single-use seven-day `/#invite=<bearer>` link. It is not
restricted by email and is separate from the reusable guest link. Listing shows
non-secret references, times and revoked/redeemed status, never bearer links;
use its reference to revoke. A redeemed invitation also shows its `Redemption`:
when it was redeemed, the account registered with it (ID and current name) and
the client IP the reverse proxy reported, with the country and city GeoIP
lookup gave for that IP at the time. The location is saved once, at
registration, and never looked up again: it is empty when GeoIP lookup was not
configured or did not answer then. An invitation redeemed before the server
recorded this names its account only where the creation and redemption times
pair one account with one invitation, and never an IP. An invitation suffices for a first arrival without
a guest cookie. If a valid guest cookie is present, verified enrollment upgrades
that same identity and preserves messages, drafts and colour. Signing into an
existing account switches identity without merging guest ownership.

The private account list provides IDs, names, disabled, admin and overseer
status, the private room mark and the names of the grants each account holds
for operator work. Admins see the same list in the app, without grant names;
there is no roster for other accounts or guests. Accounts reserve names
while offline or disabled. An account claiming a guest name moves affected
guests to generated alternatives and refreshes their connected clients. Names at
the time of message publication remain unchanged in history.

Keep `FALKY_PUBLIC_ORIGIN` and its hostname stable: passkeys bind to that RP
hostname and exact origin. Accounts use discoverable passkeys with required user
verification, never email/password/OAuth. Multiple individually labeled passkeys
are supported. Management, code regeneration and every admin request require
recent authentication: a passkey proof in the same session within the last five
minutes. Device approval never provides that proof, whatever the approver's
state; a device-approved browser must verify with one of the account's passkeys
first. Last-key removal is refused. Removing a passkey revokes sessions
originally signed in with it and sessions device-approved from that origin,
including chains and unredeemed approvals. A credential used only for later
reauthentication does not revoke that session, but its latest proof becomes
unusable. Recovery/disable ends all affected account sessions. Account cookies expire server-side
after 90 days absolute; logout ends only that browser's exact session and all of
its voice grants, preserving other sessions of the same account. Guest-link
rotation ends affected guest sessions and all their voice grants, preserving
accounts.

Enrollment, successful recovery and explicit regeneration return `recoveryCodes`
as an array containing **one twelve-word recovery phrase**. Each word is selected
independently and uniformly with cryptographic randomness from the bundled
1296-entry [EFF short wordlist #1](../server/internal/identity/EFF-WORDLIST-LICENSE.md),
with repeats allowed (about 124 bits of entropy). This is an account recovery
proof with no wallet seed derivation or checksum. Plaintext appears only in the
successful response; only the SHA-256 digest of the canonical phrase is stored,
without a salt, pepper, server secret or password hashing algorithm.

Keep the phrase privately with `session.visitor.id`, the permanent account ID:
recovery requires separate `accountId` and `proof` fields, not the changeable
name. Input accepts any casing and extra whitespace, including tabs and
newlines; it is lowercased and joined with single ASCII spaces before hashing.
All twelve words must match in order and spelling; there is no fuzzy correction
or autocomplete. A phrase authorizes replacement-passkey enrollment, not
ordinary access. Ordinary sign-in returns an empty `recoveryCodes` array, and
sign-in or adding/removing a passkey does not rotate the phrase. Authorized
regeneration requires recent authentication and invalidates the previous
phrase and pending phrase-based recovery ceremonies.

An operator should issue `account recover` only after out-of-band human identity
verification. It prints a `/#recover=<bearer>&account=<id>` link valid for 30
minutes. This opaque bearer stays exact and case-sensitive, with no whitespace
normalization. Issuing it alone changes no access. Failed/cancelled enrollment
does not consume the phrase/link or lock out the existing owner.

This phrase format preserves the database schema and needs no data migration;
there are no existing accounts to convert, and legacy raw recovery codes are
not supported by the new verifier. Rolling back to the previous binary restores
ten-code generation and exact-input matching: a newly issued phrase's digest
still matches its exact canonical text, but formatting tolerance is lost.
Codes issued after rollback will not work when upgrading to phrase verification
again; explicitly regenerate a phrase with the current version or use operator
recovery. This format change alone does not require restoring a database snapshot.

Successful recovery verifies and installs a replacement passkey, invalidates
**all** old passkeys, sessions, saved recovery proofs and outstanding recovery links
and account-bound ceremonies, then returns a fresh session and phrase. Old live
updates and voice end; the recovered identity, reserved name and history remain.
Disablement immediately ends that account's sessions/live/voice and rejects
authentication/recovery while retaining the identity and name. It leaves the
shared guest link untouched. Registration, sign-in and recovery return their
committed session cookie and any new recovery codes even if subsequent
enforcement fails, so a media outage cannot discard these one-time credentials.
Enforcement is still attempted immediately; failures are logged and maintenance
retries pending fencing and cleanup. Other successful HTTP/CLI mutations await
required voice removal; a postcommit enforcement error means persistent identity
state already changed. Inspect logs and LiveKit connectivity; do not assume the
transaction was rolled back or media removal succeeded.

The frontend supports guest links, invitation enrollment, passkey sign-in and
account recovery through the [account/WebAuthn API](../api/openapi.yaml). Recovery
requires the permanent account ID and twelve-word phrase, both included in the
recovery kit; operator recovery links preserve their exact bearer proof. After
enrollment, recovery or phrase regeneration, the person must acknowledge saving
both fields before continuing. Settings provides sign out, account switching,
passkey list/add/remove and phrase regeneration, plus the Admin tab for
[admins](#admins). Sensitive mutations follow the server's recent-verification
requirement. Voice retains the independent connection model above for both
guests and accounts.

The additive `0007_accounts.sql` migration retains existing IDs, guest history
and ownership. `0008_identity_profiles.sql` renames the lasting identity table to
`identities`, appearance to `profiles` and identity-reference columns to
`identity_id`, preserving data and updating foreign keys. `0009_sessions.sql`
combines guest tokens and account sessions into `sessions`, preserving cookie
hashes and existing account-session IDs. Guest sessions receive independent IDs
and an absolute expiry 400 days after original issuance; account deadlines remain
90 days from sign-in. Already expired guest tokens remain expired. A guest
registration ceremony begun before this migration must be restarted because its
old derived session ID is no longer valid. `serve` or `falky migrate` applies these
through the normal application migration sources. No reset is required. A runtime
from before these changes expects the old tables; rolling back to it requires a
pre-upgrade database snapshot. Snapshot before an upgrade; an older
binary cannot restore the newer migration set. A deliberate reset would lose
accounts, credentials, reservations, sessions and history: never delete a live
database for this feature.

**Migration `0013_device_approval.sql` signs out every existing account session.**
Account holders must sign in again with an existing passkey after upgrade.
Identities, account names, passkeys, recovery proofs, profiles and content are
preserved. Guest sessions retain their exact token hashes, generations and
absolute deadlines, with an initial guest authentication event backfilled.
Existing account voice grants fail session validation and use the existing
retryable cleanup; guest voice grants remain authorized. Snapshot before
upgrading, and restore that snapshot with the older binary for a rollback.
Never delete the database to apply this change.

Device approval is implemented by the backend and does not add browser UI.
A link issuer approves a candidate code; a QR approver explicitly confirms the
request. The independent request-binding cookie survives logout. Approval and
redelivery stop at the original five-minute deadline, while completed account
sessions retain their normal absolute lifetime.

### Private rooms

Accounts the operator or an [admin](#admins) marks may each create up to five
private rooms; a [removed](#removed-rooms) private room does not count. A
private room is open only to identities with room access: its room creator,
whoever opened its room link, and any [overseer](#overseers) who took room
access. Room guests, who entered by a room link alone, see only the private
rooms they have room access to. These commands use the admin socket as above:

```sh
./compose.sh exec falky /falky account allow-private-rooms ACCOUNT_ID
./compose.sh exec falky /falky account disallow-private-rooms ACCOUNT_ID
./compose.sh exec falky /falky room list-private
./compose.sh exec falky /falky room wipe ROOM_ID
```

`account list` shows the mark. An admin can also allow and disallow an account
from the app, with the same effect. A change applies from the account's next
request without a restart. Disallowing stops new private rooms only; the
account's existing rooms carry on until they are wiped. `room list-private`
prints JSON: each private room's ID, name, room creator ID and name, last use,
wipe date, and `Wiping` while a wipe is still finishing. Removed private rooms
are left out, unless their wipe is finishing; `room list-removed` lists them.
It names rooms and their creators; keep its output private. `room wipe` wipes
one private room at once, whoever created it, and wipes a removed room of either
kind (see [Removed rooms](#removed-rooms)); it refuses an ordinary room that is
not removed. The room creator can also wipe their room in the app, at once, but
not while it is removed. No one else wipes a private room from the app: an
overseer lists every private room and can remove one, which waits out the
restore period before its wipe, and an admin that is not an overseer sees only
the private rooms it has room access to, like any account.

A private room is used when a message is posted in it and while anyone is in its
voice; reading it, opening its link or staying connected does not count.
`FALKY_PRIVATE_ROOM_IDLE_DAYS` (a whole number of days from 1 to 36500, default
30) sets how long a room may go unused. Set it, and the private room file quota
below, in `deploy/.env` (on the VPS, the instance's `.env`) like the other
settings, then apply them with `./compose.sh up --detach --no-build --wait`. A
pass at startup and once a minute wipes each private room unused that long, but
never one with someone in its voice or holding a voice grant for it. The wipe
date shown in the app and by `room list-private` is the last use plus this
period, so changing the setting moves every wipe date from the next start. A
removed private room is never wiped for going unused: its restore period
decides instead, and restoring it counts as a use.

A wipe deletes the room, its messages, reactions, attachment rows and files,
room access, room link, blocks and voice grants, and takes its voice
participants out of its voice.
Connected identities with room access learn at once that the room is gone;
afterwards its ID answers as a room that does not exist and its link as
`invalid_link`. Room guests who had room access to the room or messages or
attachments in it, and are left with no room access and no messages or
attachments in another room that is not itself being wiped, are deleted with
their sessions, and their browsers return to the entry screen; their names
become free. Room guests who still have messages or attachments elsewhere, for
example in a room whose link was replaced, keep their identity. Such a room
guest's reactions in other rooms and their expired or cancelled draft attachment
rows stay as they are. Access ends first, in one transaction; files then go
through attachment cleanup, so their bytes count toward the quotas until they
are really gone. If deleting content stops part-way (a file cannot be unlinked,
or an upload to the room is still running), the room stays gone for everyone and
the next pass finishes it. `room wipe` reports this and can be run again; until
it finishes, the log shows a failed wipe pass or attachment cleanup failures.

**Backups and snapshots taken before a wipe still hold what was wiped**: the
room, its messages, reactions, attachment metadata, room link and the room
guests it deleted. They keep it until they rotate out: managed backups keep ten
complete bundles and ten source snapshots per instance, while local
`falky snapshot` files and copies kept off the VPS stay until you delete them.
Attachment files are never in backups, so they are gone at once. Restoring such
a backup brings the room back without its files; wipe it again if it must stay
gone.

Each private room also has its own posted-file quota,
`FALKY_PRIVATE_ROOM_ATTACHMENT_BYTES` (positive, default 500,000,000 bytes).
Posting files that would take a room over it expires that room's own oldest
posted files first, as tombstones like the global quota's; a message whose files
cannot fit by themselves is rejected. Private room files still count toward
`FALKY_ATTACHMENT_POSTED_BYTES`, which stays the one bound on posted files: a
post within its room's quota can still expire the oldest files of any room under
the global quota. A leaked room link can therefore displace at most one room's
quota of other rooms' files.

The additive migrations `0018_private_rooms.sql` (private rooms and room
access), `0019_room_guests.sql` (room guest sessions and the account mark) and
`0020_private_room_wipes.sql` (the mark of a wipe in progress) keep every
existing room ordinary and every existing session and its access. `serve` or
`falky migrate` applies them. Snapshot before upgrading: an older binary cannot
restore the newer migration set, and rolling back means restoring that snapshot
with the older binary, losing private rooms made since.

`0023_account_grants.sql` moves admin status and the private room mark into a
table of grants: it copies every account's admin flag and private room mark,
disabled accounts' included, recording the upgrade time as when each was
granted, and then drops the `admin` and `private_rooms` columns from `accounts`.
Every account keeps exactly the powers it had, and nobody is an overseer until
the operator makes one. `0024_room_blocks.sql` (blocks in private rooms) and
`0025_room_removals.sql` (removed rooms) are additive and start empty. `serve`
or `falky migrate` applies all three, each in one transaction. Snapshot before
upgrading: an older binary cannot restore the newer migration set, and rolling
back means restoring that snapshot with the older binary, losing grants,
blocks and removals made since. An older binary started by hand on the migrated
database fails wherever it reads the dropped columns, such as its admin checks
and `account list`, rather than trusting stale flags.

### Admins

An admin is an account allowed to manage the server from the Admin tab in the
app's Settings, which only admins see. Only the operator makes one, from the
host; grant it only to people you would trust with the access link and with
removing accounts:

```sh
./compose.sh exec falky /falky account list   # find the account ID
./compose.sh exec falky /falky admin grant ACCOUNT_ID
./compose.sh exec falky /falky admin revoke ACCOUNT_ID
```

Both print a confirmation (`account ACCOUNT_ID is an admin`,
`account ACCOUNT_ID is no longer an admin`). An unknown account ID fails with a
message naming it and a non-zero exit, and `admin grant` refuses a disabled
account, since disablement is permanent. Granting an admin again or revoking a
non-admin changes nothing. Admin is one of the account's grants, checked on
every admin request: after a revoke the account's next admin request is
refused without signing it out, and after a grant its next session fetch
reports it as an admin and the app shows the Admin tab. An
[overseer](#overseers) is an admin too, whether or not it also holds the admin
grant, so revoking admin from an overseer leaves it every admin power until
`overseer revoke`. `account list` shows `Admin` (true for overseers as well),
`Overseer`, and under `Grants` the names of the grants the account holds. An
account keeps its grants through recovery. Grant and revoke log one line each
(`admin granted`, `admin revoked`) with the account ID and `by=operator`, only
when something changed.

From the app an admin can:

- list, create and rename ordinary rooms, with the same name rules and live
  updates as `room create` and `room rename`;
- remove an ordinary room, after a confirmation that names the restore period,
  and list removed ordinary rooms and restore them, under a new name if another
  room has taken theirs, with the same effects as `room remove`, `room
  list-removed` and `room restore` (see [Removed rooms](#removed-rooms));
- show and copy the access link, and rotate it with the same effects as
  `link rotate` (see [Rotate guest access](#rotate-guest-access));
- create an account invitation, whose link is shown only once; list
  invitations by status, creation and expiry, never their links; see which
  account redeemed an invitation, when, and from which IP, with the approximate
  location saved at registration when GeoIP lookup answered; and revoke a
  pending one;
- list accounts with their disabled and admin status and private room mark, and
  disable an account that is not an admin. Disabling has the same effects as
  `account disable` and is permanent: neither the app nor the CLI can re-enable
  an account;
- allow and disallow an account creating private rooms, with the same effect as
  `account allow-private-rooms` and `account disallow-private-rooms` (see
  [Private rooms](#private-rooms)). For a disabled account the tab shows the
  mark but offers no control; the admin API still accepts the change, as those
  commands do, and the mark has no effect there.

An admin cannot, from the app, grant or revoke admin or overseer, issue a
recovery link, re-enable an account, wipe a room at once, take a snapshot,
restore, migrate or check health. An admin that is not an overseer cannot see,
remove or restore private rooms: like any account, it sees only the private
rooms it has room access to and manages and wipes only those it created.
Overseers can do more; see [Overseers](#overseers).

Recovery always needs the host: an account that has lost its passkeys and its
recovery phrase needs the operator's `account recover`. The app never disables
an admin, the caller included, and answers 409 `account_is_admin`. To remove an
admin, revoke its admin and overseer grants first and then disable the account
from the app or the CLI. `falky account disable` still disables an admin
directly; that account keeps its `Admin` marker in `account list` but has no
powers, because its sessions are gone, it cannot sign in again, and the admin
API accepts only an enabled account.

Every admin request, reads included, needs recent authentication (above): a
passkey proof in that browser's session within the last five minutes. Without
it the server answers 403 `recent_proof_required`, and the tab asks the admin
to verify with a passkey before carrying on. A browser signed in by device
approval has no proof until it verifies; any of the account's passkeys works.
Adding a passkey there needs a proof too, so verify with a synced passkey, a
security key or a passkey on a phone, or use a device that has one of the
account's passkeys. A guest or an account that is not an admin
gets 403 `admin_required` and is never asked to verify; a request with no
session, including from a disabled account, gets 401 `visitor_required`.
Admin changes must come from the exact public origin, and admin responses are
never cached (`no-store`). The [OpenAPI contract](../api/openapi.yaml) lists
the endpoints.

Each successful change writes one `info` log line naming the action, its target
and the acting account ID (`by`): `admin created room`, `admin renamed room`,
`admin removed room`, `admin restored room` (with the name it came back under),
`admin rotated access link`, `admin created invitation`,
`admin revoked invitation`, `admin disabled account`,
`admin allowed private rooms` and `admin disallowed private rooms`. Disabling
and the private room mark log only when they change something. Access links and
invitation links or tokens are never logged. There is no stored history of
admin actions; keep the server logs (below) if you need a record.

### Overseers

An overseer is an account that can do everything an admin can and also oversee
every private room from the Admin tab. Only the operator makes one, from the
host; grant it only to people you would trust to decide what happens to other
people's private rooms:

```sh
./compose.sh exec falky /falky overseer grant ACCOUNT_ID
./compose.sh exec falky /falky overseer revoke ACCOUNT_ID
```

They print `account ACCOUNT_ID is an overseer` and
`account ACCOUNT_ID is no longer an overseer`, and behave as `admin grant` and
`admin revoke` do: an unknown account fails, `overseer grant` refuses a disabled
account, a repeat changes nothing, the grant is checked on every request, and
each logs `overseer granted` or `overseer revoked` with `by=operator` only when
something changed. An overseer needs no separate admin grant. Revoking overseer
leaves the admin grant if the account holds one. The app never disables an
overseer, answering 409 `account_is_admin` as for an admin; revoke first.

From the app an overseer can, besides everything an admin can:

- list every private room with its name, room creator, last use and wipe date;
- see who has room access to each, with kind and when it was granted, and who
  is blocked there;
- show, copy and replace a private room's room link, with the same effects as
  `room link` and `room replace-link`;
- remove an identity's room access and allow a blocked identity again, as its
  room creator can (see [Room access and blocks](#room-access-and-blocks));
- take room access to a private room, which it needs before it can read the
  room's messages, join its voice or receive its live events. It then appears in
  the room's access list like anyone else, and a block there does not stop it;
- remove a private room, after a confirmation that names the restore period,
  and list removed private rooms with their wipe dates and restore them (see
  [Removed rooms](#removed-rooms)).

An overseer cannot wipe a private room it did not create at once: removing it
waits out the restore period. Taking room access is the one overseer action
with no `falky` command, because the operator is not an identity and cannot
hold room access. Every private room's details panel tells those with room
access that overseers of this server can see the room and who has room access
to it.

Overseer requests use the admin API with the same recent passkey proof and the
same origin and caching rules. An admin that is not an overseer gets 403
`overseer_required` and is never asked to verify; an overseer without a recent
proof gets 403 `recent_proof_required`. Each change writes one `info` log line
with the room and the acting account ID: `overseer removed private room`,
`overseer restored private room`, `overseer replaced room link`,
`overseer took room access` (only when access is new), `room access removed`
(with the identity) and `room access allowed again`. Showing a room link writes
no line, so an overseer who copies a room link and opens it enters like anyone
holding the link without an `overseer took room access` line, though it still
appears in the access list. Room links are never logged.

### Room access and blocks

The room creator of a private room, an overseer, and the operator can see who
has room access to it and who is blocked there, remove one identity's room
access, and allow a blocked identity again:

```sh
./compose.sh exec falky /falky room access ROOM_ID
./compose.sh exec falky /falky room remove-access ROOM_ID IDENTITY_ID
./compose.sh exec falky /falky room allow-access ROOM_ID IDENTITY_ID
./compose.sh exec falky /falky room link ROOM_ID
./compose.sh exec falky /falky room replace-link ROOM_ID
```

`room access` prints JSON: under `Holders`, each identity with room access, its
name, kind (`account`, `guest` or `room_guest`), when it was granted and whether
it is the `RoomCreator`; under `Blocked`, each blocked identity, its name, kind
and when it was blocked. It names people; keep its output private.
`room remove-access` and `room allow-access` print nothing. `room link` prints
the room link and `room replace-link` replaces it and prints the new one; both
print secrets, so keep the output private. They work on private rooms that are
not removed, and fail with a message naming the room ID otherwise.

Removing room access ends it at once: the room leaves the identity's room list,
its voice there ends, and it is blocked, so opening the room link as that
identity is refused (`room_access_blocked`) until it is allowed again. The room
creator's own room access cannot be removed. An identity that is already blocked
is left as it is; one with neither room access nor a block is refused. Allowing
again lifts the block only and gives no room access back: the identity must open
the room link again. Blocks belong to the room: replacing the room link keeps
them, and a wipe deletes them. A block names one identity, so a room guest whose
room access was removed can come back as a new room guest from a fresh browser
while the room link stays the same; replace the room link too if that must not
happen. A block
never binds an overseer, which can take room access again and ends its own
block by doing so.

The room creator does the same from the room's details panel in the app, without
a passkey proof, and overseers from the Admin tab. Removals and allowances log
`room access removed` and `room access allowed again` with the room, the
identity and `by` (the acting account, or `operator`), only when they change
something; `room replace-link` logs `room link replaced` with `by=operator`.
`room access` and `room link` log nothing.

### Removed rooms

Admins remove ordinary rooms and overseers private rooms from the app; the
operator can remove, restore and list both kinds, and wipe a removed room at
once:

```sh
./compose.sh exec falky /falky room remove ROOM_ID
./compose.sh exec falky /falky room list-removed
./compose.sh exec falky /falky room restore ROOM_ID [NAME]
./compose.sh exec falky /falky room wipe ROOM_ID
```

Removing takes the room away from everyone at once: it leaves every room list,
its ID answers as a room that does not exist, a private room's link answers as
`invalid_link`, and voice in it ends. Nothing in it is deleted: messages,
attachments and, for a private room, its room access, room link, blocks and
room guests stay until it is restored or wiped. Room guests whose only room
access was to the removed room keep their identity and session through the
restore period, even if the access link is replaced meanwhile, so a restore
brings them back. A removed ordinary room's name is free at once. A removed
private room no longer counts toward its room creator's five, and its room
creator neither sees nor restores it. `room remove` prints nothing and refuses a
room that is already removed, or a private room whose wipe has begun.

`room list-removed` prints JSON: `restoreDays`, and under `rooms` each removed
room that can still be restored, most recently removed first, with its ID,
name, whether it is private, its room creator's ID and name for a private room,
when it was removed and when it will be wiped. It names rooms and people; keep
its output private.

`room restore` brings a room back under the same ID with everything that was
kept, and prints its name. An ordinary room whose name another room has taken
meanwhile needs a new one (`room restore ROOM_ID "New name"`); a private room is
always restored under its own name and refuses one. A restored private room
counts as used and may take its room creator past five private rooms; everyone
who had room access, room guests included, has it again, and the same room link
works again.
Restoring is refused once the restore period has ended, even before the wipe
pass has run.

`FALKY_ROOM_RESTORE_DAYS` (a whole number of days from 1 to 36500, default 7)
sets the restore period. Set it in `deploy/.env` (on the VPS, the instance's
`.env`) and apply it with `./compose.sh up --detach --no-build --wait`. A
removed room's wipe date is when it was removed plus this period, read at the
time, so changing the setting moves every pending wipe date, and shortening it
can wipe removed rooms at the next pass. The same pass at startup and once a
minute that wipes unused private rooms wipes each removed room whose period has
passed, logging `private room wiped` or, for an ordinary room,
`removed room wiped`, with `expired=true`; the wipe for going unused never
takes a removed room. A wipe of a removed room deletes what any wipe does (see
[Private rooms](#private-rooms)); those with room access were told at removal
and are not told again.

`room wipe` wipes a removed room of either kind at once, ending its restore
period; it is the only way to delete an ordinary room for good before then. No
one does this from the app, and a room creator cannot wipe their own private
room while it is removed. A removed room's files stay on disk and count toward
the attachment quotas until its wipe.

**Backups and snapshots keep removed rooms and what later wipes deleted** until
they rotate out, as described under [Private rooms](#private-rooms). Restoring
one brings back rooms removed or wiped since, as they were when it was taken;
remove or wipe them again if they must stay gone.

The operator's changes log `operator removed room` and `operator restored room`
with the room, whether it is private and `by=operator`; the app's log
`admin removed room`, `admin restored room`, `overseer removed private room` and
`overseer restored private room` with the acting account ID.

### Logs and host state

App and edge logs are separate:

```sh
./compose.sh logs --follow --since 1h falky
sudo docker compose -f /srv/netcup-infra/compose.yaml logs --since 10m caddy
```

Services log JSON; Docker rotates at 10 MB with three files per container.
Logs disappear with a removed container, so save needed evidence before teardown.
The edge's external `falky_caddy_data` holds certificates and the ACME account;
back it up privately to avoid unnecessary certificate reissuance. Its preserved
`falky-edge_config` contains autosaved configuration. Host checkout, systemd units,
SSH access and private settings need separate backup. Dozzle remains a standalone
container bound to localhost:8080 with `dozzle_data` and the Docker socket;
netcup-infra does not recreate it or expose it through Caddy.

## Chat attachments

Attachments live beside the database, under `/data/attachments` in the shipped
image. Both Compose stacks retain them through ordinary container restarts and
upgrades in the existing `falky_data` volume. `FALKY_ATTACHMENT_ROOT` changes the
root; keep it on the durable data mount. Outside containers the default is an
`attachments` directory beside `FALKY_DB_PATH`. The store owns only its private
`objects` subdirectory (0700 directories, 0600 files).

`FALKY_ATTACHMENT_POSTED_BYTES` sets the positive global posted-file quota,
default 5,000,000,000 bytes across every room. A successful new message expires
the oldest posted files by message publication order until its attachments fit.
Text and attachment metadata remain in history. Uploading, invalid sends and
matching retries do not evict files. A message whose files cannot fit by
themselves is rejected. Failed physical cleanup retains accounting and blocks
new attachment posts until cleanup succeeds; text-only sends and retries remain
available. Cleanup failures appear in the server log.

The posted quota excludes the database, snapshots, 256 MiB staging allowance,
and one bounded 32 MiB conversion output scratch file. Uploads reserve 25 MiB
before reading and charge the final stored size on success. Four upload streams
are admitted globally, with at most four pending drafts per visitor. Upload rate
is separate from message rate: burst four, one refill per 15 seconds. Drafts
expire one hour after successful upload. Uploads have an actual 60-second body
read deadline as well as a store deadline. The multipart envelope allows one file,
16 KiB overhead, 8 KiB initial headers, eight headers and a 255-byte filename.
Content reads admit eight global streams and have a 120-second write deadline;
their file handles close on completion or disconnect. An open reader can retain
unlinked expired content until it closes, bounded by eight files of at most
32 MiB each outside active posted accounting. The four-upload HTTP admission
limit also covers incomplete multipart headers before storage admission.

Validated static JPEG, PNG and WebP become metadata-free WebP quality 80,
orientation normalized, alpha retained, longest side at most 2560 without
upscaling. Input is at most 25 MiB, 24,000,000 decoded pixels and 16,384 pixels
per axis. There is one global conversion child with a hard 30-second timeout
and kill/wait/reap ownership. The child uses a 256 MiB Go soft GC target, which
is **not** a hard memory ceiling. Provision at least 1 GiB conversion headroom
in addition to normal server/database and upload overhead. The production image
remains a static, nonroot binary with no external conversion service. GIF,
animated WebP, SVG, HTML and other unsupported formats retain their exact bytes
and metadata and are always download-only; only optimized images display inline.

All attachment routes require the current visitor cookie and room authorization.
Drafts are private to the owning identity. Guest re-entry creates another
visitor and cannot recover those drafts; guest upgrade preserves them, and
account browsers share their account's ownership. Posted files remain readable by newly
admitted visitors after access-link rotation. State-changing attachment requests
with a nonempty Origin must match the configured public origin; authenticated
non-browser clients may omit it. No CORS or public sharing URLs are provided.
Content uses `private, no-cache` and a strong ETag based on the immutable attachment
ID. Conditional reads return `304` only after visitor, room and availability checks.
Metadata and errors retain `no-store`. Content also uses `nosniff`, safe filenames
and actual stored lengths. The frontend uses direct content URLs for posted images;
only local upload previews use object URLs.

The OpenAPI contract describes upload, status, cancel, content and effective
limits (`GET /api/attachments/limits`). `message.created`, history and post
responses carry the same ordered attachment metadata. `attachments.expired`
notifies only the affected room about posted files; private drafts never enter
live events. Events are not replayed. After reconnect, clients must refresh
previously visible attachment IDs with `GET /api/attachments/{id}`, even when
history catch-up returns no new messages. Expired content answers 410 while
metadata and message text remain available.

Database snapshots and managed backup bundles contain **metadata only, never
attachment payloads**. Ordinary same-volume restart preserves files. Restoring
only the database into an empty data volume loses file content: startup recovery
marks missing posted files as expired tombstones and missing drafts as
unpostable. It also reclaims abandoned incoming files, owned orphans and durable
cleanup work before serving; periodic recovery retries once a minute. The
snapshot and backup inventory deliberately does not archive the data mount.

## Local snapshots and restore

The source-build stack from *Deploy* uses `docker compose` in `deploy/`.
The installed VPS instead uses the managed backup/restore above.

```sh
docker compose exec falky /falky snapshot
# Use the exact printed path, for example:
docker compose cp falky:/snapshots/falky-20261106T120000Z.db ./database.db
chmod 600 database.db
```

Snapshots are consistent while the server runs; never copy `falky.db`, `-wal`
or `-shm` directly. Each snapshot is mode 0600 in a separate snapshot volume.
Two snapshots in the same second conflict; retry later. A snapshot includes the
access link, messages, rooms and hashed visitor tokens, so protect it like `.env`.

For a local restore, first save the current snapshot if needed, then explicitly
check the printed database volume before deleting only that volume:

```sh
database_volume=$(docker compose config --format json | python3 -c 'import json, sys; print(json.load(sys.stdin)["volumes"]["falky_data"]["name"])')
printf 'Selected database volume: %s\n' "$database_volume"
docker compose down
docker volume rm -- "${database_volume:?}"
docker compose run --rm --no-deps -T falky restore < database.db
docker compose up -d --build --wait
docker compose exec falky /falky health ready
```

Do not mount the new volume into another helper first: the server image must
initialize its ownership. Restore checks integrity and known migrations and
refuses an existing database. Use the compatible saved server source/image;
an older binary cannot restore a snapshot containing newer migrations. Rooms,
messages and access return to the snapshot's state. Rotate the link if the
snapshot may have leaked. Keep `.env` and the local certificate volume separately.

## `make smoke`

Run only against a disposable local stack. It rotates the access link, ends
existing access and leaves test rooms/visitors. It trusts Caddy's local authority,
not public certificates. Do not run it on either shared VPS instance; validate
voice and screen sharing manually in both domains after migration.
