# Releasing and deploying torus

Two artifacts ship from this repo, and both deploy without anyone touching
a cluster:

| Artifact | Where | Built by |
|---|---|---|
| `torus` CLI | GitHub release assets `torus_linux_amd64`, `torus_linux_arm64`, `checksums.txt`, `checksums.txt.sigstore.json`, `install.sh` | `release.yaml` (goreleaser) |
| `torus-server` image | `ghcr.io/hyperboliclabs/torus-server` | `image.yaml` (main), `release.yaml` (tags) |

## The flow

```
PR (conventional title) ── CI ──> merge to main
   │
   ├─ image.yaml:    torus-server:sha-<7> + :main ─> deploy.yaml ─> forge-infra
   │                 forge/envs/staging/torus newTag=sha-<7> ─> Argo CD ─> staging
   │
   └─ release-please.yaml: opens/updates the Release PR (CHANGELOG + version)

merge the Release PR  (this is the prod gate)
   └─ release-please: tag vX.Y.Z + DRAFT GitHub release
        └─ release.yaml (on refs/tags/vX.Y.Z)
             cli:     goreleaser -> binaries + checksums.txt, cosign keyless
                      -> checksums.txt.sigstore.json, provenance attestation,
                      upload to the draft
             image:   torus-server:vX.Y.Z + :X.Y.Z (amd64+arm64), cosign
                      signed, provenance attestation
             publish: draft -> public (releases/latest moves only now)
             deploy:  forge-infra forge/envs/prod/torus newTag=vX.Y.Z
                      -> Argo CD -> prod
```

- **Staging** runs the newest main build. **Prod** runs the newest release.
  Nothing else promotes; no Kargo.
- **Versioning** is release-please `go` type from 0.1.0: `feat:` bumps the
  minor (pre-1.0), `fix:`/`perf:` the patch, `!`/`BREAKING CHANGE` the
  major once at 1.0. `chore:`/`docs:`/`ci:`/`test:`/`refactor:` release
  nothing. PR titles are checked by `pr-title.yaml`; squash-merge only.
- **The rollout mechanism** is a commit, not a controller: `deploy.yaml`
  mints an hb-forge-bot token and pushes a one-line `newTag` change to
  forge-infra `main` (the App is a bypass actor on forge-infra's ruleset,
  the same path other automation uses). The Argo CD Applications
  `torus-staging` and `torus` track `main` with auto-sync, so the change
  is live within Argo's poll interval (about 3 minutes). Git is the record
  of what runs where. Argo CD Image Updater was retired in forge-infra
  (docs/kargo-migration.md, PR H) and is deliberately not used.
- **Signing identity**: every signature is made by
  `https://github.com/HyperbolicLabs/torus/.github/workflows/release.yaml@refs/tags/vX.Y.Z`
  with issuer `https://token.actions.githubusercontent.com`. `install.sh`
  verifies the checksums bundle against exactly that. To verify the image:
  `cosign verify ghcr.io/hyperboliclabs/torus-server:vX.Y.Z --certificate-identity-regexp '^https://github.com/HyperbolicLabs/torus/\.github/workflows/release\.yaml@refs/tags/' --certificate-oidc-issuer https://token.actions.githubusercontent.com`
  (main images are signed by `image.yaml@refs/heads/main`), or
  `gh attestation verify oci://ghcr.io/hyperboliclabs/torus-server:vX.Y.Z -R HyperbolicLabs/torus`.

## Operating it

- **Roll back prod**: revert the `chore(torus): deploy torus-server vX.Y.Z
  to prod` commit in forge-infra. Prod never moves backwards on its own
  (re-running an old release is a no-op for the deploy step), so the next
  release moves it forward again. Database migrations must therefore stay
  backward compatible with the previous release.
- **Pin staging**: edit `forge/envs/staging/torus/kustomization.yaml` by
  hand; the next main build moves it again.
- **Re-run a failed release**: re-run the failed jobs, or
  `gh workflow run release.yaml --ref vX.Y.Z`. Every step is idempotent.
  Never publish the draft by hand; `publish` does that once the assets and
  the image both exist.
- **Deploy by hand**: `gh workflow run deploy.yaml -f environment=staging -f tag=sha-abc1234`.
- **Local**: `make image` (server image), `make image BINARY=torus`,
  `make snapshot` (unsigned CLI assets in `dist/`).

## Out-of-band setup (once)

1. **GitHub repo** `HyperbolicLabs/torus`, public, Apache-2.0, default
   branch `main`. Settings: squash merge only, "default to PR title" for the
   squash commit message, allow auto-merge off (the Release PR is the prod
   gate). Branch ruleset on `main`: require PRs and the checks `gate` (CI)
   and `conventional-title`, `conventional-body` (PR Title).
   Actions: "Read and write permissions" is not needed (workflows declare
   their own `permissions:`), but "Allow GitHub Actions to create and
   approve pull requests" must be ON for release-please's GITHUB_TOKEN
   fallback.
2. **hb-forge-bot** (the org GitHub App forge and benchmarking_app use):
   add `torus` to its installation's repository access
   (org settings -> GitHub Apps -> hb-forge-bot -> Configure), and make the
   secrets `RELEASE_APP_ID` and `RELEASE_APP_PRIVATE_KEY` (same values as
   forge) available to this repo (org secret scoped to it, or repo
   secrets). It must already be installed on `forge-infra` (it is). Without
   them: builds and releases still work, Release PRs need a close/reopen to
   run CI, and `deploy.yaml` logs "deploy skipped" instead of rolling out.
3. **GHCR**: after the first `image.yaml` run creates
   `ghcr.io/hyperboliclabs/torus-server`, set the package visibility to
   **Public** and link it to the repo (package settings -> "Manage Actions
   access": torus, role Write). The clusters also mount `ghcr-pull-secret`,
   so a private package still pulls; public is for users.
4. **AWS Secrets Manager** (account 143493808030, us-west-2), JSON with one
   key `pepper` (64 random bytes, base64; generate each independently,
   e.g. `openssl rand -base64 64 | tr -d '\n'`):
   - `forge/torus-pepper` (prod)
   - `forge/torus-pepper-staging` (staging)
   Never copy one to the other and never rotate casually: the pepper keys
   every published hardware identity.
5. **forge-infra** (branch `zach/torus`): Applications `torus` and
   `torus-staging`, `forge/base/torus`, both overlays, the cert SANs
   `torus.hyperbolic.ai` (forge/base/gateway/certificate.yaml) and
   `torus.staging.hyperbolic.ai` (forge/envs/staging/gateway/gateway.yaml),
   and Terraform: the `torus` destination in the forge AppProject
   (terraform/environments/prod/argocd.tf), the ESO allowlist entries for
   the two pepper secrets (prod/secrets.tf, staging/eso.tf), and the CNPG
   backup roles + Pod Identity associations (`forge-cnpg-backup-torus-{prod,staging}`,
   ServiceAccounts `torus-db`/`torus-db-restore` in namespace `torus`;
   prod/torus.tf, staging/torus.tf). Merge it after the first torus release
   exists (both overlays start at `v0.1.0`) and after tofu-apply has run,
   or expect ImagePullBackOff / a project-destination error until then.
6. **DNS and TLS**: nothing manual. external-dns publishes
   `torus.hyperbolic.ai` and `torus.staging.hyperbolic.ai` from the
   HTTPRoutes onto the shared forge-gateway load balancers, and
   cert-manager re-issues the shared certificates with the new SANs
   (Let's Encrypt DNS-01). Check: `kubectl -n forge-system get certificate`.
7. **No Image Updater credentials** are needed; the only credential is
   hb-forge-bot (step 2).
