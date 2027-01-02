# Development guide

## Pre-commit hooks

We use [pre-commit](https://pre-commit.com/) to catch lint, format, and basic
sanity issues before they hit CI.

### Setup

```bash
pip install pre-commit       # or `brew install pre-commit`
pre-commit install           # installs the git hook
pre-commit run --all-files   # one-time bulk pass to verify everything is clean
```

After `pre-commit install`, the configured hooks run automatically on each
`git commit`. To bypass (rarely): `git commit --no-verify`.

Hooks: `.pre-commit-config.yaml`. They need `helm`, `yq`, `promtool` and
`gitleaks` on `$PATH`; on macOS, `brew install helm yq prometheus gitleaks`.

## Dependency updates

Dependabot opens weekly PRs against `main` every Monday at 07:00 MSK for:

- Go modules (two groups: `kubernetes` = `k8s.io/*` **and** `sigs.k8s.io/*`
  together, because controller-runtime composes with client-go and moving one
  without the other does not build; `observability` = prometheus + ginkgo/gomega;
  the long tail ungrouped)
- GitHub Actions, all in one group
- Docker base image (`Dockerfile`)

Dependabot does not see versions inside `run:` and `with:`, the Makefile or the
pre-commit config. Twice a year, after a Go minor release, review what this prints:

```bash
grep -rnE 'VERSION( \?)?=|version: |@v[0-9.]+$|rev: |CRDs-catalog/' .github/workflows Makefile .pre-commit-config.yaml
```

Auto-merge can be enabled per-PR via `gh pr merge --rebase --auto` after CI
passes. Branch protection on `main` requires eight checks — `lint`, `test`,
`build`, `vuln`, `analyze (go)`, `manifests-clean` (which also runs
`make verify-crd-sync`), `chart-lint` and `gitleaks` — so a Dependabot PR
cannot merge if it breaks anything. `e2e` and `prometheus-rules` run on every
PR but are not required.

CI, e2e, CodeQL and Scorecard also run on a schedule against `main`, where a
new vulnerability or a toolchain change can break them with no PR open.
`Published image` scans the latest release every week: red means release a
patch. When one of them fails, `.github/workflows/main-failure-issue.yml` opens
an issue labelled `ci-failure` (one per workflow, later failures add comments)
and closes it on the workflow's next success. GitHub says it disables schedules
after 60 days without activity; here, with Dependabot pushing branches, they kept
running through 70 days without a commit on `main`, so after a long pause check
`gh workflow list --all` and bring back what is off with `gh workflow enable`.

## Local make targets

```bash
make manifests           # regen CRDs/RBAC from kubebuilder markers
make sync-crd            # copy the regenerated CRD into charts/cronguard/crds/
make verify-crd-sync     # CI gate: both CRD copies identical
make sync-rules          # regen config/prometheus/rules.yaml from the chart
make generate            # regen DeepCopy
make fmt vet
make lint                # golangci-lint
make test                # unit + envtest, writes cover.out
make build               # bin/manager
make docker-build IMG=cronguard:dev
make run                 # run against current kube-context
make e2e                 # kind-based end-to-end test
make install             # kubectl apply CRD
make deploy IMG=...      # apply manager Deployment
make undeploy
```

## Branching strategy

Trunk-based: `main` is the single long-lived branch. Feature branches are
short-lived (`feat/*`, `fix/*`, `chore/*`, `ci/*`, `docs/*`). All merges go
through pull requests with rebase-only merging — no squash, no merge commits.
Branch protection enforces linear history.

## Commit messages

[Conventional Commits](https://www.conventionalcommits.org/). Scope is
encouraged for multi-package work:

```
feat(controller): emit events on SLO transitions
fix(metrics): handle nil EndTime for failed Jobs
docs(runbooks): real content for ScheduleMissed
chore(ci): bump golangci-lint-action to v7
```

## Releases

Tags follow [SemVer](https://semver.org/). Pre-1.0 (`0.x.y`) tolerates breaking
CRD changes at minor versions; the CHANGELOG calls them out.

To cut a release:

1. Update `CHANGELOG.md` (move `Unreleased` to a versioned block).
2. In `charts/cronguard/Chart.yaml` bump `version` and `appVersion`, and rewrite
   `artifacthub.io/changes`: Artifact Hub's changelog shows nothing else.
3. PR with the changelog/version bump.
4. After merge, tag the commit on `main` (the merge gave it a new SHA) and push:
   ```bash
   git switch main && git pull --ff-only
   git tag -a v0.X.Y -m "..."
   git push origin v0.X.Y
   ```
5. The release workflow handles the rest: GitHub Release with assets, multi-arch
   image push to ghcr.io, Helm chart push to OCI + GitHub Pages.
