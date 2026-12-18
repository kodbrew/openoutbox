---
description: How the server image, the Go SDK, the npm package and the Kotlin SDK are released.
---

# Releasing

How OpenOutbox's pieces are released: the Docker image, the Go SDK, the npm package and the Kotlin SDK. It is for maintainers. Each piece has its own version and its own tag.

| Piece | Tag | Workflow |
|---|---|---|
| Server (Docker image) | `vX.Y.Z` | `release-image.yml` |
| Go SDK, module `github.com/kodbrew/openoutbox/sdk/openoutbox` | `sdk/openoutbox/vX.Y.Z` | `release-go.yml` |
| TypeScript SDK, npm package `@openoutbox/node` | `sdk-ts-vX.Y.Z` | `release-npm.yml` |
| Kotlin/JVM SDK, Maven package `com.kodbrew:openoutbox` | `sdk-kotlin-vX.Y.Z` | `release-maven.yml` |
| Documentation site | `vX.Y.Z` (the server tag) | `docs.yml` |

Before any release run `make lint` and `make test`, and make sure CI is green on the commit you are tagging. Only admins can create these tags, and tags cannot be moved or deleted (see [Repository settings](/development/repository/)).

## Docker image

Tag the commit and push the tag:

```sh
git tag v0.2.0
git push origin v0.2.0
```

`.github/workflows/release-image.yml` builds `linux/amd64` and `linux/arm64` images, pushes them to `ghcr.io/kodbrew/openoutbox`, attaches an SBOM and a provenance attestation and signs the digest with cosign (keyless). There is no `latest` tag: deployments pin a version. It is switched off until the repository variable `IMAGE_PUBLISH_ENABLED` is `true`. How to verify an image: [Migrations and upgrading](/operations/upgrading/).

## Go SDK

The Go SDK is its own module, `github.com/kodbrew/openoutbox/sdk/openoutbox`, in the `sdk/openoutbox` directory. It does not import the server's module: its client code is generated into `sdk/openoutbox/internal/gen` from the same proto as the server's `gen/`. `make gen` writes both, and the CI job "Go (lint, test)" regenerates both and fails if either differs from what is committed.

Set `Version` in `sdk/openoutbox/openoutbox.go` to the new version (it is sent in the User-Agent header) and merge
first. Go versions a module in a subdirectory with a tag that starts with the directory path:

```sh
git tag sdk/openoutbox/v0.2.0
git push origin sdk/openoutbox/v0.2.0
```

