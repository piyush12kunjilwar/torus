# torus — design (v0.1, 2026-12-02)

torus is an open-source CLI and results service for GPU interconnect
benchmarks. Anyone runs one command on a GPU host; it runs NVIDIA nccl-tests,
collects a privacy-preserving hardware inventory, and publishes the result to a
public page hosted by Hyperbolic. The service is free.

```sh
curl -fsSL https://torus.hyperbolic.ai/install.sh | sh -s -- bench
```

## Goals

- **v1:** one command → NCCL results on a public page, filterable by SKU
  (H100, H200, B200, B300, GB300, RTX PRO 6000…), with optional CPU/memory.
- Results attach to **component → host → fabric** identities that are layered
  like container image layers, so hardware can be tracked as it moves between
  hosts, fabrics and providers.
- **Auth is optional.** Anonymous users get real value; signing up lifts limits
  and earns trust badges.
- Later: a provider API (ComputeSDK-style adapters) that measures VM spin-up
  time and then runs `torus bench`.

Non-goals for v1: provider adapters, attestation, pricing.

## CLI

| Command | What it does |
|---|---|
| `torus bench` | runs the default suite (NCCL in v1) and submits |
| `torus bench nccl [flags]` | explicit suite; `--ui`, `--submit`, `--json`, `--output`, `--ops`, `--no-cpu`, `--no-memory`, `--label k=v` |
| `torus inventory` | prints the host inventory JSON (nothing leaves the machine) |
| `torus login` (v1) | optional device-code login; enrolls an ed25519 key |
| `torus verify <id>` (v1) | re-checks a published result's signature offline |

### Multi-node

torus learns **where it is running** and uses the host allocation that
environment has already made; otherwise the hosts are named explicitly.
**torus never scans the network.** Precedence:

1. `--hosts a,b` or `--hostfile f` (OpenMPI format); `--single-node` forces
   a single-node run
2. environment detectors, in order. The first match wins and is recorded as
   `fabric.discovery`.
3. otherwise this host alone

A detector is one small Go type (`cluster.Detector`: `Source()` and
`Detect(ctx, getenv)`). v1 ships a single generic detector, the MPI hostfile
(`OMPI_MCA_orte_default_hostfile`, or `/etc/mpi/hostfile` as written by the
Kubeflow MPI operator). New environments are additive, one detector each:
Forge instance groups (peer metadata), Kubernetes MPIJob, cloud instance
metadata. The same mechanism can later label the provider and region a run
came from.

SSH uses the user's own config and agent, with `--ssh-identity`,
`--ssh-user` and `--ssh-port` passed identically to ssh, scp and `mpirun`'s
launcher (`plm_rsh_args`). Host key checking is never weakened. Flow: copy
torus to each host, collect each host's inventory, reject mixed fleets (GPU count, SKU,
driver), run an intra-node all_reduce baseline on every host in parallel, then
run the collectives with `mpirun` at one rank per GPU. The submission carries
`hosts[]` and a `fabric` digest composed from the host digests. Baselines are
host-scoped runs tagged with `hostDigest`, so a slow fabric can be told apart
from a slow host.

Verified on Forge staging, 2× 8× H200 on RoCE (16 ranks), 2026-12-03:

| op | fabric peak busbw (GB/s) |
|---|---|
| per-host baseline all_reduce | 480.6 / 480.1 |
| all_reduce | 489.3 |
| all_gather | 324.9 |
| reduce_scatter | 351.4 |
| alltoall | 55.9 |
| sendrecv | 34.2 |

The physical host behind the earlier single-node VM showed up with the same
host digest in this new VM. The identity is stable across re-provisioning.

**Plausibility lesson:** the inter-node all_reduce algbw (261 GB/s per node)
exceeds 8× the NIC rate the VM reports (200 Gb/s per port). The reported rate
is not trustworthy inside VMs (SR-IOV functions). Inter-node bounds therefore
come from a curated per-fabric-class table with wide tolerance, and the
reported NIC rate is informational only.

