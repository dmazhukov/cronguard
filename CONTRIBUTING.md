# Contributing to CronGuard

Thanks for your interest in improving CronGuard.

## Getting started

```bash
git clone https://github.com/dmazhukov/cronguard.git
cd cronguard
make test        # runs unit + envtest
```

For the full setup — pre-commit hooks, branching strategy, release process — see [docs/development.md](docs/development.md).

## Workflow

1. Open an issue for significant changes before you start coding.
2. Fork, branch, implement.
3. Add or update tests.
4. Run `make lint test`.
5. Submit a PR with a clear description.

## Code style

- Linters and formatters: `make lint`; `bin/golangci-lint run --fix` fixes the formatting.
- Keep files focused on one responsibility.
- Keep comments minimal — only explain why, not what.

## Testing philosophy

- Pure logic (schedule, history) uses stdlib `testing` with table-driven cases.
- Controller behaviour uses Ginkgo + Gomega: the fake client (`rig_test.go`) by
  default, `envtest` only for what needs a real API server or the manager.

## Reporting security issues

See [SECURITY.md](SECURITY.md) — do not open public issues for vulnerabilities.
