<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/readme/hero-dark.svg">
    <img src="assets/readme/hero-light.svg" width="100%" alt="Household: shopping, pantry, recipes, meal plans, chores, vehicles, meters, documents and money for one home, on your own server. Beside it, the app's navigation and three Today cards with demo data.">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/d0linger/Household/actions/workflows/release.yml"><img src="https://github.com/d0linger/Household/actions/workflows/release.yml/badge.svg" alt="Production image"></a>
  <a href="https://github.com/d0linger/Household/actions/workflows/quality.yml"><img src="https://github.com/d0linger/Household/actions/workflows/quality.yml/badge.svg" alt="Go quality and security"></a>
  <a href="https://github.com/d0linger/Household/actions/workflows/browser.yml"><img src="https://github.com/d0linger/Household/actions/workflows/browser.yml/badge.svg" alt="Browser checks"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-913f29.svg" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white" alt="Go 1.27.5">
  <img src="https://img.shields.io/badge/PostgreSQL-18-336791?logo=postgresql&logoColor=white" alt="PostgreSQL 18">
</p>

**Household** keeps the everyday organisation of one home in one place: what to
buy, what is in the cupboard, what to cook this week, who does which chore, what
the car consumes, what the meters read, which documents expire and where the
money went. One Go binary serves the interface and API, PostgreSQL holds the
data, and Docker Compose runs it. One installation serves one household.

> The interface is available in **English** and **German**. Frontend scripts,
> styles, fonts and icons are served locally: no CDN, no tracking, a restrictive
> CSP. Your data stays on your server.

## See it

> The screenshots follow your GitHub theme and show the Warm Midnight palette in
> English, with invented demo data from a disposable test instance, never a real
> household.

<table>
<tr>
<td align="center"><b>Today</b></td>
<td align="center"><b>Shopping</b></td>
<td align="center"><b>Cooking</b></td>
<td align="center"><b>Review slip</b></td>
</tr>
<tr>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/today-m-dark.webp"><img alt="Today on a phone: task progress, the recipe being cooked and the next shopping items" src="docs/img/today-m-light.webp" width="200"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/shopping-m-dark.webp"><img alt="Shopping list in shopping mode: checked-off cherry tomatoes stay in place with an Undo button" src="docs/img/shopping-m-light.webp" width="200"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/cooking-m-dark.webp"><img alt="Cooking step 3 of 4 in large type on a dark surface, with a button for its 15-minute timer" src="docs/img/cooking-m-light.webp" width="200"></picture></td>
<td><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/refuelling-m-dark.webp"><img alt="Review slip for a refuelling: every value is listed before anything is saved" src="docs/img/refuelling-m-light.webp" width="200"></picture></td>
</tr>
</table>

<p align="center"><b>Today</b>: what is in progress and your tasks on the left; notifications, today's meals and finances on the right</p>
<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/today-dark.webp"><img alt="Desktop Today page with cooking and shopping in progress, tasks that can be completed in place, the meal of the day and finances" src="docs/img/today-light.webp" width="760"></picture></p>

<p align="center"><b>Meal planning</b>: a week of breakfasts, lunches and dinners with portions and planning status</p>
<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/img/mealplan-dark.webp"><img alt="Desktop meal-planning week with one column per day and meals planned from recipes" src="docs/img/mealplan-light.webp" width="760"></picture></p>

## Day to day

- **Today** starts with what is in progress, the recipe on the stove and the open
  shopping list, followed by your tasks. When nothing else has to happen first, you
  can complete a task right there and take it back for 10 seconds.
- **Shopping:** a checked item stays in its place for 10 seconds with its own undo.
  Type "2 × 500 g pasta" and the app shows what it recognised; you decide whether to
  add it that way or as plain text. On phones the entry field sits just above the
  navigation.
- **Finishing a purchase:** all items stand in one list. Items the app knows from a recent
  purchase are already filled in with their pantry product, their place and the amount from
  the list, even when you typed them again under exactly the same name. You add what is
  missing and check the review slip.
- **Cooking:** the current step is set in large type, with its timer and the
  ingredient checklist. Finishing books nothing in the pantry; stock use is a
  separate review.
- **Pantry:** "Use first" lists the batches by the date they should be used. "Use" opens
  the amounts right in the row: "All, 500 g", "Half, 250 g" or your own. The app posts it
  at once, and the same row lets you undo it.