`bench` is the verb and the suite is the noun, so future suites
(`torus bench nvbandwidth`, `torus bench ib`) slot in without new top-level
commands. The CLI never creates VMs. Spin-up timing belongs to the provider
harness (v2), which calls `torus bench` once a VM is ready.

**Language: Go**, built with `CGO_ENABLED=0` (a 6 MB static binary). Inventory
comes from `nvidia-smi -q -x`, sysfs and procfs, not NVML, so there's no
glibc/dlopen coupling. Rust offers nothing extra here: both languages'
NVML bindings dlopen `libnvidia-ml`, and the benchmark itself is the
nccl-tests binary. The GPU ecosystem tooling (device plugin, DCGM exporter,
go-nvtrust) is also Go.

## Repositories

| Repo | Visibility | Contents |
|---|---|---|
| `HyperbolicLabs/torus` | **public**, Apache-2.0, DCO | CLI, schema, server, web page, plausibility checks, SKU spec table, reference kustomize, install.sh |
| `forge-infra` (`forge/base/torus`, `forge/envs/*/torus`, `applicationset/torus*.yaml`) | private | deployment, secrets wiring (pepper), Cloudflare edge rate limits |
| `forge-oidc` (`internal/policy/torus.go`) | private | device-flow login for registered users (Clerk; GitHub via Clerk) |

**The server is open source too, and a standard self-hostable app.**
Production runs the exact public image with nothing Hyperbolic-specific
compiled in or called out to. Abuse control is a deployment concern: rate
limits and reputation sit at the operator's edge (ours: Cloudflare rules in
forge-infra). The server stores no data derived from client IP addresses.
Its integration point for operators is the **admin API** (loopback-only,
see `docs/api-boundary.md`): list, review, hide and delete results. Any
operator's moderation tooling, ours included, builds on that.

Published results are licensed CDLA-Permissive-2.0 (accepted on first submit).

Public repo layout (current prototype in **bold**):

```
cmd/torus/            **CLI**
cmd/torus-server/     API + page + install.sh in one binary
pkg/schema/v1alpha1/  **wire types** → api/schema JSON Schema
internal/collect/     **inventory (nvidia-smi XML, sysfs IB/RoCE, lscpu, meminfo)**
internal/nccl/        **resolve/run/parse nccl-tests**
internal/identity/    **layered digests**; ed25519 signing (v1)
internal/submit/      **HTTP client**
pkg/plausibility/     bounds checks + data/skus.yaml (PR-able)
api/openapi.yaml      source of truth (oapi-codegen)
web/                  server-rendered templates, KaTeX pre-rendered
```

## Identity and lineage ("docker layers for hardware")

1. **Component digest (client side):** `sha256("torus/v1alpha1|<kind>|" + id)`
   for the GPU UUID, NIC node GUID / permanent MAC, board serial, NVSwitch
   serial and DIMM serial. Raw identifiers never leave the host. CPU model is
   an attribute, not an identity.
2. **Public ID (server side):** `kind_ + base32(HMAC(pepper_vN, digest))`.
   NIC MACs and board serials have small search spaces, so an unkeyed hash
   could be brute-forced. The pepper also prevents cross-site linking. The
   pepper lives in KMS; rotating it means a planned re-key migration.
3. **Host digest:** hash of the sorted identity-bearing component digests.
   `host_config` adds topology (NVLink matrix, GPU↔NIC affinity keyed by
   component, not bus ID), so recabling makes a new config, not a new host.
4. **Fabric digest:** hash of the sorted host digests; `fabric_config` adds
   link layer, rate and rails.
5. **Lineage:** a new host digest is matched against existing hosts by
   Jaccard overlap of components (GPUs weighted 2×). If J ≥ 0.5 it gets
   `parent` plus `lineage_id` and a stored diff, which is how "GPU swapped in
   host X" or "host moved to provider Y" becomes a timeline. A component that
   appears in two lineages at overlapping times is flagged (spoof or
   migration).

Lineage built from anonymous submissions is labelled *reported*. Lineage from
the provider harness is labelled *measured*.

## Trust, optional auth and anti-spam

