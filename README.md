# shipelle

shipelle gives developers the fly.io experience on Azure Container Apps, without needing to know Azure. A developer pushes an image and runs `shipelle deploy`; shipelle creates or updates the container app, waits for the new revision to be healthy and rolls back if it is not. Apps get secrets, databases, Redis, volumes, object storage, logs, exec, scaling and commands on a schedule through the same CLI, and a dashboard shows them in a browser.

It has two parts:

- **`shipelle`**, the CLI: one static binary for Linux, macOS and Windows. It signs in with Clerk, holds no Azure credential and calls only the shipelle server. Every command runs non-interactively with its flags and takes `--json`, so agents and pipelines use it as people do.
- **`shipelle-server`**, the server: runs as a container app inside the environment it serves, acts on Azure with its own managed identity, logs the caller with every change, and serves the dashboard and the CLI downloads.

shipelle does not create environments, networks or identities. The operator provisions them with their own infrastructure code.

## Install an environment

[docs/install.md](docs/install.md) is the whole guide, for a person or an agent: the Azure resources (Key Vault, registry, Container Apps environment, Postgres and storage), the server's rights, Entra and Clerk, DNS and the certificate, the server's settings, the first sign-in, and a check for each part. It needs nothing outside this repository.

## Install the CLI

The CLI is downloaded from the shipelle server you will use, with `curl` and nothing else:

```sh
curl -fsSL https://<server>/download/install.sh | bash -s -- --from https://<server>
```

The installer picks the binary for your machine, checks it against the server's `SHA256SUMS`, installs it as `shipelle` in `~/.local/bin` (`--dir` changes that; `--version X.Y.Z` pins a version) and records the server in shipelle's config file. Then:

```sh
shipelle login        # Clerk device sign-in
shipelle apps         # the environment's apps
shipelle update       # keep the CLI current
```

`shipelle help` lists every command, and `shipelle --skill` prints the guide an agent reads.

## Run the server

The server is the image `ghcr.io/orbelle/shipelle`, run as `/shipelle-server` on port 8080 with a health check at `/healthz`. It runs as an Azure Container App with a user-assigned managed identity, and reads every setting from an environment variable: the environment's name, the subscription, resource group, Key Vault, registry, public URL and allowed email domain are required, and sign-in, private apps, storage, Redis, services and the dashboard are turned on by optional settings. It takes no secret value from its environment: secrets are read from the Key Vault by name.

[docs/settings.md](docs/settings.md) lists every setting, what it means and its default. The server refuses to start while a required setting is unset and names each one it is missing.

## How releases are published

Each release is a `vX.Y.Z` tag on the branch `main`, which releases are published from, and one image, `ghcr.io/orbelle/shipelle:vX.Y.Z`. The version is the section at the top of [docs/releases.md](docs/releases.md) in the released commit; without one, nothing is built or published. The image is built on a machine, and GitHub builds nothing. Pushing a branch or a tag publishes nothing.

```sh
scripts/release/build.sh <commit>
scripts/release/publish.sh <commit>
```

`build.sh` builds the image for linux/amd64 from that commit alone, and keeps the archive, its sha256 and its digest in `~/.cache/shipelle-release/<commit>` (under `XDG_CACHE_HOME` when that is set). A build that stopped halfway is never used.

`publish.sh` makes a draft release at the commit, uploads the archive and starts `.github/workflows/image.yml`. The workflow checks the sha256 and digest of the archive and pushes the image to ghcr.io with the token of its own run, so the machine needs no right to the registry. When the workflow has succeeded, `publish.sh` makes the release public, which sets the tag. If it stops at any point, run it again and it goes on from there. It refuses a tag, a draft, a public release or a pushed image that is of another commit or build, and never replaces a public release or a pushed image.

The machine needs `git`, `jq`, `gh` signed in with write access to the repository, and Docker with buildx and the containerd image store, which can write an OCI archive. Its clone has this repository as `origin`. In a fork, set `GH_REPO=<owner>/<repository>` for both scripts.

The release notes start with the line `image: ghcr.io/orbelle/shipelle:vX.Y.Z@sha256:<digest>`, followed by the version's section of docs/releases.md. The asset `image.json` holds the image, tag and digest; the archive stays beside it. Install a release by its digest, never by its tag alone. A tag is published once; there is no `latest` tag.

The image carries the CLI for every platform, so a server serves the CLI of its own version at `/download/`, with earlier versions at `/download/v<version>/`. No other channel publishes the CLI.

## Build from source

```sh
go build -o shipelle ./cmd/shipelle
go build -o shipelle-server ./cmd/shipelle-server
```

## Test a change

Run these on your own machine before a change lands; no GitHub workflow tests it:

```sh
gofmt -l .                 # names each file that is not formatted
go vet ./...
go test ./...
bash tests/e2e/run.sh      # end-to-end against the real image, with a browser; needs Docker and Node.js, and takes free ports
```

## Documentation

- [docs/install.md](docs/install.md): installing an environment, start to finish.
- [docs/releases.md](docs/releases.md): what an operator has to change for each version, and what going back loses.
- [docs/SPEC.md](docs/SPEC.md): how shipelle behaves, and where it differs from fly.io.
- `shipelle help`: every command, by topic.
- [docs/settings.md](docs/settings.md): every server setting.
- [examples/](examples/): sample apps to deploy.

## Licence

shipelle is licensed under the [Apache License, Version 2.0](LICENSE).
