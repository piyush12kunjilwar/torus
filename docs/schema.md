# The submission format

`torus bench` produces one JSON document, a **submission**, and posts it to
`POST /v1/submissions`. Run `torus bench --dry-run` to print it instead of
sending it. The Go types are in [`pkg/schema/v1alpha1`](../pkg/schema/v1alpha1/types.go)
and the JSON Schema is in [`api/openapi.yaml`](../api/openapi.yaml)
(`#/components/schemas/Submission`). The response carries a one-time
`manageToken` (`tmt_...`) that lets you delete the result later.

```jsonc
{
  "apiVersion": "torus.hyperbolic.ai/v1alpha1",
  "kind": "NCCLResult",
  "metadata":    { "clientVersion": "0.1.0", "startedAt": "...", "finishedAt": "...", "labels": { "provider": "acme" } },
  "hosts":       [ { "digest": "sha256:...", "components": [...], "gpus": [...], "nics": [...], "cpu": {...}, "memory": {...}, "topology": "..." } ],
  "fabric":      { "digest": "sha256:...", "nodes": 2, "discovery": "hostfile" },   // multi-node only
  "environment": { "kernel": "...", "os": "...", "driver": "580.178.04", "cuda": "13.0", "ncclVersion": "2.27.3", "ncclTestsSource": "pinned", ... },
  "runs":        [ { "op": "all_reduce", "scope": "fabric", "ranks": 16, "nodes": 2, "rows": [...], "peakBusBwGBps": 0, ... } ]
}
```

- **`hosts`** has one entry per machine; a single-node run has exactly one.
- **`fabric`** is present only when the run spans several hosts. `discovery`
  records how the host list was chosen: `flag` (`--hosts`), `hostfile`
  (`--hostfile`) or `mpi-hostfile`.
- **`environment`** is the software stack. Every host in a multi-node run
  must have the same driver and NCCL version, or the run fails.
- **`runs`** holds one entry per nccl-tests invocation. `scope` is `host` for
  an intra-node run (NVLink/NVSwitch) and `fabric` for an inter-node run.
  In a multi-node submission, each host also gets an intra-node all_reduce
  baseline, marked with that host's `hostDigest`, so a slow fabric can be told
  apart from a slow host. `rows` mirror the nccl-tests table line by line;
  the server recomputes `avgBusBwGBps` and `peakBusBwGBps` from them and
  never trusts the client's summaries.
- **`ncclTestsSource`** is `pinned` (the build torus ships), `path` (found on
  `PATH`) or `custom` (`--nccl-tests-dir`). Only `pinned` runs count toward
  headline per-SKU numbers, so results from different nccl-tests builds are
  not mixed.

## Identity digests

torus tracks hardware over time without ever seeing a serial number.
Identities are layered like container image layers. Each layer is the
SHA-256 of the layer below, with a domain-separation prefix so that a digest
of one kind can never collide with a digest of another:

| Layer | Computed as | Input |
|---|---|---|
| component | `sha256("torus/v1alpha1\|<kind>\|" + raw)` | GPU UUID (`gpu`), NIC node GUID or permanent MAC (`nic`), board serial (`board`) |
| host | `sha256("torus/v1alpha1\|host\|" + join(sort(componentDigests), "\n"))` | the host's component digests |
| fabric | `sha256("torus/v1alpha1\|fabric\|" + join(sort(hostDigests), "\n"))` | the digests of the hosts in the run |

Digests are written as `sha256:<64 hex>`. Placeholder values such as `N/A`
or `To Be Filled By O.E.M.` are skipped, not hashed. See
[`internal/identity`](../internal/identity/identity.go).

Because the layers are content-addressed:

- the same GPUs and NICs always give the same host digest, whoever runs the
  benchmark and wherever;
- swapping one GPU changes the host digest but leaves most of the components
  the same, which is how the service links the new host to its predecessor
  (its *lineage*);
- a fabric is identified by exactly which hosts were in it.

The CPU model is an attribute, not an identity. In VMs there is often no board
serial and the CPU brand is masked, so host identity there rests on the GPUs
and NICs.

### Re-keying with a pepper

A MAC address or a board serial has a small search space: anyone who knows
the domain prefix could hash every plausible value and reverse an unkeyed
digest. So the service never stores or publishes the digests a client sends.
It re-keys each one in two layers:

```
internal key = HMAC-SHA256(root pepper, digest)                 stored, never shown
public ID    = <kind>_ + base32(HMAC-SHA256(display key, internal key))
```

The root pepper is a secret held in a KMS by the operator of the service
(Hyperbolic, for torus.hyperbolic.ai); the database only ever sees internal
keys. Public IDs, which appear on result pages and in
`GET /v1/results/{id}/raw`, come from a separate display key, so they can be
rotated without touching stored identities. Without these secrets, published
IDs cannot be brute-forced back to serials, and IDs from two different torus
deployments cannot be linked. A self-hosted server uses its own secrets.

## What is collected

- GPU product, normalized SKU, architecture, memory size, PCI bus ID, power
  limit; the `nvidia-smi topo -m` matrix
- RDMA NICs: device name (e.g. `mlx5_0`), link type and rate
- kernel, OS name, driver, CUDA, NCCL and nccl-tests versions; whether the
  host is a VM (`systemd-detect-virt`) or a container
- `NCCL_*` environment variables, because they change results. Values of
  variables whose names contain `IFNAME`, `ADDR` or `HOST` are replaced with
  `<redacted>`
- optional: CPU model, socket/core/thread counts (`--no-cpu` to omit) and
  total memory (`--no-memory` to omit)
- labels you add with `--label k=v`: at most 8, keys and values matching
  `^[A-Za-z0-9._-]{1,63}$` (the server rejects others with 422)
- the nccl-tests arguments and result tables

## What is never collected

- serial numbers, GPU UUIDs, MAC addresses and NIC GUIDs (only their
  digests leave the machine)
- hostnames and IP addresses: `--hosts`, and hostfiles are
  used to launch the run and are not written to the submission
- usernames, file paths, process lists, or any environment variable other
  than `NCCL_*`

The service does see the IP address a submission comes from, as any web
server does. It is used for rate limiting and is stored only as a hash, never
published.

## Versioning

The schema is versioned like a Kubernetes API. Within `v1alpha1` changes are
additive only (new optional fields). A breaking change, including any change
to how digests are computed, gets a new version package and `apiVersion`;
the server keeps accepting older versions.