- **Refuelling:** your only vehicle is already selected, and so is its odometer when it is
  clear which one counts on that date. Enter two of quantity, unit price and amount, and
  the app shows the third with its rounding.
- **Review slips:** saving a refuelling, finishing a purchase and finishing cooking first
  list what will be saved. If the connection drops, the slip says "Outcome unclear" and
  lets you repeat the same submission. It is never booked twice.

## Modules

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/readme/modules-dark.svg">
    <img src="assets/readme/modules-light.svg" width="100%" alt="Ten areas: Today as the home page; Shopping, Vehicles, Recipes, Pantry and Finance on at first start; Meal planning, Chores, Meters and Documents switched on by an administrator.">
  </picture>
</p>

| Area | What it covers |
| --- | --- |
| **Today** | Active cooking and shopping, your tasks, today's meals, notifications and finances. |
| **Shopping** | Shared lists, quantities, ordering, reviewed imports and exports, barcode and repurchase suggestions. |
| **Vehicles** | Fuel and odometer records, maintenance, exact consumption and optional expense handoff. |
| **Recipes** | Versioned recipes, cooking sessions and timers, reviewed stock use and Shopping transfer. |
| **Pantry** | Products, locations, dated lots, stock movements, shortages and expiry review. |
| **Finance** | Exact money, private access, budgets, accounts, receipts, reviewed imports and immutable postings. |
| **Meal Planning** | Week and agenda views, portions, participants, stock demand and reviewed purchases. |
| **Chores** | Assignments, schedules, rotations, history and personal day plans. |
| **Meters** | Readings, physical replacements, tariffs, bills and optional Home Assistant/MQTT adapters. |
| **Documents** | Inbox, preserved originals, scans, local PDF/OCR review, deadlines and protected search. |

Each module owns its database schema. Modules hand data to each other only through
explicit integration actions rather than shared tables: a recipe's stock use and a
meal plan's purchases are reviewed before they post, and a refuelling's expense
handoff is optional.

- **Navigation:** members order their own module navigation. On phones, swipe the
  bottom rail for more modules and expand the section menu for secondary views.
- **Appearance:** Warm Midnight and Pink families, each with Light, Dark and Automatic
  appearance, chosen at the top of the account menu. Settings and security always use
  the dark Midnight Atlas palette; the account menu keeps its plum background. See the
  [design system](DESIGN.md), the [rollout checklist](docs/warm-midnight-rollout.md) and
  the [visual review](docs/visual-fidelity.md).
- **Logo:** each browser shows one of four marks, picked at random. Installed app icons
  always show the leaf roof seen above.
- **PWA:** the app caches public assets and an offline shell, but never private
  API responses. Installed on a phone, it accepts photos and PDFs from the system
  share sheet.
- **Notifications** need account and device consent. Physical push delivery on
  Windows, Android and iOS still needs testing against a device-reachable HTTPS
  installation; see the [notification record](docs/notifications-implementation.md).
- **Scope and evidence:** the [180-item checklist](docs/taskliste.md) and the
  [module acceptance records](docs/improvements-180.md) track what is implemented
  and how it was verified.

## Quick start