| Tier | How | What they get |
|---|---|---|
| **anonymous** (default) | nothing to sign up for; per-install ed25519 key created silently; rate limited at the edge | an **immediate private result page** (unlisted URL) showing their numbers plotted against the SKU distribution and percentile, and a downloadable JSON. After passing auto-checks it joins the public list under a "community" toggle (72h hold, or sooner if corroborated by other hosts). |
| **registered** | `torus login` (device flow via forge-oidc); key bound to the account | listed by default after auto-checks, higher limits, history of their hosts, delete their own results |
| **verified** | run launched by Hyperbolic's harness / provider org key | "verified" badge; feeds SKU headline numbers |
| **attested** (orthogonal) | NVIDIA nvtrust report bound to the payload hash (CC-mode GPUs) | "attested" badge |

**Public auto-checks** (open source, so anyone can see why a result was
rejected):
- busbw ≤ 1.05 × the theoretical bound for the SKU and link (NVLink gen ×
  links intra-node; NIC count × rate inter-node)
- reported SKU consistent with the PCI device ID, memory size and GPU count
- internal consistency: algbw saturates; busbw = algbw × 2(n−1)/n for
  all_reduce; `#wrong` = 0; avg line matches rows
- the server recomputes every summary from the rows; client numbers are never
  trusted
- dedupe on payload digest; repeated hosts are visible through host digests

Results that fail a check are stored as **quarantined**: reachable by their
link, never listed. Operators review them through the admin API.

**Headline numbers per SKU** use the median of verified results (falling back
to registered), and only `ncclTestsSource: pinned` runs, so binaries built
with different nccl-tests versions aren't mixed.

## Data model (Postgres, CloudNativePG)

`skus`, `components`, `hosts(lineage_id, parent_id, diff)`, `host_configs`,
`host_components(first_seen, last_seen)`, `fabrics`, `fabric_hosts`,
`submitters`, `submitter_keys`, `submissions(payload_digest unique, trust,
status)`, `runs`, `nccl_results`, `nccl_rows`, and a materialized
`result_cards` view indexed on `(sku, op, nodes, gpus_per_node, plateau desc)`.
Private columns: raw payload (stored in object storage), IP hash, account PII,
quarantine reasons. The default list shows the latest run per host lineage so
one host can't flood the list.

## API (OpenAPI 3.1 first)

- `POST /v1/submissions` (signed, idempotent on payload digest) →
  `{id, url, status}`. Anonymous submissions get `201` with their private URL, a
  status (`listed` or `quarantined`) and a one-time manage token for deletion.
- `GET /v1/results?sku=&op=&nodes=&trust=&sort=`, `GET /v1/results/{id}[/raw]`
- `GET /v1/hosts/{id}[/timeline|/lineage]`,
  `GET /v1/components/{id}/timeline`, `GET /v1/fabrics/{id}`
- `GET /v1/skus`, `POST /v1/keys`, `DELETE /v1/submissions/{id}`
- **v2 provider API:** a `ProviderAdapter` Go interface
  (`Create/Get/Exec/Destroy/List`, ComputeSDK-style). The harness owns the
  clock and records phases
  `requested → accepted → running → ssh_ready → gpu_ready → bench_done → destroyed`.
  It reports median, p95 and success rate; failures count against the
  provider and nothing is retried silently. Results are signed by a harness
  KMS key, which is what makes them *verified*.

## The page

A single page, server-rendered Go templates (no JS needed to read). Visual
language matches hyperbolic.ai: Geist plus uppercase monospace labels,
#5b25d4 purple, cyan #40ffdd accents, a dot-grid background, light and dark
themes. The math is real, not decoration: the busbw derivation
(`busbw = algbw · 2(n−1)/n`), the per-SKU roofline bound each result is
plotted against, and the plateau definition. A SKU tab strip sits above a
sortable result list, and each row links to its full JSON. Cloudflare caches
`GET` responses for 60s with stale-while-revalidate.

## Supply chain