Users then run `go get github.com/kodbrew/openoutbox/sdk/openoutbox@v0.2.0`, or `@latest`. The tag is the release; there is nothing to upload. `.github/workflows/release-go.yml` runs on tags matching `sdk/openoutbox/v*`. It checks the tag name and that `sdk/openoutbox/go.mod` names the module the tag is for, runs `go vet` and the tests at the tag, asks the Go module proxy (`proxy.golang.org`) for the new version from a throwaway module (with retries) so it is cached at once, and then asks [pkg.go.dev](https://pkg.go.dev/github.com/kodbrew/openoutbox/sdk/openoutbox) to fetch it and checks that the page is there. It needs no secret and no repository variable. To repeat a failed run, choose **Run workflow** and enter the existing tag.

Do not move or delete a tag after the Go proxy has seen it: the proxy keeps the first content it saw for good. If a release is wrong, publish a new version.

Working on the server and the SDK together needs no `go.work` and no `replace` directive, because the two modules share only the proto file. If you ever want a workspace for your editor, create one locally (`go work init . ./sdk/openoutbox`); it is not committed.

The server module must never import `sdk/openoutbox`, not even in a test. Both generated packages register the same proto file name, so a binary that links both panics at start with a duplicate registration.

## npm package

`@openoutbox/node` (`sdk/ts`) is published by `.github/workflows/release-npm.yml` when a tag `sdk-ts-vX.Y.Z` is pushed:

1. Set `version` in `sdk/ts/package.json` (and the lockfile, with `npm install --package-lock-only`) and `VERSION` in
   `sdk/ts/src/index.ts` (a test checks that they match), commit, and merge.
2. Tag and push:

   ```sh
   git tag sdk-ts-v0.2.1
   git push origin sdk-ts-v0.2.1
   ```

The workflow has two jobs.

- **`build`** has a read-only token. It checks that the tag matches the version in `sdk/ts/package.json`, runs `npm ci --ignore-scripts`, the tests and the build, packs the tarball with `npm pack` and uploads it as an artifact.
- **`publish`** is the only job with `id-token: write`, and it runs in the `npm` environment. It does not check out the repository and installs nothing, so no dependency script runs next to the publishing identity. It downloads the tarball and runs `npm publish --provenance --access public --ignore-scripts`. A version that is already on npm is skipped.

Both jobs are switched off until the repository variable `NPM_PUBLISH_ENABLED` is `true`. To repeat a failed run, choose **Run workflow** and enter the existing tag. The workflow file comes from `master`, the code from the tag.

The workflow publishes only `@openoutbox/node`. The stub package `openoutbox` is never part of it.

### First publish (one time, maintainer)

npm trusted publishing (OIDC) can only be set on a package that already exists, and the first publish of a package needs the owner's passkey approval. So both packages are published once by hand, from a clean checkout of the release commit. Trusted publishing applies from the second release on.

Do it after the release pull request is merged and before the tag `sdk-ts-v0.2.0` is pushed, with npm 11.5.1 or
newer (`npm --version`).

1. Check out the release commit and sign in. `npm login` opens the browser, where you approve with your passkey:

   ```sh
   git switch --detach <release commit>
   git status --short                                   # must print nothing
   npm login
   npm whoami                                           # your npm user
   npm org ls openoutbox                                # lists you as owner of the @openoutbox scope
   ```

2. Publish the SDK. Provenance needs the CI identity, so it is off for this one run (the flag overrides
   `publishConfig.provenance` in `package.json`):

   ```sh
   cd sdk/ts
   npm ci --ignore-scripts && npm test && npm run build
   npm pack --dry-run                                   # LICENSE, README.md, dist/index.js, dist/index.d.ts, package.json
   npm publish --access public --provenance=false       # @openoutbox/node@0.2.0
   ```

3. Publish the stub that holds the old name, then deprecate it:

   ```sh
   cd ../npm-stub
   npm publish --access public                          # openoutbox@0.2.0
   npm deprecate openoutbox "Moved to @openoutbox/node"
   ```

   npm asks for the passkey on each publish and on the deprecate: it prints an `Authenticate your account at` link,
   Enter opens it, and you approve in the browser. The stub has no code: importing it throws and its README points to
   `@openoutbox/node`.

4. Check both from the registry:

   ```sh
   npm view @openoutbox/node version                    # 0.2.0
   npm view openoutbox deprecated                       # Moved to @openoutbox/node
   ```

5. On npmjs.com, open the settings of `@openoutbox/node`, and under Trusted Publisher add GitHub Actions with the organization `kodbrew`, the repository `openoutbox`, the workflow filename `release-npm.yml` and the environment `npm`.
6. In the repository settings, create the `npm` environment (accepts tags `sdk-ts-v*` and `master`) and set the variable `NPM_PUBLISH_ENABLED` to `true`.

The tag `sdk-ts-v0.2.0` is pushed as usual. If the workflow is already enabled, it builds and tests the tag and skips
the publish, because 0.2.0 is on npm. 0.2.0 has no provenance; the first version with provenance is the next one.

From then on every release is a tag. The stub is published by hand only when it changes, and deprecated again after
each publish (a new version is not deprecated by itself):

```sh
cd sdk/npm-stub
npm publish --access public                            # openoutbox@0.3.0
npm deprecate openoutbox "Moved to @openoutbox/node"
```

## Kotlin SDK

`com.kodbrew:openoutbox`, the Kotlin/JVM SDK (`sdk/kotlin`, a Gradle project of its own), goes to Maven Central. The
build file sets up publishing with the `com.vanniktech.maven.publish` plugin: sources jar, javadoc jar from Dokka, the
POM (license, SCM, developer), and signing when a signing key is given. Changes go in `sdk/kotlin/CHANGELOG.md`.

To release:

1. Set `version` in `sdk/kotlin/build.gradle.kts` and `OpenOutbox.VERSION` (a test checks that they match), add the
   version to `sdk/kotlin/CHANGELOG.md`, update the
   coordinates in `sdk/kotlin/README.md` and `docs/sending/kotlin-sdk.md` if they changed, and merge.
2. Set the repository variable `MAVEN_PUBLISH_ENABLED` to `true`, just before the release (see "Switched off by
   default" below).
3. Tag the release commit and push the tag (admin only):

   ```sh
   git tag -s sdk-kotlin-v0.1.0 <commit>
   git push origin sdk-kotlin-v0.1.0
   ```

The `release tags` ruleset must cover `refs/tags/sdk-kotlin-v*` before the first tag, so that only admins can create
these tags and nobody can move them. Its `sdk-*` pattern covers them today; check that it still does.

The workflow `.github/workflows/release-maven.yml` runs on tags matching `sdk-kotlin-v*`. It has two jobs.

**`build`** has a read-only token (`contents: read`) and no secret. It:

1. checks that the tag looks like `sdk-kotlin-vX.Y.Z`, and, for a manual run, that the run was started from that tag;
2. checks out the tag (without keeping the checkout credentials) and sets up Java 21;
3. validates the Gradle wrapper (`gradle/actions/wrapper-validation`), so a changed `gradle-wrapper.jar` cannot run;
4. **checks that the tag matches** the `version` in `sdk/kotlin/build.gradle.kts`, and fails otherwise;
5. runs `./gradlew --no-daemon --no-build-cache build test`, the unit tests of the `sdk-kotlin` CI job.

**`publish`** runs after `build`, in the `maven` environment, which holds the four secrets `MAVEN_CENTRAL_USERNAME`,
`MAVEN_CENTRAL_PASSWORD` (a Central Portal user token), `MAVEN_SIGNING_KEY` (the ASCII-armored private key) and
`MAVEN_SIGNING_KEY_PASSWORD`. It checks out the tag again, validates the wrapper and runs
`./gradlew --no-daemon --no-build-cache publishToMavenCentral`. The secrets are given to that one step only, as
`ORG_GRADLE_PROJECT_mavenCentralUsername`, `…Password`, `…signingInMemoryKey` and `…signingInMemoryKeyPassword`; the
step stops first if the user name, the password or the key is empty, because the build file signs only when a key is
given and the Portal would refuse an unsigned upload only after it arrived.

Neither job uses a Gradle cache or the build cache, so a release build never restores anything a branch run saved.

### Publishing on the Central Portal

`publishToMavenCentral` uploads and stops (`USER_MANAGED`). The plugin waits until the Central Portal has validated
the upload (a failed validation fails the job) and prints the deployment id. Then, on
[central.sonatype.com](https://central.sonatype.com/publishing/deployments), signed in with the account that owns the
`com.kodbrew` namespace:

1. Open the deployment. Check that it has `openoutbox` with the POM, the `.module` file, the jar, `-sources.jar`,
   `-javadoc.jar` and an `.asc` signature for each file.
2. Press **Publish**. Or press **Drop** to throw the upload away; nothing has reached Maven Central until **Publish**.

A version on Maven Central can never be changed or deleted. After **Publish** a mistake means a new version.

To repeat a failed run, choose **Run workflow**, pick the tag itself (for example `sdk-kotlin-v0.1.0`) under **Use
workflow from**, and enter the same tag. The `maven` environment accepts only `sdk-kotlin-v*` tags, so a run from
`master` cannot publish; the `build` job stops such a run at once. If a run uploaded a deployment and was then
repeated, drop the extra deployment on the Portal.

### Switched off by default

Both jobs have the condition `vars.MAVEN_PUBLISH_ENABLED == 'true'`. Until the variable is `true`, a pushed tag does
nothing. Before the first release, create the `maven` environment (accepts tags `sdk-kotlin-v*` only) with the four
secrets above.

## Documentation

`.github/workflows/docs.yml` builds the site and deploys it to GitHub Pages when a `v*` tag is pushed; pull requests that touch `docs/` only build it, so a dead link shows up before the release. It is switched off until the repository variable `PAGES_ENABLED` is `true`.

## Checklist

1. `make lint` and `make test` pass; CI is green.
2. Move the `unreleased` section of `CHANGELOG.md` to the release date, and write the release notes in
   `.github/release-notes/X.Y.Z.md`; paste them into the GitHub release with the image digest filled in.
3. Server: tag `vX.Y.Z`.
4. Go SDK: bump `Version` in `sdk/openoutbox/openoutbox.go`, tag `sdk/openoutbox/vX.Y.Z` if the SDK changed.
5. npm: bump `sdk/ts/package.json` and `VERSION` in `sdk/ts/src/index.ts`, tag `sdk-ts-vX.Y.Z` if the TypeScript SDK
   changed.
6. Kotlin: bump `sdk/kotlin/build.gradle.kts`, `OpenOutbox.VERSION` and `sdk/kotlin/CHANGELOG.md`, set
   `MAVEN_PUBLISH_ENABLED` to `true`, tag `sdk-kotlin-vX.Y.Z` if the Kotlin SDK changed, then **Publish** on the
   Central Portal.
7. Check that the docs describe any new behaviour, and that the SDK READMEs match the code.