Requirements: Docker Engine with Compose v2, rootful or
[rootless](docs/installation.md#rootless-docker). No source code, Go or scripts
are needed.

```sh
curl -fsSLO https://raw.githubusercontent.com/d0linger/Household/main/compose.yaml
(umask 077; set -C; docker run --rm ghcr.io/d0linger/household:production init > .env)
# set HOUSEHOLD_ORIGIN in .env; for a local trial use "init --development" instead
docker compose up -d
```

`household init` writes one `.env` with every setting and a freshly generated
password and key for each, including the Web Push key. It writes them to standard
output: it refuses an interactive terminal, but under `docker run` (without `-t`)
it cannot see one, so always redirect into `.env` as shown. `umask 077` keeps `.env` readable only by your user, and `set -C`
refuses to overwrite an existing one; delete an empty `.env` left by a failed run
before retrying. **Back up `.env` separately:** without it, encrypted data and
backups cannot be read.

Open the configured origin and sign in as `admin` with `HOUSEHOLD_ADMIN_PASSWORD`;
you change it at first sign-in. `docker compose up -d` starts three services:

| Service | Role |
| --- | --- |
| `db` | PostgreSQL, without a published port. |
| `app` | Its `start` command creates the database roles as the PostgreSQL superuser, migrates as the owner and serves as the restricted app role on `127.0.0.1:8100`. |
| `backup` | Dated encrypted backup files on the schedule set under **Settings → Backup** (daily at 03:00 by default), optional offsite copies, trial restores and confirmed live recoveries. It alone holds repository and owner credentials. The app can exchange encrypted files through the dedicated volume. |

- **Production:** put an HTTPS reverse proxy in front, set the exact
  `HOUSEHOLD_ORIGIN` and `HOUSEHOLD_TRUSTED_PROXIES`, and verify an encrypted
  backup. The app supports one instance per household and one application replica.
- **Portainer (Docker Standalone):** use [`compose.portainer.yaml`](compose.portainer.yaml)
  with the [variable template](.env.production.example) and the
  [Portainer guide](docs/portainer.md).
- **Step by step in German:** [docs/installation.md](docs/installation.md).
- **Images:** `ghcr.io/d0linger/household:production` (also `:latest`) is built
  from the `ocr` target and includes Tesseract, `restic` and the PostgreSQL 18
  client. Pin a deployment to a verified digest rather than a mutable tag. For a
  local build, run `docker build --target ocr -t household:local .` and set
  `HOUSEHOLD_IMAGE=household:local` in `.env`. No workflow deploys to a server.

`dev` is the development branch; checked `dev` → `main` pull requests feed the
production image. Publishing an image does not deploy an installation. The
[release procedure](docs/release-process.md) explains the gates and rollback.

## Configuration

Set variables in `.env` for command-line deployments or enter them in the
Portainer stack. The principal settings are:

| Setting | Purpose |
| --- | --- |
| `HOUSEHOLD_ENV` | `production` or explicitly `development`; production requires HTTPS. |
| `HOUSEHOLD_ORIGIN` | Exact external browser origin; also used for passkeys and push. |
| `HOUSEHOLD_PORT` | Local published port, default `8100`. |
| `HOUSEHOLD_TRUSTED_PROXIES` | Exact proxy CIDRs; empty trusts none. |
| `HOUSEHOLD_ADMIN_USERNAME` / `_PASSWORD` | Bootstrap account; change the password at first sign-in. |
| `HOUSEHOLD_IMAGE` | Image to run, default `ghcr.io/d0linger/household:production`. |
| `HOUSEHOLD_OFF_ENABLED` | Optional product suggestions, off by default. |
| `HOUSEHOLD_BACKUP_OFFSITE_REPOSITORY` / `_PASSWORD` | Optional offsite restic repository (`s3:https://host/bucket/prefix`, `rest:https://host/path` or an absolute path) and its own password; only the backup service reads them. |
| `HOUSEHOLD_BACKUP_S3_ACCESS_KEY_ID` / `_SECRET_ACCESS_KEY` / `_REGION` | Credentials for an `s3:` offsite repository. `HOUSEHOLD_BACKUP_REST_USERNAME` / `_PASSWORD` serve a `rest:` repository. |
| `HOUSEHOLD_S3_ENDPOINT` / `_BUCKET` / `_PREFIX` / `_REGION` | Separate S3 destination settings, as in Parkrr and Treckrr. Use `HOUSEHOLD_S3_ACCESS_KEY` and `_SECRET_KEY` and the repository password above. `HOUSEHOLD_S3_USE_SSL` defaults to true. |
| `HOUSEHOLD_ALERT_NTFY_URL`, `HOUSEHOLD_ALERT_WEBHOOK_URL`, `HOUSEHOLD_ALERT_SMTP_*` | Optional external warnings from the backup service (ntfy, webhook or e-mail over TLS). |
| `HOUSEHOLD_METRICS_TOKEN` | Enables `/metrics` for Prometheus; see [monitoring](docs/monitoring/README.md). |
| `HOUSEHOLD_UPDATE_CHECK` | `true` asks GitHub at most once a day whether a newer revision exists; shown on the system page. Off by default. |
| `HOUSEHOLD_PASSWORD_BREACH_CHECK` | `true` refuses new passwords listed in Have I Been Pwned, using the k-anonymous range API. Off by default; an unreachable service accepts the password. |

With `compose.yaml` only `app` reads the whole `.env`. The `backup` service
receives an explicit list of the settings it uses, so a new backup setting must
also be listed under `backup.environment`.

[Operations](docs/operations.md) has the full configuration, key rotation and
restore reference.

**Generated values** (`POSTGRES_PASSWORD`, `HOUSEHOLD_OWNER_PASSWORD`,
`HOUSEHOLD_APP_PASSWORD`, CSRF/rate/encryption keys, the VAPID key and
`RESTIC_PASSWORD`) must not be changed casually. Never commit `.env`,
`.local/secrets`, uploads or backup repositories.

**Features that switch on by configuration:**

- **OCR:** local Tesseract with German/English data. It is on whenever the image
  contains it, unless `HOUSEHOLD_OCR_ENABLED=false`. Existing PDF text is preferred;
  extracted values remain subject to review.
- **Web Push:** on when `HOUSEHOLD_WEB_PUSH_VAPID_PRIVATE_KEY` is set (`init`
  generates it), unless `HOUSEHOLD_WEB_PUSH_ENABLED=false`. The contact defaults to
  the HTTPS origin. Device delivery needs a reachable HTTPS origin and explicit user
  consent; see [Web Push operations](docs/operations.md#device-notifications).
- **Document inputs and meter adapters:** fill in their lines in section 4 of
  `.env` (IMAP, Paperless, Home Assistant, MQTT), then approve them in the app. A
  scanner folder is enabled by uncommenting its line under `app.volumes` in
  `compose.yaml`. For a private meter CA, add
  `- ./meters-ca.pem:/config/meters-ca.pem:ro` under `app.volumes` and set
  `HOUSEHOLD_METERS_CA_FILE=/config/meters-ca.pem` in `.env`.
- **Passkeys** need the configured HTTPS hostname, or `localhost` in development.
  Numeric IP origins cannot enroll passkeys. Password, TOTP and recovery codes
  remain available.

All nine modules run inside the single `app` service; administrators enable the
optional ones in the app.

<details>
<summary><b>Database connection and secrets as files</b></summary>

**Database connection:** with `compose.yaml`, `app` and `backup` connect to
`db:5432/household` with the role passwords from `.env`; do not set
`HOUSEHOLD_DATABASE_URL` there. `HOUSEHOLD_DATABASE_URL` is for running
`household serve` or maintenance commands outside this Compose file, and then
without `HOUSEHOLD_DATABASE_PASSWORD` (an explicit setting wins over a file in
`/run/secrets`, two explicit sources are refused).

**Secrets as files:** every `HOUSEHOLD_<NAME>` secret also accepts
`HOUSEHOLD_<NAME>_FILE` or a file `/run/secrets/<name>`, for operators who mount
secrets as files. `RESTIC_PASSWORD` also accepts `RESTIC_PASSWORD_FILE` or
`/run/secrets/restic_password`. `start` removes every backup repository credential
(`RESTIC_PASSWORD*`, `HOUSEHOLD_BACKUP_OFFSITE_*`, `HOUSEHOLD_BACKUP_S3_*`, `HOUSEHOLD_S3_*`,
`HOUSEHOLD_BACKUP_REST_*`) before the web process runs, so only the backup service
can use them.

To keep the repository password in a file:

1. Save the existing repository password and keep a separate copy for recovery.
2. Make it readable only by the container user:
   `chmod 0400 restic_password && sudo chown 10001 restic_password`
   (with rootless Docker, use the UID that 10001 maps to).
3. Mount it read-only on `backup`:
   `- ./restic_password:/run/secrets/restic_password:ro` under `backup.volumes`.
4. Set `RESTIC_PASSWORD_FILE=/run/secrets/restic_password` there and remove
   `RESTIC_PASSWORD` from `.env`.

</details>

## Backup and restore

Administrators manage backups in the app under **Settings → Backup**: the health
of the local and offsite targets, the last restore test, the newest 120 restore
points and the latest requested and scheduled work. Buttons there *request* work; the
`backup` service claims each request and checks it again with its own privileges.

- **What a backup file holds:** by default, a PostgreSQL dump, uploaded files, a
  schema and file-hash manifest, and a security-key bundle in one encrypted dated
  `.tar.age` file of at most 32 GiB and 100,000 attachments. A larger backup
  fails, so installations with more data set `HOUSEHOLD_BACKUP_FORMAT=restic`.
  With that setting, and for a restic REST offsite target, new backups are Restic
  snapshots instead; they are restored in the app or with `restore-check`, not
  downloaded as files.
- **Schedule and retention:** daily at 03:00 in the household zone by default,
  with 7 daily / 4 weekly / 12 monthly local snapshots and a weekly automatic
  restore test.
- **Offsite:** S3-compatible storage (including Garage) and mounted paths store a
  dated encrypted file per copy, which the backup service verifies. Existing
  Restic snapshots remain restorable.
- **Download and recover:** download a local file, or verify an external file to
  prepare its download. **Upload backup file** runs a trial restore and registers
  the verified file before you confirm a live restoration. Upload only backup
  files from installations you trust: restoring a dump runs its SQL.
- **Warnings:** an in-app notice when a backup or offsite copy fails, is overdue
  or has not been restore-tested; the container healthcheck runs
  `household backup-health`, and optional ntfy, webhook or e-mail alerts report
  failures outside the app.

```sh
docker compose run --rm --no-deps backup backup                 # local snapshot
docker compose run --rm --no-deps backup backup --offsite       # plus offsite copy
docker compose run --rm --no-deps backup restore-check latest   # verify without touching live data
```

**Restore verification** restores into a temporary database of its own
(`household_restore_auto_…`) on the same server and then drops it. A killed
process can leave one behind; the next automatic check removes leftovers older
than six hours. An explicit `HOUSEHOLD_RESTORE_DATABASE_URL` target is never
dropped.

**Live restore** is available to administrators after confirming their sign-in
and typing the phrase the page shows (`WIEDERHERSTELLEN <first 8 characters>`),
and to operators with
`docker compose run --rm --no-deps backup restore [--offsite] FULL_SNAPSHOT_ID --confirm "WIEDERHERSTELLEN …"`.
Household first takes a safety backup, fully verifies the snapshot in a staging
database, pauses the app briefly and then switches. Everyone signs in again. The
previous state is kept until an administrator discards it, and
`backup restore-rollback` switches back. Restoring always needs the backup **and**
the `.env`.

See [portable backup files](docs/operations.md#portable-backup-files) for the
Portainer volume change, passphrases, mounted and versioned S3 destinations and
the recovery procedure, plus [live restore](docs/operations.md#live-restore) and
[disaster recovery](docs/operations.md#disaster-recovery).

## Upgrades

```sh
docker compose pull
docker compose up -d
```

If you pinned `HOUSEHOLD_IMAGE` to a digest in `.env`, first replace that digest
with the one of the release you are installing; otherwise these commands keep the
old version. Migrations run automatically at start. They are embedded,
checksum-checked, forward-only and versioned per schema.

- Read the release notes first. Put a copy of the last verified backup aside until the new
  version has proved itself, because Household keeps only the newest of several backups from
  one day: download the file under **Settings → Backup**, or copy the `backups` volume if
  you use Restic snapshots.
- To control updates exactly, pin the image by digest:
  `HOUSEHOLD_IMAGE=ghcr.io/d0linger/household@sha256:…`.
- Update `app` and `backup` together, as the commands above do. They share the lock that
  keeps uploaded files in place while a backup copies them, and an older `backup` beside
  a migrated database makes backups that fail their restore check.
- For incompatible maintenance, follow the
  [upgrade and rollback procedure](docs/operations.md#upgrades-and-rollback): take
  a final backup with the old release, verify it, and migrate a restored copy with
  the candidate first.
- Rollback means restoring the verified pre-upgrade database, uploads and security
  keys, or a compatible forward repair. An older binary against a newer schema
  fails readiness rather than guessing compatibility.
- Installations from before the single `compose.yaml` (several Compose files with
  `.local/secrets`) move their secret values into `.env`; follow
  [the migration steps](docs/installation.md#umstieg-von-einer-älteren-installation-mit-localsecrets).

## Roles and security

| Action | Reader | Editor | Admin |
| --- | :---: | :---: | :---: |
| Read active modules, files and search | ✓ | ✓ | ✓ |
| Write household records | – | ✓ | ✓ |
| Own password, TOTP, sessions and preferences | ✓ | ✓ | ✓ |
| Toggle modules, manage users, request purge | – | – | ✓ (recent sign-in for sensitive actions) |
| Request backups, restore tests and live restores; change the schedule | – | – | ✓ |

Purge, recovery, backup and restore have no HTTP endpoint of their own; only the
owner `backup` service or the operator CLI executes them. Administrators can
require a second factor for administrators and optionally editors under
**Settings → Security**.

- **Accounts:** bcrypt passwords, revocable sessions stored as hashes, TOTP with
  single-use recovery codes, and passkeys.
- **Requests:** CSRF protection on every state change, a restrictive CSP and
  related headers, and durable rate limits in PostgreSQL.
- **History:** financial and stock corrections append new records rather than
  changing posted history. The audit history records actors and before/after
  fields where permitted.
- **Containers:** every container runs without root; `app` and `backup` also use
  a read-only root filesystem with bounded writable paths. The database and
  uploads use separate named volumes.
- **Database:** checksum-checked forward migrations; the runtime role can read
  but not write the migration ledgers.
- **Shared resources:** member-triggered background work (uploads, document
  processing, exports, recurrences, notifications) has per-member or per-kind
  bounds; see [shared resources](docs/security.md#shared-resources-and-background-work).

The [security design](docs/security.md) has the full matrix and limits; report
vulnerabilities privately via [SECURITY.md](SECURITY.md).

## Health and metrics

| Endpoint | Purpose |
| --- | --- |
| `GET /health/live` | The process is alive. |
| `GET /health/ready` | Every expected schema version and dirty flag and read-only migration ledgers for the runtime role (one check at a time, shared for five seconds), plus a passed module contract inspection that finished within the last 30 minutes. That inspection runs in the background at start and then every ten minutes, so the app reports unavailable until its first pass, normally seconds after start. Until then, after a live restore and whenever the latest inspection failed or passed more than 30 minutes ago, the Fuel module answers 503, and its projections, capture proposals and new notifications wait; a reminder stage or Fuel capture request whose 24 hours run out meanwhile is skipped or expires, as during an outage. |
| `GET /metrics` | Prometheus series: requests by route, panics, sign-in protection, workers, database pool and backup state. Hidden unless `HOUSEHOLD_METRICS_TOKEN` is set; send the token in `X-Metrics-Token`, never in the URL. |

`docker compose exec app household healthcheck` probes readiness inside the
container. [Monitoring](docs/monitoring/README.md) lists every series and ships
[example alert rules](docs/monitoring/prometheus-alerts.yml).

## Development and tests

Go **1.27.5**, PostgreSQL **18** and Docker Compose. Node dependencies are only
for browser and documentation tooling; production frontend assets are embedded in
the Go binary, so rebuild the binary or image after changing them.

```powershell
./scripts/verify.ps1 -Integration
./scripts/test-race.ps1
npm ci --ignore-scripts
npm test
npm run test:workflow
```

Database and browser integration tests use a disposable PostgreSQL instance on
`127.0.0.1:55434` and a review server on port `8101`; never point fixtures at real
household data. The [test guide](docs/testing.md) covers browser evidence,
security scanners and resource limits.

Start with [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md) before
changing behaviour. [PRODUCT.md](PRODUCT.md) defines the scope and
[DESIGN.md](DESIGN.md) the visual system. The optional
[design laboratory](design-preview/index.html) is a prototype, separate from the
running app.

### Update a local installation from a checkout

This runs your own build of a branch instead of the published image. Run everything in the
checkout that holds `.env`. Compose names containers and volumes after the folder, so a
checkout under another folder name starts a second, empty installation. A setting exported
in your shell wins over `.env`, so the commands below clear `HOUSEHOLD_IMAGE` there.

Read [Upgrades](#upgrades) first. If the new version needs incompatible maintenance, follow
the procedure named there instead: here the app keeps running after the backup, and a
restore would lose what is saved meanwhile.

**Keep what runs now.** Give the running image a tag of its own, back up with it and prove
that the backup restores:

```sh
running=$(docker inspect --format '{{.Image}}' "$(docker compose ps -q app)") &&
before=household:before-$(date +%Y%m%d)-$(printf %.12s "${running#sha256:}") &&
docker tag "$running" "$before" &&
HOUSEHOLD_IMAGE=$before docker compose run --rm --no-deps backup backup &&
HOUSEHOLD_IMAGE=$before docker compose run --rm --no-deps backup restore-check latest &&
echo "Way back: $before"
```

Go on only if the last line appears. Then put a copy of this backup aside, as described
under [Upgrades](#upgrades).

**Build and start.** Set `HOUSEHOLD_IMAGE=household:local` in `.env`, then:

```sh
unset HOUSEHOLD_IMAGE
docker compose config --images | grep -x household:local &&
git pull --ff-only &&
docker build --target ocr --build-arg HOUSEHOLD_COMMIT=$(git rev-parse HEAD) -t household:local . &&
docker compose up -d &&
docker compose exec app household healthcheck
```

Each `&&` stops at the first command that fails; the first one does while `.env` names
another image. The health check reports the app as unavailable until the migrations and its
first self-check are through; repeat it on its own after a few seconds.

After a failed attempt, repeat only this step. The one before it works with the image that
runs at that moment, and that is the new one as soon as it has started.

**Go back.** Set `HOUSEHOLD_IMAGE` in `.env` to the tag that the first step printed
(`docker image ls household` lists them), then:

```sh
unset HOUSEHOLD_IMAGE
docker compose config --images | grep household:before- &&
docker compose up -d
```

If the pull changed `compose.yaml`, go back to its earlier version as well. Migrations run
at start, and an older image may not accept the newer database. Then you need the backup
too: see [Upgrades](#upgrades).

Database, uploads and backups live in named volumes, and nothing else in `.env` changes. A
page that is already open keeps the old interface until you reload it. "Load now" in the
update notice also renews the parts the browser keeps for offline use.

### CI and releases

| Workflow | What it does |
| --- | --- |
| [Go quality and security](.github/workflows/quality.yml) | Lint, gosec, govulncheck, module verification with a dependency report and migration-history check, unit and PostgreSQL tests, coverage, workflow and secret checks. |
| [Browser and accessibility](.github/workflows/browser.yml) | Real browser checks against a disposable fixture, including the notification matrix. |
| [Shopping extensions and offline privacy](.github/workflows/shopping-extensions.yml) | Shopping extension and offline-privacy checks. |
| [Fuel OCR and real recovery](.github/workflows/fuel-ocr-recovery.yml) | Fuel workflows with OCR sources and a real backup/restore recovery run. |
| [Container and release candidate](.github/workflows/container.yml) | Builds the `ocr` image and inspects the delivered image. |
| [Production promotion policy](.github/workflows/promotion.yml) | Accepts pull requests into `main` only from this repository's `dev` branch. |
| [Production image](.github/workflows/release.yml) | Publishes the scanned image to GHCR as `production`/`latest`. |
| [Scheduled security maintenance](.github/workflows/security-maintenance.yml) | Weekly vulnerability scans. |

The production workflow requires quality, browser, Shopping, Fuel recovery and
container checks on the exact merge commit, then publishes the scanned image. See
[CI and release](docs/release-process.md).

## Documentation

| Topic | Where |
| --- | --- |
| Installation (German, step by step) | [docs/installation.md](docs/installation.md) |
| Operations: backups, restore, upgrades, keys | [docs/operations.md](docs/operations.md) |
| Security model and account recovery | [docs/security.md](docs/security.md) |
| Monitoring | [docs/monitoring/README.md](docs/monitoring/README.md) |
| Architecture and database | [docs/architecture.md](docs/architecture.md), [docs/database.md](docs/database.md) |
| Testing | [docs/testing.md](docs/testing.md) |
| Releases | [docs/release-process.md](docs/release-process.md), [docs/release-notes.md](docs/release-notes.md) |
| Dependencies | The [dependency policy and current audit](docs/dependencies.md) explains what "all dependencies" covers. |
| Implementation ledger | [docs/implementation.md](docs/implementation.md) records executed checks and unresolved limits; it is historical evidence, not installation instructions. |

Module-specific contracts and validation live under [`docs/`](docs/).

## License

MIT, see [LICENSE](LICENSE). Preserve third-party notices when redistributing
images or bundled tools. Dependency versions and license hashes can be inspected
through `cmd/dependency-check`.
