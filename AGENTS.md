# Working on Dorker (Go)

Universal guidelines for AI agents and engineers maintaining `dorker-go`.

## Engineering Workflow & Collaboration

1. **`$investigate`**: Read relevant code and task references first; present findings, options, and tradeoffs before changing code.
2. **`$build`**: Collaborate incrementally on core features—implement a small, reviewable slice, keep consequential design choices explicit, and verify behavior together.
3. **`$handoff`**: Full execution for well-specified refactoring or boilerplate tasks with unambiguous acceptance criteria.

### Align Before Implementing

- Before editing files in a subdirectory, read any AGENTS.md files
  between the project root and that directory.
- Read the relevant code and references first. Separate observed existing behavior from intended behavior.
- Surface consequential architectural choices before editing (schema changes, public API contracts, new runtime dependencies, error semantics, state ownership).
- Keep unrelated refactors out of the current task. Inspect `git status` before editing and leave changes reviewable.
- Never claim a test, linter, or integration check passed without running it after the final edit.

---

## Architecture & Package Layout

Keep `internal/` **flat** by layer—avoid deeply nested `domain/` / `infra/` / `use_case/` sub-trees unless explicitly approved:

```text
dorker-go/
├── cmd/api/main.go          # Entry point: load config, configure logger, wire & gracefully shut down server
├── internal/
│   ├── app.go               # Composition root: DB connections, repositories, clients, services, handlers, router & server
│   ├── models/              # Pure domain structs & value types (json tags, no validation or DB tags)
│   ├── repositories/        # Data access (SQL/DB row structs with db tags + ToDomain/FromDomain mappers)
│   ├── clients/             # External API/SDK adapters (OpenAI, TypeSafe) implementing consumer interfaces
│   ├── services/            # Business logic, consumer-defined repository/client/logger interfaces, sentinel errors
│   └── handlers/            # HTTP transport DTOs, request parsing, consumer-defined service interfaces, JSON responses
├── .golangci.yml            # golangci-lint v2 configuration
├── .mockery.yml             # mockery v3 configuration
└── Makefile                 # Common lint, fmt, mock, and test targets
```

### Layer Responsibilities & Boundaries

1. **`internal/models`**
   - Pure domain structs, typed string enums/constants, and `json` tags only.
   - No database (`db:"..."`) tags, no transport validation tags, and no infrastructure imports.

2. **`internal/repositories`**
   - Own SQL queries, transactions, and persistence row structs (`db:"..."` tags).
   - Map explicitly between DB row structs and `internal/models` using `ToDomain` / `FromDomain` (or `mapToDomain` / `mapToDb`). Never leak driver or SQL-specific structs outside `repositories`.
   - Always pass `ctx context.Context` as the first argument (`GetContext`, `SelectContext`, `NamedExecContext`, `ExecContext`) and close `*sql.Rows` / check `rows.Err()`.

3. **`internal/clients`**
   - Own external HTTP/SDK integrations (TypeSafe System One, OpenAI Responses) and map vendor payloads explicitly to/from `internal/models` and consumer interfaces.
   - Never leak vendor SDK request/response structs into `services`, `repositories`, or `handlers`.

4. **`internal/services`**
   - Own application/business logic and orchestrate repositories/external clients.
   - Define interfaces (`Logger`, `*Repository`, external providers) **in the consuming service package** rather than creating separate central interface packages.
   - Prefix types and interfaces by domain inside flat packages (e.g., `ProfileRepository`, `ProfileService`, `ErrProfileNotFound`).

5. **`internal/handlers`**
   - Own HTTP routing, request decoding, input validation, HTTP status mapping, and response serialization.
   - Define HTTP transport DTOs (`Create*Request`, `Update*Request`, `*Response`) locally and convert explicitly to/from `internal/models` (`ToDomain`, `FromDomain`).
   - Define `*Service` interfaces on the handler side (consumer-defined interfaces).

---

## Go Idioms & Conventions

- **Constructor Dependency Injection & Nil Checks**: Every `New*` constructor accepts its dependencies explicitly, checks each for `nil`, and returns `(*T, error)` with package-level sentinel errors (e.g., `var ErrNilLogger = errors.New("logger cannot be nil")`).
- **Sentinel Errors & Error Inspection**: Define typed sentinel errors (`Err*`) per package and check them with `errors.Is` / `errors.As` instead of string matching.
- **Context Propagation**: Pass `ctx context.Context` as the first parameter in every repository, service, and external I/O method (`r.Context()` from HTTP handlers).
- **Structured Logging**: Log via `log/slog` or a small consumer-defined `Logger` interface using structured key-value pairs (never string-interpolated messages).
- **HTTP Server Hardening & Graceful Shutdown**: Always configure `ReadTimeout`, `WriteTimeout`, and `IdleTimeout` on `http.Server`, listen for `os.Interrupt` / `syscall.SIGTERM`, and call `server.Shutdown(ctx)` with a bounded timeout.
- **Vertical Whitespace & Logical Boundaries (`wsl_v5`)**: Separate distinct logical operations with blank lines. Keep an `if` guard cuddled directly beneath the assignment it checks (`err` or value), leave a blank line after closing control blocks (`if`, `for`, `switch`) before starting the next operation, and place a blank line before `return` statements following multi-line blocks.

---

## Testing & Mocking Standards

### Unit Tests
- Place unit tests in `*_test.go` using external test packages (`package services_test`, `package handlers_test`).
- Use `github.com/stretchr/testify/require` for preconditions/fatal assertions and `github.com/stretchr/testify/assert` for state checks.
- Use **mockery v3** (`.mockery.yml` with `template: testify`) to generate mocks into `mocks/` subpackages (`<pkg>/mocks`).
- Instantiate mocks with `mocks.NewMock<Interface>(t)` (automatically registers cleanup assertions) and configure expectations with typed `.EXPECT()` builders.

### Integration Tests
- Gate real-container integration tests with the build tag `//go:build integration`.
- Use `github.com/testcontainers/testcontainers-go` inside `TestMain(m *testing.M)` to start ephemeral dependencies (e.g., PostgreSQL), apply migrations, execute tests, and terminate containers on exit.
- Keep unit test runs (`go test ./...`) fast and Docker-free.

---

## Quality Gates & Verification

Before finishing any task in `dorker-go`, run:

```sh
make mocks   # runs go run github.com/vektra/mockery/v3@v3.9.1
make lint    # pins PATH to $(go env GOROOT)/bin and sets GOTOOLCHAIN=local, so the linter uses the local Go toolchain
make test    # runs go test -v ./...
go test -tags=integration -run=^$ ./...   # verify integration tests compile
```

Run `make test-integration` (`go test -tags=integration -v ./...`) when Docker is available and repository/integration behavior changed.
