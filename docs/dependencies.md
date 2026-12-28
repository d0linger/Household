# Dependency and image updates

Household pins production dependencies and images so a release can be rebuilt and reviewed. Check the versions that are **declared and actually used**; the Go module graph also lists modules mentioned only by dependencies' `go.mod` files. Those graph entries do not become Household runtime dependencies merely by appearing in `go list -m all`.

## Dependency audit and pgx security update on 28 December 2026

| Surface | Result |
| --- | --- |
| Go modules | Of the declared modules, only `github.com/jackc/pgx/v5` had an update. It moves from 5.13.0 to 5.14.1, and `go mod tidy` raises the indirect `github.com/jackc/puddle/v2` from 2.2.3 to 2.2.4. govulncheck 1.11.0 reports no vulnerability with either version. |
| npm | `npm outdated` reports no update, and `npm audit` reports no vulnerability. |
| GitHub Actions | All eight external actions are pinned to the commit of their latest release. |
| CI tools | golangci-lint 2.16.0, gosec 2.31.0, govulncheck 1.11.0 and Trivy 0.77.0 are the latest releases. |
| Images | `alpine:3.25` and `postgres:18-alpine` (PostgreSQL 18.7) are pinned to the digests the tags name today. The builder moves from `golang:1.27.5-alpine3.24` to `golang:1.27.5-alpine3.25`, so both stages use the same Alpine release. The build is static (`CGO_ENABLED=0`), so the builder's Alpine release does not reach the runtime image. |
| Open PRs and alerts | No open pull request and no open Dependabot alert. |

pgx 5.14.0 and 5.14.1 fix four advisories:
- **Not reachable from Household:** GHSA-xj8m-whmx-jxhc and GHSA-m6r9-8553-h4xj affect only the non-default simple protocol, and Household uses the default extended protocol. GHSA-6h54-xp68-7vc5 affects `CopyFrom`, which Household does not call.
- **May affect operators:** GHSA-w722-7wvf-5whx. With `sslmode=verify-ca` and no root certificate, pgx now also checks the server's host name, as `verify-full` does. A database URL in that form fails to connect if the host does not match the server certificate. Configure the server's root certificate (`sslrootcert`) to keep checking only the certificate authority.

Other changes in 5.14 do not affect Household:
- It loads no types with `LoadTypes`.
- It sets no notice handlers.
- It scans no PostgreSQL interval into `time.Duration`.
- Its pool health-check period is one minute, which is a valid value.

## Alpine 3.25 and restic 0.20

PR #63 moved the runtime image to Alpine 3.25, which updates restic from 0.18.1 to 0.20.0. The section below, from 23 December, made that change wait for a cross-version repository check in both directions, and for the backup rehearsal as a CI job.

The cross-version check ran on 28 December, at restic level, with the commands and arguments Household uses (`init`, `backup --json --host household --tag household`, `check --read-data`, `snapshots --json`, `forget --group-by '' --keep-daily … --prune`, `restore`, offsite `init --copy-chunker-params` and `copy`, offsite `check --read-data-subset`). It used task-owned volumes and the two local images: `household:local` (7929a3c, the released image: Alpine 3.24.4, restic 0.18.1) and an image built from the PR #63 tree (Alpine 3.25.1, restic 0.20.0). Each restore was compared file by file with its source, and all compared equal:
1. restic 0.18.1 created the local repository, backed up, passed `check --read-data`, and created and copied the offsite repository.
2. restic 0.20.0 read the old repository, passed `check --read-data`, restored the 0.18.1 snapshot, backed up, and pruned the 0.18.1 snapshot away. It then passed `check --read-data` again, restored its own snapshot and copied it offsite.
3. restic 0.18.1, the rollback direction, read the repository pruned by 0.20.0. It passed `check --read-data`, restored the 0.20.0 snapshot and passed the offsite check. It also backed up and pruned there, then passed the check and the restore.
4. restic 0.20.0 passed the check and the restore of that snapshot, and the full offsite check.

