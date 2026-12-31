# Contributing to Felis

This guide covers the verification commands and code style expected across Felis (`cmd/`, `internal/`, `panel/src/`). Follow these conventions on new features and bug fixes so the codebase stays straightforward to read and review.

---

## 1. Verification Before Committing

Run the relevant checks for every change:

- **Go (`cmd/`, `internal/`)**:
  - `gofmt -l cmd/ internal/` (must be empty)
  - `go vet ./...`
  - `staticcheck ./...`
  - `go test -race -count=1 ./...`
  - `go test -race -tags pgint -count=1 ./internal/pgint/` (against PostgreSQL 13 and 18)
- **Web Panel (`panel/`)**:
  - `npm run typecheck`
  - `npm run lint` (`--max-warnings 0`)
  - `npm test`
- **Shell Scripts**:
  - `shellcheck -S warning` on every `*.sh`
- **Plugins (`plugins/`)**:
  - `bash plugins/test.sh`

---

## 2. Go Code Style (`cmd/`, `internal/`)

### Straight-Line Control Flow
- Keep the happy path left-aligned with explicit `if err != nil { return ... }` early returns.
- Keep control-flow nesting shallow (as a rule of thumb, extract a helper before nesting past 3–4 levels of `if`/`for`/`switch`).
- Avoid hidden DSLs, callback pyramids, or clever abstractions that obscure execution order.

### Stateless Helpers vs. Service Methods
- Do **not** attach stateless helper logic (parsing, formatting, validation, script rendering, or Kubernetes object construction that does not use receiver dependencies such as DB, K8s client, config, or clock) as methods on service, handler, or reconciler structs (`*API`, `*Reconciler`, `*nodeExecutor`, etc.). Write them as package-level free functions so their dependencies are explicit and they are easy to unit-test.
- Keep methods on service/handler/reconciler structs as thin I/O orchestrators.
- Value-type domain methods (e.g., `cfg.Validate()`, `status.IsTerminal()`, `String()`) remain idiomatic Go.

### Function Granularity
- Split long, multi-phase, or heavily branching functions into cohesive phase helpers with clear names when the control flow becomes hard to scan.
- **Do not split mechanically by line count**: Keep short single-lock concurrency primitives, declarative Kubernetes object builders, and flat linear `if err != nil` shells (such as straightforward CLI entrypoints or HTTP handlers) intact rather than fragmenting them into one-off wrappers.

### Typed Enums & Fail-Closed Switches
- Represent finite states, roles, reasons, and actions with typed constants/enums.
- Use explicit `switch` statements with fail-closed `default` branches (return an explicit error or safe refusal rather than silently falling through).

### Performance, Signals & Cleanup
- **Short-circuit before heavy I/O**: Check caps, limits, and cheap metadata guards *before* opening files/archives or issuing network/DB calls.
- **Scoped signal handling**: Register `signal.NotifyContext` only on paths that actually pass `ctx` into cancellable I/O. Do not catch `SIGTERM` around synchronous local work that ignores `ctx`.
- **Resource cleanup**: Preserve `defer` scope and close/cleanup ordering when extracting helpers; never leak open handles or goroutines on error paths.

### Comments
- Write concise, single-sentence comments **only** for non-obvious constraints, concurrency invariants, security boundaries, or protocol quirks. Do not narrate what the code already says.

---

## 3. Web Panel Style (`panel/src/` — React & TypeScript)

### State & Pure Logic Separation
- Use direct React state (`useState`, `useMemo`, `useEffect`) and place pure domain logic (sorting, filtering, validation, formatting, payload mapping) in sibling `*.utils.ts` files.
- Do **not** introduce black-box JSON-Schema form engines over standard forms.

### Component Boundaries & Dialog Lifecycle
- Split large pages and components along real UI boundaries (toolbar, table/row items, cards, dialogs) into sibling modules; avoid letting a single component file grow past ~350–400 lines or packing an entire page into one function.
- **Keep dialogs mounted at top level**: Never gate `<Dialog />` or confirmation controllers behind `!data.loading` or transient polling state, or periodic background refreshes will unmount open dialogs mid-interaction.
- Leave generated and pure-type files (`lib/openapi.gen.ts`, `lib/types.ts`) untouched by manual style refactors.

### Readable JSX
- **No nested ternaries**:
  - Use a typed `Record<Enum, ViewMeta>` lookup table for homogeneous enum/status branches (labels, badge classes, icons).
  - Extract an early-return subcomponent or helper function for heterogeneous conditional blocks.
- **No compressed `> 180`-character JSX lines**: Wrap attributes, class lists, and conditional blocks cleanly across lines.

### Primitives & Shared Hooks
- Reuse existing thin UI primitives in `components/ui/` (`callout`, `form-field`, `table`, `card`, `dialog`, `button`, `badge`, etc.) and shared hooks in `lib/hooks.ts` (`useAsync`, `usePolling`, etc.) instead of duplicating markup or async boilerplate.

---

## 4. Testing Rules

Felis keeps a test only when it guards one of the following:

1. Paths that delete or overwrite user data: reaping, backups, restores, archives and file editing.
2. Upgrades of a released version that must keep existing data, such as schema migrations.
3. Permission and access checks: a request that must be refused, a credential that must be revoked.
4. Behavior that only a real dependency shows: PostgreSQL (`internal/pgint`), Kubernetes admission (`-tags k8sint`, run by hand against a test cluster) and Velocity (`plugins/test.sh`).
5. Concurrency faults that only appear at run time.

Other changes are verified by the static checks in section 1; changes to installation, upgrades or backups are also tried on a real installation.

- **Prove the test can fail**: Before committing a test, break the logic it guards and confirm the test fails. A test that still passes is not committed.
- **Take expectations from outside the code under test**: Expected values come from the requirement, the reported failure, or an independent source such as a protocol or schema, never from the output of the implementation.
- **Test behavior, not source text**: Never write tests that `grep`/`sed` Go or TypeScript source files for internal identifiers or formatting. Assert runtime behavior, API contracts, rendered output, or CLI stdout/stderr/exit codes.
- **Keep tests intact during pure refactors**: Do not modify existing tests during structural refactors unless removing a brittle source-grep test or adapting an explicitly changed internal signature.
