---
description: How the server image, the Go SDK and the npm package are released.
---

# Releasing

How OpenOutbox's pieces are released: the Docker image, the Go SDK and the npm package. It is for maintainers. Each piece has its own version and its own tag.

| Piece | Tag | Workflow |
|---|---|---|
| Server (Docker image) | `vX.Y.Z` | `release-image.yml` |
| Go SDK, module `github.com/kodbrew/openoutbox/sdk/openoutbox` | `sdk/openoutbox/vX.Y.Z` | `release-go.yml` |
| TypeScript SDK, npm package `@openoutbox/node` | `sdk-ts-vX.Y.Z` | `release-npm.yml` |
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

Go versions a module in a subdirectory with a tag that starts with the directory path:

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

1. Set `version` in `sdk/ts/package.json` (and the lockfile, with `npm install --package-lock-only`), commit, and merge.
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

From then on every release is a tag. The stub stays at 0.2.0 and is not published again.

## Documentation

`.github/workflows/docs.yml` builds the site and deploys it to GitHub Pages when a `v*` tag is pushed; pull requests that touch `docs/` only build it, so a dead link shows up before the release. It is switched off until the repository variable `PAGES_ENABLED` is `true`.

## Checklist

1. `make lint` and `make test` pass; CI is green.
2. Move the `unreleased` section of `CHANGELOG.md` to the release date, and write the release notes in
   `.github/release-notes/X.Y.Z.md`; paste them into the GitHub release with the image digest filled in.
3. Server: tag `vX.Y.Z`.
4. Go SDK: tag `sdk/openoutbox/vX.Y.Z` if the SDK changed.
5. npm: bump `sdk/ts/package.json`, tag `sdk-ts-vX.Y.Z` if the TypeScript SDK changed.
6. Check that the docs describe any new behaviour, and that the SDK READMEs match the code.
