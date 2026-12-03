# torus

Open GPU benchmarks. One command runs NVIDIA
[nccl-tests](https://github.com/NVIDIA/nccl-tests) on your GPU host. Results
stay on your machine unless you choose to publish them.

```sh
curl -fsSL https://torus.hyperbolic.ai/install.sh | sh -s -- bench --ui
```

This runs nccl-tests across all GPUs on the host, prints the results, saves
them under your cache directory, and prints a link that shows them on the
torus site. The result is encoded in the link's fragment (after `#`), which
browsers never send to a server: opening it uploads nothing. The installer
verifies the binary's checksum (and its Sigstore signature if `cosign` is
installed) and installs to `~/.local/bin` without sudo. No account is needed.

## Publishing and privacy

Nothing is sent anywhere unless you ask:

```sh
torus bench                   # run, print, save locally
torus bench --ui              # ... and print a view link (never uploaded)
torus bench --json            # print the result document to stdout
torus bench --submit          # publish to the public results
torus submit RESULT.json      # publish a result you saved earlier
torus inventory               # just the hardware inventory
```

`--no-cpu` and `--no-memory` leave those out of the result, the link and any
submission; the site shows them as hidden.

Each submission returns a one-time manage token, saved to
`~/.config/torus/receipts.jsonl`, which lets you delete the result later.

## Multi-node

torus never scans your network. A run spans several hosts only when you name
them or a scheduler has already allocated them:

```sh
torus bench --hosts gpu-a,gpu-b       # over ssh
torus bench --hostfile hosts.txt      # OpenMPI-style hostfile
torus bench                           # with an MPI hostfile present: discovered automatically
torus bench --single-node             # ignore any allocation; benchmark this host only
```

Discovery order: `--hosts`, `--hostfile`, then an MPI
hostfile (`OMPI_MCA_orte_default_hostfile` or `/etc/mpi/hostfile`), then this
host alone. Multi-node runs need non-interactive ssh to every host (your `~/.ssh/config`
and agent are used; override with `--ssh-identity`, `--ssh-user`,
`--ssh-port`), OpenMPI's
`mpirun`, MPI-enabled nccl-tests at the same path on every host, and matching
GPUs and drivers. torus also runs an intra-node all_reduce on each host, so a
slow fabric can be told apart from a slow host (`--baseline=false` skips it).

## What gets collected

- GPU model, SKU, memory and power limit; NVLink/PCIe topology
- RDMA NICs (link type, rate)
- driver, CUDA, NCCL and nccl-tests versions; `NCCL_*` settings (address-bearing values redacted)
- optional: CPU model and memory size (`--no-cpu`, `--no-memory` to omit)
- labels you add, e.g. `--label provider=acme`
- nccl-tests results for all_reduce, all_gather, reduce_scatter, alltoall, sendrecv

Serial numbers, UUIDs, MACs/GUIDs and hostnames **never leave the machine**.
Each hardware identifier is replaced with a domain-separated SHA-256 digest,
and the service re-keys these with a private key before publishing anything.
The service does see the IP address you submit from; it stores only a keyed
hash of the network prefix, for rate limiting. See
[docs/schema.md](docs/schema.md) for the format and
[api/openapi.yaml](api/openapi.yaml) for the API.

## Building

```sh
make test
make build-linux    # static linux/amd64 and linux/arm64 binaries in bin/
```

## Running the results server

`torus-server` serves the API, the result pages and `install.sh`. It needs
PostgreSQL and applies its own migrations at startup.

```sh
docker run -d --name torus-pg -e POSTGRES_PASSWORD=torus -p 5432:5432 postgres:16
TORUS_DATABASE_URL='postgres://postgres:torus@localhost:5432/postgres?sslmode=disable' \
TORUS_PEPPER=dev-only-pepper \
go run ./cmd/torus-server --base-url http://localhost:8080
curl -X POST --data-binary @testdata/payloads/h200-sxm-8gpu-dryrun.json localhost:8080/v1/submissions
```

The admin API listens on `127.0.0.1:9090`. See
[docs/api-boundary.md](docs/api-boundary.md).

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security issues privately
([SECURITY.md](SECURITY.md)).

## License

Apache-2.0. See [LICENSE](LICENSE).
