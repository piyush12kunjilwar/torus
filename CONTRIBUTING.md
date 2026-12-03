# Contributing to torus

Thanks for helping. Bug reports, new GPU SKU bounds, parser fixes for odd
`nvidia-smi` or nccl-tests output, and docs are all welcome. For anything
bigger than a small fix, please open an issue first so we can agree on the
approach before you write the code.

By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md).
Report security problems privately as described in [SECURITY.md](SECURITY.md),
not in public issues.

## Development

You need Go (the version in `go.mod`) and `make`. The CLI builds without cgo,
so you can develop on macOS or Linux; running benchmarks needs a Linux host
with NVIDIA GPUs.

```sh
make test          # go test ./...
make lint          # go vet + gofmt; CI also runs golangci-lint (.golangci.yml)
make build         # bin/torus for your platform
make build-linux   # static linux/amd64 and linux/arm64 binaries in bin/
```

Parsers are tested against captured real output in `testdata/` directories.
If you fix a parsing bug, please add the output that triggered it (with
serials, UUIDs and MACs replaced) as a new test case.

To try a change on a GPU host without publishing anything:

```sh
torus bench --json > payload.json
```

## Pull requests

- **Titles follow [Conventional Commits](https://www.conventionalcommits.org/)**:
  `feat: ...`, `fix: ...`, `docs: ...`, `chore: ...`, `refactor: ...`,
  `test: ...`, `ci: ...`. Add `!` for a breaking change (`feat!: ...`). PRs
  are squash-merged, and [release-please](https://github.com/googleapis/release-please)
  reads these titles to pick the next version and write the changelog, so
  the title matters more than the individual commits.
- Keep PRs focused. Run `make test lint` before pushing.
- Every commit needs a DCO sign-off (below).

## Developer Certificate of Origin

torus uses the [Developer Certificate of Origin](https://developercertificate.org/)
(DCO) instead of a contributor license agreement. Adding a sign-off to a
commit certifies that you wrote the change, or otherwise have the right to
submit it under the project's Apache-2.0 license. It is a line at the end
of the commit message with your real name and email:

```
Signed-off-by: Jane Doe <jane@example.com>
```

`git commit -s` adds it for you. To fix the last commit, run
`git commit --amend -s`; for a whole branch, run
`git rebase --signoff main`. A DCO check runs on every PR.

## Adding a GPU SKU bound

The server rejects results that beat physics: a result's bus bandwidth must
be at most 1.05× the theoretical bound for its SKU and link
(see [docs/design.md](docs/design.md#trust-optional-auth-and-anti-spam)).
Those bounds live in a plain data file, `pkg/plausibility/data/skus.yaml`,
so adding a GPU is a data-only PR:

1. Add an entry keyed by the normalized SKU name the CLI reports (the
   `sku` field in `torus inventory`, e.g. `H200-SXM`). If the CLI normalizes
   your GPU wrongly, fix `normalizeSKU` in `internal/collect` too.
2. Fill in the PCI device ID(s), memory size, NVLink generation and link
   count, and per-direction NVLink bandwidth.
3. Link the vendor datasheet for every number in the PR description.
4. If you can, attach a `torus bench --json` payload from real hardware
   and add it under `testdata/payloads/`.

## Changing the submission schema

The wire format in `pkg/schema/v1alpha1` is versioned like a Kubernetes API.

- **Within `v1alpha1`, changes must be additive:** new optional fields
  (with `omitempty`) only. Don't rename, remove or change the type or meaning
  of an existing field; old clients keep submitting the old shape for years.
- **Breaking changes need a new version package** (e.g. `pkg/schema/v1alpha2`
  with `apiVersion: torus.hyperbolic.ai/v1alpha2`). The server keeps
  accepting the old version and converts it.
- Update [`api/openapi.yaml`](api/openapi.yaml) and
  [`docs/schema.md`](docs/schema.md) in the same PR.
- Anything that changes how identity digests are computed is a breaking
  change: it changes every host's identity.

## License

Contributions are licensed under [Apache-2.0](LICENSE).
