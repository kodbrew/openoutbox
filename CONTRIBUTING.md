# Contributing to OpenOutbox

Thanks for helping. Pull requests are welcome.

- Bug fixes and small changes can go straight to a pull request.
- For a new feature, a change in behaviour, a new configuration variable or an API change, open an issue first so we
  can agree on the approach before you write the code.
- Security problems: do not open a public issue. Follow [SECURITY.md](SECURITY.md).
- Questions: ask in [Discussions](https://github.com/kodbrew/openoutbox/discussions).
- First contribution: issues labelled
  [`good first issue`](https://github.com/kodbrew/openoutbox/labels/good%20first%20issue) are small and well
  described; [`help wanted`](https://github.com/kodbrew/openoutbox/labels/help%20wanted) marks work we would welcome
  help with.

## Build and test

You need Go (the version in `go.mod`), Docker (for the integration tests), and GNU make.

```sh
make tools   # installs the pinned code generators (buf, protoc-gen-go, protoc-gen-connect-go) into ./bin
make gen     # buf lint + regenerates gen/ from proto/; commit the result when you change a .proto file
make lint    # gofmt check, go vet, buf lint
make test    # go test -race ./...
make build   # static binary in bin/openoutbox
```

The tests that need PostgreSQL start a `postgres:18-alpine` container through Docker. To use a database you already
run instead, set `OPENOUTBOX_TEST_DATABASE_URL` (for example
`postgres://openoutbox:secret@localhost:5432/openoutbox_test?sslmode=disable`). The tests never call AWS.

Further checks: `make vulncheck` (govulncheck) and `make security` (govulncheck and staticcheck; CI runs it).

The Go SDK in `sdk/openoutbox` is a separate Go module with its own generated client (`sdk/openoutbox/internal/gen`). `make gen` writes it together with the server's `gen/`, and `make test` and `make lint` cover it. The two modules share only the proto file, so no `go.work` or `replace` is needed.

The TypeScript SDK is in `sdk/ts` (npm package `@openoutbox/node`): `npm ci && npm test && npm run build`.

The Kotlin/JVM SDK is in `sdk/kotlin` (Maven package `com.kodbrew:openoutbox`, Java 11 or newer): `./gradlew build test`.

The admin UI is in `web/` (Node 24): `make web` type-checks, tests and builds it. Every page must also work on a phone.
`cd web && npm run test:layout` opens each page and its dialogs in Chromium, from 360 px to 1440 px wide, with the API
mocked in the browser, and fails when something sticks out of the screen, is cut or is too small to tap (once before:
`npx playwright install --only-shell chromium`). A new route or API call needs an entry in `web/e2e/pages.ts` or
`web/e2e/mock.ts`; the test says which one is missing. An entry also names the columns of the page's tables, the one with
the row's state, and texts the page must show. `OO_E2E_BROWSER=webkit` runs the same test in
WebKit. Tables use `web/src/components/table.tsx`, which turns rows into cards when there is no room for columns.

The documentation site is in `docs/` (VitePress): `cd docs && npm ci && npm run dev`, and `npm run build` checks it for
dead links. The diagrams are Vue components in `docs/.vitepress/theme/diagrams`; after changing one that the README
shows, run `npm run build && npm run readme-diagrams` to update the README's SVG files.

To run the whole service locally, see `compose.yaml` (it starts PostgreSQL and OpenOutbox with the `log` sender, which
sends nothing).

## Code style

- Go code is formatted with `gofmt` and must pass `go vet` (`make lint`). Keep `staticcheck` clean.
- Changes need tests. A bug fix comes with a test that fails without it.
- Database changes are new migration files in `deploy/migrations` (goose); never edit a migration that has been
  released.
- API changes go into `proto/openoutbox/v1` and must stay backward compatible (`make breaking` checks this with buf).
- Logs are one JSON line per event with an `event` field. Never log a token secret, mail content or a full address.
- Keep comments and docs in plain, short English.

## Commits and pull requests

- Use [Conventional Commits](https://www.conventionalcommits.org/) style subjects: `feat(smtp): ...`, `fix(api): ...`,
  `docs: ...`, `chore: ...`. Mark breaking changes with `!` (`refactor!: ...`) and explain them in the body.
- Keep a commit to one logical change, and say in the body why the change is needed.
- Before your first pull request is merged, agree to the [Contributor License Agreement](CLA.md) (see below).
- CI (generated code current, lint, tests, build, govulncheck and staticcheck, the TypeScript SDK, the admin UI, secret scan) must
  pass before a pull request is merged, and the maintainer reviews every pull request (see
  [MAINTAINERS.md](MAINTAINERS.md) and the
  [repository settings](https://kodbrew.github.io/openoutbox/development/repository/)).

## Contributor License Agreement (CLA)

You keep the copyright in your work. By agreeing to the [Kodbrew Individual CLA](CLA.md) you give Kodbrew a license to
use, change and relicense your contribution under any terms, commercial ones included, and a patent license for it,
and you confirm you have the right to contribute it.

To agree, post this comment on the pull request, exactly:

```text
I have read the Kodbrew CLA and I agree to it.
```

The **CLA** check finds the comment and turns green. You agree once: the check also accepts an agreement posted on an
earlier pull request in any `kodbrew` repository. Every commit author on the pull request must agree; a commit whose
author email is not linked to a GitHub account cannot be checked, so link that email or rewrite the commit. If your
employer owns what you write, your employer signs the [Corporate CLA](CLA-corporate.md) first. Questions go to
opensource@kodbrew.com.

## Licenses

The server is licensed under the GNU AGPL v3.0 (`LICENSE`). The Go and TypeScript SDKs (`sdk/openoutbox`, `sdk/ts`) are
licensed under the Apache License 2.0. Your contribution is released under the license of the part you change, and licensed to Kodbrew under the CLA.

## Code of Conduct

This project follows the [Contributor Covenant 2.1](CODE_OF_CONDUCT.md). Report unacceptable behaviour to
opensource@kodbrew.com.
