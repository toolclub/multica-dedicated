# Plaza browser verification

Use a disposable local deployment and its database. These tests create temporary
users and workspaces through `TestApiClient`, seed historical execution records,
and delete only their own fixture IDs. They never dispatch a model or contact
GitLab. The original smoke test mocks the catalog only for the install-form UI;
the V2 registry and persisted-history tests use real HTTP APIs.

Required environment:

- `DATABASE_URL`: the same database used by the target backend.
- `NEXT_PUBLIC_API_URL` and `FRONTEND_ORIGIN`: target API and frontend.
- `PLAZA_E2E_ALLOW_DATABASE_FIXTURES=1`: explicit fixture authorization.
- `MULTICA_DEV_VERIFICATION_CODE`: match the backend; explicitly empty when the
  backend uses generated email codes, to prevent the checkout `.env` overriding it.
- `PLAYWRIGHT_CHANNEL=chrome` when using installed Chrome.
- `PLAZA_TEST_OUTPUT`: a private evidence directory, separate for each run.

Run via `node --env-file=<private-env-file> node_modules/@playwright/test/cli.js
test --config server/internal/seeyon/agents/e2e/playwright.config.ts`.

The standard backend permits five email-code requests per minute. Registry uses
three logins, history two, and smoke one. Run `--grep 'real workspace registry'`,
then `--grep 'persisted failed'`; wait for the rate-limit window before
`--grep 'authenticated plaza'`. Each invocation should have its own output
directory because Playwright clears that directory before running. Do not change
production authentication limits to run these tests.

History fixtures use an offline runtime and already-failed tasks. They verify
saved steps, attempt selection, refresh, private history access, and no extra
task dispatch; they do not establish successful real-agent execution.
