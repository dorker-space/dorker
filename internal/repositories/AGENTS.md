# Repository conventions

Follow the project-root instructions. These rules add repository-specific guidance.

- Keep each SQL statement complete and self-contained. Declare it as an unexported,
  operation-specific raw-string constant immediately above the method that executes
  it, or locally inside that method for short statements.
- Keep multiple queries for one operation together immediately above that method.
  Do not collect queries at the top of the file, scatter them into unrelated files,
  or compose them from shared column lists or SQL fragments. Do not reuse a query
  merely because it resembles another operation's query.
- List selected and returned columns explicitly; avoid `SELECT *`, `alias.*`, and
  `RETURNING *`. Aggregate expressions such as `COUNT(*)` are fine.
- Format long projections, insert column lists, and corresponding values one per
  line. Use consistent aliases and separate SQL clauses. Comment on why surprising
  predicates or SQL constructs exist, not on obvious syntax.
- Bind data values through SQL parameters; never interpolate them. Prefer named
  parameters and repository-local structs with `db` tags for large writes. Use
  sqlx binding/rebinding for PostgreSQL rather than hand-maintained argument positions.
- Share row/domain mapping, sanitation, defaults, and driver conversions—not query
  fragments. Keep parameter binding, execution, transaction boundaries, and result
  mapping inside repository methods; keep their complete SQL immediately adjacent.
- Prefer modest SQL duplication over query-text abstractions. When callers need the
  same operation, reuse the repository method rather than rebuilding its query.
- Protect shared semantics (soft deletion, isolation, version filtering, etc.) with
  behavioral tests across the relevant methods, not just SQL-string assertions.
- Agree on an approach before introducing genuinely dynamic SQL or query builders.
  Preserve existing behavior unless a behavior change is explicitly requested.