goreleaser builds linux/amd64 and linux/arm64. `checksums.txt` is signed
keyless with cosign (Sigstore bundle), and builds carry GitHub SLSA provenance
via `actions/attest-build-provenance`. `install.sh` is wrapped in `main` (a
truncated download runs nothing), always checks SHA-256, verifies the cosign
identity when cosign is present, installs to `~/.local/bin` without sudo, and
then `exec`s `torus "$@"`. CI actions are pinned by SHA, and the public CI has
no self-hosted runners and no secrets.

**nccl-tests distribution:** publish prebuilt
`nccl-tests-<ver>-cuda{12,13}-<arch>` tarballs, statically linked against NCCL
and cudart, with SHA-256 hashes compiled into the CLI. The dry-run below shows
why: building from source fails on hosts that have the NCCL runtime but not
its headers, which is common. Legal needs to confirm CUDA EULA redistribution
terms for static cudart.

## Deployment (forge-infra)

- `applicationset/torus{,-staging}.yaml`: Argo CD Applications tracking
  `main`, auto-sync (no Kargo)
- `forge/base/torus/`: server Deployment/Service/PDB, CNPG `Cluster` plus
  ObjectStore and ScheduledBackup (copied from `forge/base/benchmarking`),
  ExternalSecret (pepper), NetworkPolicy
- `forge/envs/{staging,prod}/torus/`: HTTPRoute on `forge-gateway/https`;
  prod is Cloudflare-proxied with a rate limit on `/v1/submissions`
- Rollout: the torus repo's CI commits image tags to forge-infra as
  hb-forge-bot. Merges to `main` go to staging, release tags to prod. See
  `docs/release.md`.
- Hostnames: `torus.staging.hyperbolic.ai`, then `torus.hyperbolic.ai`

## Roadmap

- **v0 (done in prototype):** CLI, inventory, parser, layered digests,
  install.sh, dry-run on a Forge staging H200 VM.
- **v0.5:** prebuilt nccl-tests tarballs in CI; payload signing; OpenAPI and
  JSON Schema; golden payloads for H100/B200/B300 from Forge staging.
- **v1:** server, Postgres, auto-checks, admin API, anonymous
  and registered tiers, the page, goreleaser/cosign/SLSA, staging → prod.
  Seed with verified runs on Hyperbolic's own fleet, then flip the repo
  public.
- **v1.1:** prebuilt MPI-flavored nccl-tests for multi-node, rail and SHARP
  topology, optional attestation. (Multi-node over SSH with discovery has
  already landed.)
- **v2:** provider adapters, spin-up timing leaderboard, community adapters.

## Dry-run results (Forge staging, 2026-12-03)

One Forge staging VM: 8× H200-SXM. Ubuntu 24.04, driver 580.178.04, NCCL
2.32.3, KVM, 8× mlx5 RoCE 200G.

| op | peak busbw (GB/s) |
|---|---|
| all_reduce | 479.6 |
| all_gather | 363.1 |
| reduce_scatter | 362.4 |
| alltoall | 344.5 |
| sendrecv | 366.0 |

The install, inventory and five collectives (8 B → 8 GiB) took 1m43s end to
end. Findings that changed the design:

1. The image ships nccl-tests 2.21.1 on PATH. The first prototype used it but
   reported the pinned version. The payload now records the version the
   binary reports and `ncclTestsSource: pinned|path|custom`.
2. The pinned build failed because the NCCL runtime is present without
   `nccl.h`. This is why we ship prebuilt static tarballs.
3. KVM masks the CPU brand (`06/8f`) and there is no DMI board serial in the
   VM, so host identity in VMs relies on GPUs and NICs.
4. `nvidia-smi topo -m` emits ANSI escapes, which we strip.
5. Forge images preset `NCCL_*` tuning variables. These are captured, with
   address-bearing ones redacted, because they affect results.

## Open questions

- Domain: `torus.hyperbolic.ai` or a neutral domain (e.g. `torus.dev`) for
  community credibility?
- Publish anonymous results at all, or only via private links until the user
  registers?
- The data license: CDLA-Permissive-2.0 vs CC-BY-4.0.
- Do providers get a right to reply or annotate results about their hardware?
