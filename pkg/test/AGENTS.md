# Test Utilities Package Agent Guide

## Scope
- Provides shared testing helpers: assertions, suites, env management, and matchers used across packages.
- Abstracts Docker-based integration environments and context matchers.

## Key directories
- `assert/` - custom testify extensions and convenience helpers.
- `env/` - spin up local stacks (e.g., Redis, DynamoDB, Localstack) for integration tests.
- `matcher/` - gomock/testify matchers (context, time, slices).
- `suite/` - base suites for integration/functional tests with setup/teardown hooks.

## Common tasks
- Add matcher: extend `matcher/` and update README/examples so developers know when to use it.
- Enhance env providers: modify `env/` to support new services; document required Docker images.
- Update base suites: extend `suite/` when tests need new lifecycle hooks (fixtures, tracing, etc.).

## Testing
- `go test ./pkg/test/...` must stay green; it is cheap to run and catches regressions fast.
- When env changes require Docker, run targeted integration suites (e.g., `go test -tags integration,fixtures ./test/...`).

For a MySQL image that starts as a non-root user, set `TEST_COMPONENTS_MYSQL_DEFAULT_TMPFS_0_UID` and `TEST_COMPONENTS_MYSQL_DEFAULT_TMPFS_0_GID` to the numeric IDs of the MySQL process in the image. The local Docker runner uses these settings for `/var/lib/mysql` with mode `0700`. Replace `DEFAULT` with the configured component name for a named MySQL component.

## Common matchers
```go
import "github.com/justtrackio/gosoline/pkg/test/matcher"

// Match any context
mock.EXPECT().Method(matcher.Context).Return(nil)

// Match specific time
mock.EXPECT().Method(matcher.Time(expectedTime)).Return(nil)
```

## Suite pattern
```go
import "github.com/justtrackio/gosoline/pkg/test/suite"

type MySuite struct {
    suite.Suite
}

func (s *MySuite) SetupSuite() {
    // Start containers, load fixtures
}

func (s *MySuite) TearDownSuite() {
    // Stop containers
}

func TestMySuite(t *testing.T) {
    suite.Run(t, new(MySuite))
}
```

## Test helpers
Use `suite.WithAppOptions(...)` to configure applications under test with application options, such as
`application.WithLoggerContextFieldsMessageEncoder` for global logger context propagation through stream messages.

Use `Env().LoadAdditionalFixtureSets(...)` to load more fixtures into initialized resources during a test.
Unlike `LoadFixtureSets`, it skips the resource lifecycle, including the purge step.

Use `Env().Mmock(name).AdminAddress()` for direct Mmock admin API calls, such as reading and resetting the request
journal in golden tests. `Address()` remains the base URL for application requests.

| Helper | Purpose |
|--------|---------|
| `assert/` | Testify assertions and SQL table/column checks. |
| `env/` | Container-backed test environments and dependency configuration. |
| `matcher/` | Testify mock argument matching for `context.Context`. |
| `suite/` | Application and integration test suites, fixtures, and lifecycle hooks. |

## Tips
- Keep helper APIs backward compatible—every package imports `pkg/test`.
- Avoid leaking goroutines from env helpers; always shut down containers in `TearDownSuite`.
- Document new env variables or required binaries in this file so other agents can reproduce setups.
