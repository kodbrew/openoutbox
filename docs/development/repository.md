---
description: How the GitHub repository is protected and set up for outside contributions.
---

# Repository settings

How the GitHub repository is protected and set up for outside contributions. It is for maintainers, and for contributors who want to know what a pull request goes through. OpenConsentry uses the same setup.

## The default branch (`master`)

A ruleset (`master`) applies to the default branch:

| Rule | Setting |
|---|---|
| Changes | Only through a pull request; direct pushes, force pushes and deletion are blocked |
| Merge method | Squash only |
| Approvals | 1, from the code owner (`.github/CODEOWNERS`), given after the last push. A new push dismisses earlier approvals |
| Conversations | All review threads must be resolved |
| Status checks | Must pass, and the branch must be up to date with `master` |
| Signed commits | Required. Squash merges made on GitHub are signed by GitHub |
| Bypass | Repository admins, only through a pull request. That is how the maintainer merges their own pull requests, since GitHub does not allow approving your own |

The required status check is `CI result`, which fails when any CI job fails (Go lint and tests, govulncheck and staticcheck, the TypeScript and Kotlin SDKs, the admin UI, the secret scan). The workflow audit becomes required once it has passed on `master`.

Merged branches are deleted automatically.

## Release tags

A second ruleset (`release tags`) covers `v*`, `sdk/**` and `sdk-*`. Only admins can create these tags, and nobody can move or delete them. Each tag starts its release workflow: `v*` the image, `sdk/openoutbox/v*` the Go SDK, `sdk-ts-v*` the npm package and `sdk-kotlin-v*` the Kotlin SDK. See [Releasing](/development/releasing/) and [Migrations and upgrading](/operations/upgrading/).

The publishing jobs run in GitHub environments that accept only their own refs:

| Environment | Accepts | Used by |
|---|---|---|
| `ghcr` | tags `v*` | `release-image.yml` (the server image) |
| `npm` | tags `sdk-ts-v*`, and `master` for a manual rerun of a failed release | `release-npm.yml` (`@openoutbox/node`) |
| `maven` | tags `sdk-kotlin-v*` (create it before the first Kotlin release) | `release-maven.yml` (`com.kodbrew:openoutbox`) |

There is no required reviewer on the environments: the admin-only tags are the gate. npm publishing uses trusted publishing (OIDC) and the image is pushed with the workflow's own token, so no long-lived registry token is stored for them. Maven Central has no trusted publishing, so the `maven` environment holds a Central Portal token and the signing key, given only to the upload step. The Go SDK release needs no secret.

## GitHub Actions

- The default workflow token is read-only. Each job asks for the permissions it needs.
- Actions must be pinned to a full commit SHA.
- Pull requests from forks run only after a maintainer approves the run, for every outside contributor.
- `persist-credentials: false` on every checkout.

## Checks

| Check | Workflow | What it does |
|---|---|---|
| Go (lint, test) | `ci.yml` | Generated code current for the server and the Go SDK, the SDK's `go.mod` tidy, `make lint`, `make test`, `make build` |
| Go vulnerabilities and staticcheck | `ci.yml` | `make security`; govulncheck fails only on a vulnerability the code calls |
| TypeScript SDK | `ci.yml` | Tests and build of `sdk/ts` (`@openoutbox/node`) |
| Kotlin SDK | `ci.yml` | Gradle wrapper check, build and unit tests of `sdk/kotlin` (`com.kodbrew:openoutbox`), then its integration tests against a server built from the same commit |
| Admin UI | `ci.yml` | Type check, tests and build of `web/`, and the server binary with it embedded |
| Admin UI layout | `ci.yml` | Every page and dialog in Chromium from 360 px to 1440 px, with the API mocked: nothing sticks out of the screen, is cut, or is too small to tap |
| Secret scan (gitleaks) | `ci.yml` | Scans the commits of a pull request or push, and the full history weekly |
| CI result | `ci.yml` | The one required check: fails when any job above failed |
| Workflow audit (zizmor) | `security.yml` | Audits the workflows when they change, and weekly |
| CodeQL | default setup | Go and JavaScript/TypeScript code scanning |
| OpenSSF Scorecard | `scorecard.yml` | Weekly supply-chain score; the badge is in the README |

## Security features

- Secret scanning with push protection. Scanning for generic (non-provider) patterns needs a paid GitHub plan; gitleaks covers that in CI.
- Private vulnerability reporting, see [SECURITY.md](https://github.com/kodbrew/openoutbox/blob/master/SECURITY.md).
- Dependabot security updates, plus weekly version updates (`.github/dependabot.yml`).
- Code scanning alerts from CodeQL and Scorecard.

## Contributions

- Issue forms for bugs and feature requests. Questions go to [Discussions](https://github.com/kodbrew/openoutbox/discussions), security reports to a private advisory.
- A pull request template with a checklist.
- Labels `good first issue` and `help wanted`.
- Contributors agree to the [CLA](https://github.com/kodbrew/openoutbox/blob/master/CLA.md) once, by a pull request comment; the `CLA` workflow (`.github/workflows/cla.yml`) checks it on every pull request. See [CONTRIBUTING.md](https://github.com/kodbrew/openoutbox/blob/master/CONTRIBUTING.md).

Who maintains, reviews and releases: [MAINTAINERS.md](https://github.com/kodbrew/openoutbox/blob/master/MAINTAINERS.md).
