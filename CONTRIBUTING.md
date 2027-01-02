# Contributing to AIs@home

Thanks for helping. AIs@home is experimental and in pilot: things change quickly, and a short
question before a large change saves everyone time. How the pieces fit together:
[docs/architecture.md](docs/architecture.md).

## Ways to contribute

- **Run a node.** A Linux or Windows machine with an NVIDIA GPU of 16 GB or more:
  [what you need](https://aisathome.org/node/), [install on Linux](https://aisathome.org/node/install/),
  [install on Windows](https://aisathome.org/node/windows/). Telling us what worked or failed on
  your card and driver is useful on its own.
- **Report a bug** in [GitHub issues](https://github.com/aisathome/aisathome/issues): what you
  did, what you expected, what happened, and versions (`aisathome-node -version`, OS, GPU,
  driver). For a node, `aisathome-node status` and the last lines of its log help. **Never
  paste node tokens, API keys, or prompts you would not publish.** Security problems go by
  email instead (below).
- **Code and docs.** Bug fixes, tests, docs and the site are welcome as pull requests. For a
  new feature or a change to the protocol, the privacy rules or the routing, open an issue
  first so we can agree on the shape.

## Development setup

| Component | You need | Path |
|---|---|---|
| Gateway, node, protocol, e2e | Go, the version in `go.mod` | `gateway/`, `node/`, `protocol/`, `e2e/` |
| Site | Node.js 22.23.4 or newer | `site/` |
| Harness | Python 3.12 or newer, standard library only (Docker and opencode only for real sessions, not for the tests) | `harness/` |
| Windows node and installer | Windows, Go; Inno Setup 6 for the installer | `node/packaging/windows/` |

A local gateway and node, next to a `llama-server` on port 8000:

```bash
go build -o aisathome-gateway ./gateway/cmd/aisathome-gateway
go build -o aisathome-node ./node/cmd/aisathome-node
./aisathome-gateway -config examples/gateway.json
./aisathome-node -config examples/node.json
curl -H "Authorization: Bearer dev-user-key-change-me" http://localhost:8080/v1/chat/completions \
  -d '{"model":"deep","stream":true,"messages":[{"role":"user","content":"hi"}]}'
```

The site: `cd site && npm ci && npm run dev`.

## Tests

Run what CI runs for the parts you touched:

```bash
gofmt -l .                                    # must print nothing
go vet ./...
# staticcheck as CI runs it: the Linux and Windows builds at once, so code only Windows uses counts as used
printf 'linux: GOOS=linux\nwindows: GOOS=windows\n' | go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -matrix ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
# golangci-lint (.golangci.yml) as CI runs it: only issues on the lines your branch changes, for the
# Linux and the Windows build (some tests are Windows-only). It must be built with the module's Go
# (go.mod), which `go install pkg@version` does not pick by itself: GOTOOLCHAIN says so. Built for
# this machine, then run with GOOS=windows for the Windows build (`GOOS=windows go run` would build a
# Windows binary).
GOTOOLCHAIN=$(go env GOVERSION) GOBIN="$(go env GOPATH)/bin" go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
"$(go env GOPATH)/bin/golangci-lint" run --new-from-merge-base=origin/main ./...
GOOS=windows "$(go env GOPATH)/bin/golangci-lint" run --new-from-merge-base=origin/main ./...
go test -race ./...                           # e2e included (it needs the release tags: git fetch --tags)
./node/packaging/linux/install_test.sh        # the Linux installer
./scripts/node_sh_test.sh                     # the one-line install without an account (site/public/node.sh)
./scripts/bundle_test.sh                      # the prebuilt bundle's packaging
python3 scripts/changelog.py check            # your changelog.d/ fragment

cd harness && python3 -m unittest discover -s tests -t . && \
  uv run --no-project --with-requirements requirements-dev.txt sh -c 'ruff check . && mypy'

cd site && npm ci && npm test && npm run typecheck && \
  P2M_RECORDS=tests/fixtures/prove2me-records-2026-11-27.json BOARDS_FEED=tests/fixtures/boards-feed.json \
  npm run build && npm run check

# the node's setup page and the website's pages in a browser (Playwright; once: playwright install
# chromium), against site/dist built from the tests' fixed records, as CI builds it
(cd site && P2M_RECORDS=tests/fixtures/prove2me-records-2026-11-18.json \
  BOARDS_FEED=tests/fixtures/boards-feed.json npm run build)
cd e2e/browser && uv run --with-requirements requirements.txt pytest
```

The Windows jobs (node tests, the agent as a real service with `llama-server` on the CPU, and the
installer's install, update and uninstall) run in CI on Windows runners;
`.github/workflows/ci.yml` shows how to run them by hand.

A `stress` workflow runs the gateway, e2e and node/pilot tests nightly under load: parallel
processes, `-race`, `-shuffle=on`, `-cpu 1,4`, `-count 3` (once, on a pull request that touches
them). It is not a required check; its failures, with their shuffle seeds, are in the run's summary.
`.github/workflows/stress.yml` shows how to run it by hand.

What we expect of tests:

- **A bug fix comes with a test that fails without the fix.**
- **Tests wait for conditions, not for time.** `internal/testkit` has `Eventually` (wait until a
  condition holds), `Never` (check that one stays false for a while) and `FreePort`. Every budget
  goes through `testkit.D`, which `AISATHOME_TEST_TIMEOUT_SCALE` multiplies (a stress run on a busy
  machine sets it to 4, say). A `time.Sleep` paces what the test itself does, never waits for the
  code under test; `TestSleepRatchet` fails when the module's tests have more of them than before.
  golangci-lint reports each new `time.Sleep` or `time.After` in a test: a select's deadline is
  `testkit.After(d)` (scaled like every budget); one kept on purpose says why on its line
  (`//nolint:forbidigo // paces the client`).
- Logic in the gateway or node gets Go tests; a flow across gateway and node gets an e2e test
  in `e2e/`.
- No test needs a GPU, a network or a real model: the e2e tests use a mock engine, and the
  harness tests use a fake opencode.
- **A test that fails now and then is a bug report**, not something to re-run past: most such
  failures so far were races in the product, not in the test. A failed Go test job lists its
  failures, data races and shuffle seed in the run's summary; `python3 scripts/flake_report.py
  --days 7` lists the tests that failed in CI and which of them look intermittent. The failures
  are reviewed weekly with that script, and one stays open until its cause is fixed.

## Rules the code keeps

- **Hardened, not confidential.** Never claim, in code, docs or UI text, that prompts are
  confidential or not retained on nodes. Never log, store or publish prompts or answers, and
  never add them, user identities or node owners to a public view. The one exception is the
  guards' evidence: a short fragment of a node's answer that a guard stopped or
  flagged, secrets redacted, for admins only and for 14 days (docs/gateway/routing.md, "Guards"). See "Trust boundaries and
  privacy" in [docs/architecture.md](docs/architecture.md).
- **The gateway is generic.** A science project's workflow (what its tasks mean, what comes
  after a result) belongs in the project's own code, not in the gateway; the gateway knows
  projects only from its configuration.
- **Compatibility.** The gateway keeps accepting nodes of the previous release. A change to
  the messages bumps the protocol version and updates `protocol/PROTOCOL.md`.
- **A snapshot is advisory.** State copied out from under a lock (a list of nodes, a node's
  `held`, a record read from the accounts file) may be stale by the time it is used. A decision
  that writes or acts on guarded state re-reads the guarded field under its own lock, where the
  decision is made; checking it earlier and acting later ("check, unlock, act") is the bug behind
  most of our races so far (a hold taken for cleared, a cancelled link applied). Each mutex field
  says what it guards and its lock order (for example `// never taken under g.mu`); a field
  guarded by a lock says which (`// guarded by g.mu`). When something is deliberately read and
  written under different locks, a comment says why that is safe.
- **Public sources.** Code comments and docs cite public sources; a CI lint step checks this.
- Each source file starts with an `SPDX-License-Identifier: Apache-2.0` line.
- A change users or node operators would notice adds a changelog entry, tagged (node),
  (gateway), (site) or (docs), as a small file in `changelog.d/` (for example
  `changelog.d/node-token-redirect.md`; the format is in
  [changelog.d/README.md](changelog.d/README.md)). Do not edit `CHANGELOG.md` itself: entries
  move there at a release, and a pull request that edits its Unreleased section fails the
  `changelog` check.

## Gateway code

New code that needs the accounts, the task queues or the science database takes them as fields of
its own type, as `scienceAPI` does, rather than through the gateway's `g.accounts`, `g.tasks` and
`g.sci`. A new test of the gateway goes in package `gateway_test`, and a test of a package under
`gateway/internal` goes in that package. `TestGatewayRatchets` counts both: the uses of those three
fields and the test files of package `gateway`.

A new gateway feature keeps its state in its own type, with its own lock: in
`gateway/internal/<name>` when it needs none of the gateway's core types (`nodeConn`, `relay`,
`route`, ...), else in its own file in `gateway`. `Gateway` gets at most the one field that holds
it. `TestGatewayRatchets` (`gateway/ratchet_test.go`) fails when package `gateway` gains a file,
when `Gateway` gains fields or methods, or when more files use its lock `mu` or its node map `node`
directly, outside the methods of `routingState`, the type that owns them. It counts the ways around
a method too: a function or another type's method that takes the gateway as a parameter
(`func f(g *Gateway, ...)`), and a struct that holds a `*Gateway`. Each of those reaches all of
`Gateway`; new code asks for the few things it needs through a small interface that `Gateway`
implements, as `scienceAPI` does with `scienceHost` (`gateway/tasks_http.go`). Its numbers go down
with the change that lowers them. A change that has to raise one says why in the pull request: for a
new file, which of the core types it needs.

Every HTTP route is registered through the route table (`gateway/internal/routes`), with its policy:
what a request needs before the handler runs. A form from the site's own pages is `PageForm`, or
`AccountForm` when it needs a signed-in account; the table checks the form, the session and that the
request came from this site, and the handler reads the account with `routes.Account`. A route whose
caller sends a key declares which (`APIKey`, `ProjectKey`, `ConnectorKey`, `Node`), and its handler
checks it. `gateway/routes_test.go` fails when a route that changes state is `Open`, or when an
account-page form does not check its origin, and golangci-lint refuses a route registered on a mux
anywhere else in the gateway.

## Pull requests

1. Fork the repository or create a branch from an up-to-date `main`. One topic per pull
   request.
2. Keep your branch current by rebasing onto `main`, not by merging `main` into it: `main` has
   a linear history.
3. Open the pull request with the template's description (`.github/pull_request_template.md`):
   **Why**, **What changed** and **How it was tested**, plus **Compatibility** and **Follow-ups**
   when they apply, and nothing else. Keep it short (at most 3,000 characters outside the
   template's comments): the details belong in the commits, the docs and the tests, and a
   security change's threat model goes in `docs/` with a link from the description. The
   `pr-body` check (`scripts/pr_body.py`) enforces the sections and the length.
4. **CI must pass.** The required checks are `check` (gofmt, vet, staticcheck, govulncheck, the
   internal-references lint, `go test -race`, the installer and bundle tests, the e2e tests and
   the browser test), `site` (tests, `astro check`, build and `npm run check`) and `pr-body` (the
   description, above). The Windows
   and harness jobs run on every pull request too and should be green.
5. A maintainer reviews and merges, usually with "Rebase and merge". Gateway changes go live
   after a run on a staging gateway; node changes ship with the next tagged release.

## Commit messages

[Conventional commits](https://www.conventionalcommits.org/), short:
`type(scope): what changed`, for example `feat(gateway): live model-call counts for running tasks`
or `fix(harness): checkpoint save, lease deadline, arrow binders`. Types: `feat`, `fix`, `docs`,
`test`, `ci`, `refactor`, `chore`. Scopes: `gateway`, `node`, `site`, `harness`, `e2e`,
`protocol`. A longer body is welcome when the reason is not obvious. No co-author trailers for
tools.

## Licence

The code is Apache-2.0 ([LICENSE](LICENSE)). Contributions you submit are under the same
licence (section 5 of the licence). The name "AIs@home" is not licensed with the code.

## Security

Please do not open a public issue for a security problem. Email
[contact@aisathome.org](mailto:contact@aisathome.org) with "security" in the subject, what you
found and how to reproduce it.

Worth reporting: ways to learn who sent a request, to make the gateway send a node more than
the documented request body, to read another account's data, to get around the guards, the
privacy rules or the limits, or to run code on a node or a harness worker. Not a vulnerability:
a node operator can read the prompts their node serves. That is the documented design
("hardened, not confidential"); ideas that make it harder are welcome as issues.
