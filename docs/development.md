# Development

The reasoning behind docinfer's development configuration: the mise tasks, CI, the release
workflow, the compose harness, the lint configuration, and the tests. The tasks themselves are
listed in the [README](../README.md#development).

## mise

`mise.toml` pins every tool a task runs, marathon's `lint-context` and `lint-references` among
them, and turns off mise's automatic install, so a task never fetches a tool mid-run: a missing
tool is a `mise install` away.

- **Modules.** `GO_MODULES` is the space-separated list of module directories, kept in sync with
  `go.work`'s use list: `.` is the base module, `postgres` the PostgreSQL cache's,
  `cmd/docinfer` the command's, and `acceptance` the acceptance recipes' tools, a module never
  tagged, so their code enters no published module's zip and adds no requirement to one
  ([`acceptance/README.md`](../acceptance/README.md)).
- **The live tier's DSN.** `DOCINFER_DSN` names the compose harness's PostgreSQL, whose port
  follows `DOCINFER_POSTGRES_PORT` as `compose/postgres.yml`'s does. Each test creates and drops
  its own database on it.
- **The check** runs the step scripts under `scripts/check/` in turn. The Go step, `go.sh`, runs
  every module with `GOWORK=off`, as a consumer resolves it, through its gates: build, vet,
  gofmt, fix, tidy, test, and lint. Vet, fix, and lint take the `integration` build tag, so the
  integration tiers are checked without running. The sqlint step, `sqlint.sh`, runs from the
  postgres module's directory, because sqlint is that module's tool, and resolves the engine
  `sqlint.toml` names through the module's own requirements. Both steps stop the check at their
  first failure. The lints step, `lints.sh`, runs every lint before it fails on any: shellcheck
  over every tracked shell script and file task, a parse of every tracked Python script with
  Python's `ast`, which writes no bytecode, `lint-context`, `lint-references`, and
  `scripts/lint-secrets.sh`. A lint missing from PATH fails the check, naming `mise install`.
  `mise.toml` pins shellcheck and Python for the two script lints, which cover the acceptance
  recipes' scripts. `lint-secrets` checks `fnox.toml` with no key ([Secrets](#secrets)).
- **Tasks and the agent profile.** A one-line task is inline in `mise.toml`; each multi-line task
  is a file task under `mise-tasks/`. The agent's tasks are file tasks under `.agent/mise-tasks/`,
  which mise loads only under `MISE_ENV=agent`, through `mise.agent.toml`, the agent profile and
  the repository's only mise profile. `.claude/settings.json` sets `MISE_ENV=agent`, so an agent
  has a person's tasks and its own, and a person, with no profile set, has only theirs. CI runs
  the check without the profile. Each agent task runs one part of the check: `check:go`,
  `check:sqlint`, and `check:lints` one step each, and `test`, `vet`, and `lint` one gate of the
  Go step each, in every module. The agent keeps its state in `.agent/state/`, which git ignores.
- **`build`** writes the docinfer command, and only it, into the git-ignored `bin/`. The
  acceptance recipes build their own tools from the checkout ([Workspace](#workspace)), so
  `build` leaves them out.
- **`test:integration`** runs each module's `integration/` package, where one exists, against the
  endpoints go-ai's tier's variables name, which pass through from the caller's environment:
  `AI_EMBEDDING_BASE_URL`, which every scenario needs, `AI_VISION_BASE_URL`,
  `AI_TRANSCRIPTION_BASE_URL` (route mode), `AI_AUDIO_BASE_URL` (chat mode), and `AI_AGENT_BASE_URL`
  (extraction), each an API root including `/v1`, and `AI_TOKENIZE_BASE_URL`, the root an embedding
  endpoint serves `tokenize` at, such as `http://localhost:8000`, which every scenario counts tokens
  through, or through `AI_EMBEDDING_BASE_URL` when it is unset. Each role may add `AI_<ROLE>_TOKEN`,
  a bearer token, and `AI_<ROLE>_HEADER`, one or more `Name: value` lines; unset, none is sent, and
  no failing scenario prints a token or header value. `AI_<ROLE>_MODEL` names the model of an
  endpoint that lists more than one. A scenario whose variable is unset skips, naming it, so with
  none set the run skips whole and passes. It runs verbose, so the log lists each scenario passed or
  skipped, and it never starts a server. It fills an unset `AI_<ROLE>_TOKEN` from the committed
  `fnox.toml` ([Secrets](#secrets)). [`integration/doc.go`](../integration/doc.go) tells each
  scenario in full. `cmd/docinfer`'s tier runs the built command over the embedding, vision,
  transcription or audio, and agent roles, extracting on the agent role with `--extract`, as
  [`cmd/docinfer/integration/doc.go`](../cmd/docinfer/integration/doc.go) tells.
- **`integration:postgres`** starts the compose harness's PostgreSQL alone, runs the postgres
  module's integration suite, and stops the service whether the suite passes or fails, printing
  its log on a failure. **`integration`** runs every provider's live tier one module at a time,
  continuing past a failure; the postgres module has the only one.

## Currency

`mise run currency` and `mise run upgrade` run `scripts/currency.sh report` and `upgrade`. The
script is a byte-identical copy of
[sqlate's](https://github.com/standards-lab/sqlate/blob/main/scripts/currency.sh), so a fix is made
there and copied here. Both modes scan the same pins:

- the mise tools;
- each module's `go` directive, against the current Go minor, its `toolchain` line, its direct
  requirements, and the module of each `tool` line, such as `postgres`'s sqlint;
- the workflows' action pins, and the image lines of the compose files and workflows;
- each compose Dockerfile's `FROM` tag, and each `ARG <NAME>_VERSION` in it that names a GitHub
  repository's tag.

`report` prints one line for each pin that trails, reads the network, writes nothing, and exits 1
when any it lists is not held. A `toolchain` line always trails, since a module should carry none.

`upgrade` moves every trailing pin but a held one. It moves the mise pins first, so the modules then
move under the Go just pinned. In each module it then removes the `toolchain` line, moves the `go`
directive and the direct and tool requirements, and tidies. Last, it moves the action pins, image
tags, and Dockerfile pins.

The script lists an image's tags with crane, which no CI job installs.

Each line of `mise.toml`'s `HOLDS` is `<item> <pin>: <reason>`, the item named as `report` names
it. `report` shows a held pin with its reason and doesn't count it as trailing, and `upgrade`
skips it.

`.claude/marathon.toml` names `mise run currency` as marathon's currency command; it reads the
network, so CI never runs it.

## Secrets

`fnox.toml` holds docinfer's one development-time secret, `AI_GATEWAY_TOKEN`, the model gateway's
key for the integration tier, encrypted to two recipients: `laptop` and the offline `backup`.
Only `test:integration` is granted it, and the task copies it into `AI_<ROLE>_TOKEN` for each role
whose `AI_<ROLE>_BASE_URL` is set and whose `AI_<ROLE>_TOKEN` is unset. Any OpenAI-compatible
endpoint's API key works in its place, or leave it unset to send no credential.

The [development-secrets
principle](https://github.com/standards-lab/architecture/blob/main/principles/development-secrets.md)
gives the convention and every step, including supplying your own value.

## CI and releases

CI's check job runs on every pull request into main, every push to main, and on demand. It
installs only what the check runs: Go, golangci-lint, marathon's lints, and the jq and yq
`lint-secrets` reads. The integration job runs `mise run integration` on a push to main and on
demand, never on a pull request, below the per-PR rate by design; it installs only Go, docker
being the runner's. No job runs the AI tiers, `test:integration`, whose models are on the
organization's own machines.

The release workflow runs on a pushed tag; nothing in CI tags. A tag is the base module's,
`vX.Y.Z`, or a nested module's, `<module>/vX.Y.Z`: `postgres/vX.Y.Z` or `cmd/docinfer/vX.Y.Z`.
The tag's prefix, empty for the base module, picks the module's own changelog, `CHANGELOG.md` at
the root or `<module>/CHANGELOG.md`, and the release notes are the version's section, headed
`## [vX.Y.Z] - <date>`. A release has no assets: the module proxy
serves the module from the tag, and docinfer builds no system tool.

## The compose harness

`compose.yml` is test-only: PostgreSQL for the postgres module's live tier. Each service builds
from `compose/<service>/Dockerfile`, which pins its image and carries its configuration and health
check, and keeps its data in tmpfs, so every start begins empty.

- **Port.** 5437 by default, so the harness coexists with sqlate's on 5433, blobfs's on 5434,
  go-messaging's on 5435, docproc's on 5436, and a service on 5432. `DOCINFER_POSTGRES_PORT`
  moves it.
- **Credentials.** The user, password, and database are the ones `DOCINFER_DSN` names:
  development values, not secrets.
- **Health.** The service is healthy once the server accepts TCP connections to the app
  database. The probe goes over TCP, not the socket, because the first start's initialization
  runs a temporary server on the socket alone, which would report ready before the real server
  starts.

## Workspace

`go.work` spans the modules in `GO_MODULES`, so a change to the base module is seen by the
postgres, `cmd/docinfer`, and `acceptance` modules, which require it, before it is tagged; the
acceptance recipes build their tools in the workspace, so they measure the checkout. `go.work` and
`go.work.sum` are committed: the repository is multi-module by design, and the committed sum keeps
the check's tree clean.

## Lint configuration

Each module's `.golangci.yml` enables the standard set (errcheck, govet, ineffassign, staticcheck,
unused) plus depguard, which holds the module to its allowed imports, testpackage, which keeps
tests black-box, and nolintlint, which requires each suppression to name its linter and give its
reason. golangci-lint reads the configuration nearest the directory it runs in, so the root's
serves the base module and the postgres, `cmd/docinfer`, and `acceptance` modules each carry
their own, the root's but for depguard's lists.

- Test files are linted with the code they test, so the depguard rules hold them too.
- testpackage's skip regexp is narrowed to `export_test.go`, the one white-box file allowed in a
  package; the root package and `postgres` each have one ([Tests](#tests)).
  `allow-packages` is narrowed from its default, `main`, so a command's tests are black-box too,
  in `main_test`: it names only the empty package name, which no package has, because an empty
  list leaves the default in force.
- depguard's allow entries match by prefix unless they end in `$`, so each module's entries are
  anchored: the module as itself or a package under it, not a sibling such as `docinfer-extra`.
  The longest match wins, so a deny entry overrides an allow entry's prefix.
- The base module depends on nothing but the standard library, docproc, and go-ai, in every Go
  file, tests included; its deny entries keep the postgres and `cmd/docinfer` modules, which
  require the base, out of it.
- The postgres module's production files may import the standard library, docinfer's base
  packages, whose `Cache` it implements, sqlate's packages and its PostgreSQL engine, and pgx v5.
  Its tests add sqlate/postgres's `pgtest`. The deny entries keep the `cmd/docinfer` module out
  despite docinfer's prefix, and the test-support packages, `docinfertest`, `sqltest`, and
  `pgtest`, which import `testing`, out of the production files despite their modules' prefixes.
  `internal/postgrestest` imports `sqltest`, so the tests' rule holds it, not the production
  files'.
- The `cmd/docinfer` module's files may import the standard library, docinfer's base packages,
  docproc's and go-ai's, go-cli-sdk, and go-core's packages. The deny entries keep the postgres
  module out despite docinfer's prefix, and the test-support packages, `docinfertest`, go-ai's
  `aitest`, and go-core's `graphtest`, which import `testing`, out of the production files.

`postgres/sqlint.toml` holds the postgres module's SQL conventions; the base module holds no SQL.
The engine names the native forms a standard-tier file may not use, and the sources name the
pattern catalogs the statements' includes resolve against: sqlate's own. The cache's statements
are named for their operation, keep the delimiter out of comments and literals, and use no native
form in a standard-tier file; a native file is exempt by its tier and carries its port note. Each
migration holds a single statement. The migrations role has no native-forms check: the DDL is
PostgreSQL's, the only engine's.

## Tests

Each package's unit tests sit in its `test/` directory as the external test package
`<pkg>_test`, which drives only the package's exported API, with their fixtures in
`test/testdata/` and their `TestMain`: the root package's in `test/`, and each other package's in
`<pkg>/test/`. The postgres module's integration-tagged suites sit in `postgres/test/` too. The
two integration packages stay at their modules' roots: the base module's `integration/`, over
live endpoints, and `cmd/docinfer/integration/`, over the built command.

Two packages keep tests beside their source, because only a test file in a package's directory
sees its `export_test.go`:

- The root package's `export_test.go` exports the clock hook, `SetClock`, and two probes,
  `OnWait` and `OnSlotWait`. The tests that use them sit beside it, with a `TestMain` of their
  own.
- `postgres`'s `export_test.go` exports `NewUnchecked`, which skips `New`'s check of the pgx
  driver, so a test runs the cache over sqlate's scripted driver, checks the statements `Get` and
  `Put` send, and injects database errors. Its tests sit beside it.

The fixtures a package's two test packages share sit in a module-internal package:
`internal/pipelinetest` for the root package's, `postgres/internal/postgrestest` for
`postgres`'s. A test that reads another package's fixtures names them through a helper that
resolves from the module's root and fails on a missing file, as `cmd/docinfer`'s `app` tests read
`report`'s through `apptest.Testdata`, never through a relative path. `cmd/docinfer`'s integration
suite reads the base module's `integration/testdata`, which its own module's zip lacks, through
`integration.Media`, which skips the test when that directory is absent and fails it when only the
file is missing.

The root package's tests never sleep. A test holds a request at aitest's `Gate`, and sees a
waiter of the claim table, or a request waiting for a `Bounds` slot, through the hooks in
`export_test.go`; an extraction's progress is coalesced by a clock the test steps per text delta.
Every wait a test makes on a job is bounded by `pipelinetest.Failsafe`, as aitest's `Gate.Await`
bounds its own: a stall is a finding, so a wait that runs out fails the test rather than hang it.
`job`'s tests order a job's steps the same way, holding its index record, a content put, or an
embedding until the test lets it go, each hold bounded by their own `failsafe`.

Every test package's `TestMain` sets `time.Local` to Asia/Kolkata, whose offset is never zero, so
a time the code leaves unconverted to UTC reads differently from one it converts; `time/tzdata`
loads the zone without the host's zoneinfo.

The golden keys pin `Key`'s form under `docinfer.Version`, which names their file. Rewrite them
with `go test ./test -run TestGoldenKeys -update` only with a new `Version`, never to make a
changed key pass under the old one: a changed key misses every result held under the old, and a
key of the old form over a new shape decodes wrong. A capability's new request version adds its
identities' golden keys beside the old ones, whose keys stay as they were.

The golden corpus of chunks, `chunk/test/testdata/chunks-v<Version>.json`, pins how texts are cut
under `chunk.Version`. Rewrite it with `go test ./chunk/test -run TestGoldenCorpus -update` only
with a new `chunk.Version`, never to make a changed cut pass under the old one: docinfer's Profile
reports the version, so chunks cut differently under the same version would be taken for the old.

`postgres`'s golden test pins every released migration as `Migrations` returns it: its name, the
SHA-256 of its up and down texts, the files' bodies without their `--|` header, and whether it runs
in a transaction, which that header carries. A released migration never changes: a new migration
adds a row, and a changed row is a breaking change to the schema's version line.