So an upgraded installation reads its existing repositories, and an image rollback reads what the new image wrote. The condition of a backup rehearsal CI job is **not met**: the rehearsal still runs only manually (it passed on the Alpine 3.25 image before the merge of PR #63).

Since restic 0.19, a missing top-level backup source and a failed `forget` exit with code 3. Household treats every non-zero restic exit as a failure, except code 10, which means a missing repository. Both cases therefore still fail the backup, as they did before.

## CI tool update on 26 December 2026

The CI tools that Dependabot does not track moved to their latest releases:

| Tool | Change | Check before the change |
| --- | --- | --- |
| golangci-lint | 2.15.0 → 2.16.0 (`quality.yml`) | Both versions report 0 issues on the same tree, with the default tags and with `integration,testtools`. |
| gosec | 2.30.0 → 2.31.0 (`quality.yml`) | Both versions exit 0 with the CI flags. |
| govulncheck | 1.9.0 → 1.11.0 (`quality.yml`, `security-maintenance.yml`) | Both versions report no vulnerabilities. |
| Trivy | 0.76.2 → 0.77.0 (`container.yml`) | The pinned SHA-256 `c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6` of `trivy_0.77.0_Linux-64bit.tar.gz` matches the digest GitHub lists for the release asset. Both versions, run with the CI flags on the release candidate image of dd2bd25 on 24 December, exit 0. |

The Go tools ran in the Go 1.27.5 builder image with the module cache and no network, on the tree of the follow-up branch before this change. The pull request's own CI runs the new versions on the final tree.

## Security update on 23 December 2026

The scheduled security maintenance on `main` failed on 15 and 21 December. The production image published on 2 December was built with Go 1.27.4 and `golang.org/x/net` 0.63.0. govulncheck found six standard-library vulnerabilities that Household calls, all fixed in Go 1.27.5:

| Advisory | Package | Example call path in Household |
| --- | --- | --- |
| GO-2026-7037 | `net/http` | Form parsing of the sign-in page (`web.Server.login`), so it is reachable before sign-in; also attachment uploads. |
| GO-2026-7038 | `encoding/json` | Decoding stored records and the fuel export. |
| GO-2026-7039 | `mime/multipart` | Multipart upload parsing (`web.require`). |
| GO-2026-7049 | `net/http` | Outgoing requests of the meter feed and the update check. |
| GO-2026-7051 | `net/http`, `golang.org/x/net` | Outgoing requests of the meter feed and the update check. |
| GO-2026-7052 | `net/http` HTTP/2, `golang.org/x/net` | The HTTP/2 server and client code. |

GO-2026-7051 and GO-2026-7052 also affect `golang.org/x/net` before 0.64.0. The update:

| Surface | Change |
| --- | --- |
| Go toolchain | `go 1.27.5` in `go.mod`; the builder image was `golang:1.27.5-alpine3.24` (since 28 December `golang:1.27.5-alpine3.25`), pinned to its registry digest. CI derives its Go version from `go.mod`, and `check-workflows` requires the builder to match. |
| Go modules | `golang.org/x/net` 0.65.0, `golang.org/x/crypto` 0.62.0, `golang.org/x/text` 0.45.0 and `filippo.io/age` 1.4.0. `go mod tidy` raised the indirect `golang.org/x/sys` to 0.51.0, and `go.sum` now records `golang.org/x/term` 0.49.0, which `golang.org/x/crypto` requires. |
| age 1.4.0 | Household encrypts portable archives with age's scrypt recipient at work factor 17. Files written by 1.3.2 decrypt with 1.4.0, and files written by 1.4.0 decrypt with 1.3.2. Both versions write the same `age-encryption.org/v1` scrypt header. Existing archives stay readable, and an older image can still read new archives after a rollback. |
| Node tooling | `playwright` 1.66.1 and `@axe-core/playwright` 4.14.1, both development-only. |
| GitHub Actions | `actions/setup-node` 7.2.0, pinned to its commit SHA in every workflow. |
| Runtime base | The runtime stayed on `alpine:3.24` and still ran `apk upgrade` at build time. PR #63 later moved it to `alpine:3.25` (see "Alpine 3.25 and restic 0.20"). |

### Why Alpine 3.25 waited (23 December)

Dependabot PR #38 (Alpine 3.25) also changes the backup tools:
- restic moves from 0.18.1 to 0.20.0. Since restic 0.19, a missing top-level backup source and a failed `forget` exit with code 3.
- The PostgreSQL client and Tesseract are updated.

The backup rehearsal passed against a 3.25 image. It does not show that restic 0.20 reads a repository written by 0.18.1, or that a rollback can read back. The base image change therefore ships separately, together with:
- the rehearsal as a CI job;
- a cross-version repository check in both directions.

## Audit on 16 November 2026

| Surface | Result |
| --- | --- |
| `go.mod` | 24 declared modules; `go list -m -u -json all` reports no available update for any of them. |
| Go package imports | 23 external modules are used by the inspected application/internal package tree; none has an available update. |
| npm lockfile | `npm outdated --json` reports no update. Node packages are development-only. |
| Base images | `golang:1.27.4-alpine3.24`, `alpine:3.24` and `postgres:18-alpine` resolve to the pinned manifest digests in the Dockerfiles and Compose definitions. |
| Go CI tools | Latest module queries match the pinned golangci-lint 2.15.0, gosec 2.30.0 and govulncheck 1.9.0. |
| Trivy | CI pins 0.76.2 and the SHA-256 of its official Linux archive. The PR #18 push and pull-request container checks both passed with this pin. |
| GitHub Actions | All eight distinct external actions match their upstream latest release tags, and every pinned SHA matches the corresponding tag. Dependabot checks updates against `dev` each Monday. |

The full Go module graph contains 229 entries, 148 of which show a newer release. These are not declared in Household's `go.mod` and none is imported by the checked package tree. Upgrading them as a blanket `go get -u all` would add unneeded dependencies or change version selection without a consumer. If a future feature imports one, review its version and license at that point. This is why “all dependencies” means declared/used dependencies and intentionally pinned build tools, not every transitive graph entry.

## Repeat the audit

```powershell
. ./.local/project-go.ps1
go list -m -u -json all
npm outdated --json
npm audit --audit-level=high
go mod verify
```

Dependabot does not see the CI tools that the workflows install by version: golangci-lint, gosec, govulncheck, actionlint and gitleaks (`go install module@version`) and Trivy (release archive with a pinned SHA-256). Compare each with `go list -m module@latest` or its release page during the audit, and change a version in every workflow that installs the tool; for Trivy, change the version and checksum together.

Check Docker manifest digests with `docker buildx imagetools inspect`, and compare every CI service image to its fixture guard before changing a pin. For scanner archives, pin the release version and published SHA-256 together. Run the affected Go/Node/Compose checks, the actual container scanner and browser suite, then promote through a checked `dev` → `main` PR. Record genuine results in [the implementation ledger](implementation.md); a release page or a dependency PR is not execution evidence.

Dependency updates follow [the release process](release-process.md). Keep old PostgreSQL/uploads volumes and security keys through an image upgrade; a new image digest does not migrate data by itself.
