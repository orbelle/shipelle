# Installing shipelle

This page is for the person or agent who installs shipelle in an Azure subscription. It names every resource, right, record and setting shipelle needs, and the order to make them in. Nothing outside this repository is needed to follow it.

Shipelle creates none of this itself and does not care which tool you use: Terraform, Bicep or the Azure CLI all work. Keep that code in your own repository. The values in angle brackets are yours, and none of them belongs in this one.

Contents: [What you decide](#1-what-you-decide) · [Azure resources](#2-azure-resources) · [Rights](#3-the-servers-rights) · [Entra](#4-entra) · [Clerk](#5-clerk) · [DNS and certificate](#6-dns-and-certificate) · [Image](#7-the-image) · [Server](#8-the-server) · [First sign-in](#9-first-sign-in) · [Check](#10-check-the-install) · [Update](#11-update-and-go-back) · [Problems](#12-known-problems) · [Behind a firewall](#13-behind-a-firewall)

## 1. What you decide

One environment is one subscription (or at least one resource group), one Container Apps environment and one shipelle server. Install each environment separately; they share nothing but the image.

| Value | Example | Rule |
|---|---|---|
| `<env>` | `dev` | Letters, digits, `.`, `_` and `-`. The environment's name. The CLI shows it, and `[env.dev]` in an app's `deploy/app.toml` refers to it |
| `<domain>` | `shipelle.example.com` | The server answers at this name, and each app at `<app>.<domain>`. You must control its DNS |
| `<email-domain>` | `example.com` | Only verified addresses at this one domain may sign in. `SHIPELLE_SERVER_DEPLOYERS` says what each person may then do |
| `<server-app>` | `shipelle` | The server's container app name. Its own secrets in the vault are named `<server-app>--<secret>`. 2 to 32 lowercase letters, digits and single hyphens, starting with a letter |
| `<region>` | `australiaeast` | One region. Check first that your subscription may create Postgres there |

Make things in this order: resources, rights, Entra, Clerk, DNS, certificate, image, server, then bind `<domain>` to the server.

If you need a web application firewall in front of the server and the apps, read [Behind a firewall](#13-behind-a-firewall) before you make anything: it needs another kind of Container Apps environment, and Azure cannot change the kind later. If you need none, follow the sections as they are.

The installer needs rights that the server never gets: create the resources below, assign roles, create an Entra application and grant it consent, and write DNS. Shipelle's users need no Azure or Entra rights.

## 2. Azure resources

Register these resource providers first: `Microsoft.App`, `Microsoft.ContainerRegistry`, `Microsoft.Insights`, `Microsoft.KeyVault`, `Microsoft.ManagedIdentity`, `Microsoft.Network`, `Microsoft.OperationalInsights`, `Microsoft.Storage` and, for databases, `Microsoft.DBforPostgreSQL`. If an Azure Policy limits resource types, it must also allow the child type `Microsoft.App/managedEnvironments/certificates`.

Everything goes in one resource group, because the server reaches no other.

### Required

| Resource | Must have | Why |
|---|---|---|
| Resource group | Tag `Environment=<env>` | The server compares the tag with its own name |
| Virtual network | A subnet delegated to `Microsoft.App/environments`, at least /27 and better /23, and one for private endpoints. A third, at least /28, delegated to `Microsoft.DBforPostgreSQL/flexibleServers`, if you want databases | Keeps the vault and Postgres off the internet |
| Log Analytics workspace | A daily cap is wise | `shipelle logs` reads it |
| Container Apps environment | Workload profiles with the `Consumption` profile, on the apps subnet, external load balancer, logs sent to the workspace above | The server and every app run here |
| Key Vault | RBAC authorization. Private endpoint in the endpoints subnet, private DNS zone `privatelink.vaultcore.azure.net` linked to the network, public access off | Holds every secret of every app, and the server's own |
| Container registry | Admin user off, anonymous pull off, public network access on, so developers can push. The Basic tier is enough, tokens and scope maps included: see [how many a tier holds](#the-registry-sign-in-and-a-limit) | Holds `shipelle` (the server's image) and `apps/<app>` (what developers push) |
| Managed identity, server | User-assigned | What the server acts as |
| Managed identity, pull | User-assigned | What Container Apps pulls images as, for the server and for every app |
| Container app, server | See [The server](#8-the-server) | |

### By feature

Leave out what you do not want. The server starts without it and refuses only the commands that need it.

| Feature | Resource | Must have |
|---|---|---|
| `shipelle db`, and a dashboard cache that survives restarts | Postgres flexible server | Version 16 or later; 17 is what shipelle is tested on. Entra sign-in on, password sign-in off, private access through the delegated subnet, a private DNS zone linked to the network whose name ends in `.postgres.database.azure.com`, and the server's identity as an Entra administrator, by its principal (object) id. Shipelle makes the databases and roles, its own cache database included |
| `shipelle storage` and `shipelle volumes` | Storage account, StorageV2 | Any redundancy. Reachable from the Container Apps environment and by whoever holds a bucket's key, shared key access on, public blob access off, TLS 1.2, and soft delete for blobs, containers and shares. Shared keys are needed because Azure Files mounts and bucket keys depend on them |
| `shipelle redis` | A Redis or Valkey that you run | See [Redis](#redis) |
| Private apps, which is the default access for an app | Entra application | See [Entra](#4-entra) |
| An app's own domain, with `shipelle certs` | None to create | The role App certificates in [Rights](#3-the-servers-rights), and an environment that is reachable from the internet. Azure makes and renews the certificate |
| `<app>.<domain>` addresses | Wildcard certificate on the Container Apps environment | See [DNS and certificate](#6-dns-and-certificate) |
| Sandboxes shown beside the apps | Azure sandbox groups (`Microsoft.App/sandboxGroups`) | In the resource group of the environment. Shipelle shows the sandboxes in them |
| Apps with `type = "sandbox"` | The first of those sandbox groups | The pull identity assigned to it as a user-assigned identity. Shipelle makes the disk images and sandboxes in it |
| Commands on a schedule, with `[[schedules]]` in `deploy/app.toml` | None to create | The role Scheduled jobs in [Rights](#3-the-servers-rights). Shipelle makes the jobs |
| `shipelle test` | Two manually started Container Apps jobs | See [The test jobs](#the-test-jobs) |

Shipelle does not use a deploy pipeline, a Front Door or a secret store of any other kind. Do not create them for shipelle.

### Redis

Shipelle does not make the Redis. It makes a user of its own in it for each attached app, which reaches only the keys and channels that start with `<app>:`. The Redis must have:

- Redis 7 or later, or Valkey, as one server that is not a cluster. A replica does not get the users.
- The commands `ACL SETUSER`, `ACL DELUSER` and `ACL SAVE`, for a user whose password you give the server.
- An `aclfile` on storage that survives a restart. Without one a restart would lose the credentials, so `shipelle redis attach` is refused.
- An address that the server and the apps both reach, over TLS (`rediss://`) with a certificate that they trust. `redis://` sends the credentials unencrypted: use it only inside a network that is yours alone.

Azure Managed Redis does not fit: its access keys open every key, and its limits for one user need an Entra token that the app renews, which cannot be kept as a secret.

Set `SHIPELLE_SERVER_REDIS_URL` to the address, such as `rediss://<host>:6380`, or `rediss://<user>@<host>:6380` when the user is not `default`. It never holds the password. After the [first sign-in](#9-first-sign-in) an admin stores that, and no restart is needed:

```sh
shipelle secrets set <server-app> redis-password --stage < <file>
```

## 3. The server's rights

Assign these to the **server** identity, at the scope shown and no wider.

| Role | Scope | For |
|---|---|---|
| Reader | Resource group | Finding what is there, the Azure jobs of schedules and their runs included, and the load of an app on the dashboard. The server looks for those jobs whenever it deploys, changes or destroys an app, also one without schedules |
| Container Apps Contributor | Resource group | Creating and changing apps, exec, sign-in on private apps, address bindings |
| Key Vault Secrets Officer | The Key Vault | Secrets, tokens, settings, and the key that signs health proofs |
| Log Analytics Reader | The workspace | `shipelle logs` |
| Managed Identity Operator | The pull identity | Giving each app the identity it pulls with |
| Registry token issuer (custom, below) | The registry | `shipelle auth docker`, deploy tokens, and removing images with `shipelle images prune` and `shipelle destroy` |
| Storage Account Contributor | The storage account | Buckets and volumes |
| Environment storage (custom, below) | The Container Apps environment | Mounting volumes |
| App certificates (custom, below) | The Container Apps environment | `shipelle certs`: a certificate for an app's own domain |
| Scheduled jobs (custom, below) | Resource group | Only for apps with `[[schedules]]`: making, changing and removing the Azure jobs that run their commands |
| Container Apps Jobs Operator | Each test job | `shipelle test` |
| Managed Identity Operator | Each identity in `SHIPELLE_SERVER_APP_IDENTITIES` | Letting an app run as an identity you allow |
| Sandbox reader (custom, below) | Each sandbox group in `SHIPELLE_SERVER_SANDBOX_GROUPS` | Showing its sandboxes |
| Sandbox deployer (custom, below) | The first sandbox group in `SHIPELLE_SERVER_SANDBOX_GROUPS` | Only for apps with `type = "sandbox"`: making, stopping, starting and removing their sandboxes, running commands in them, and removing their disk images and snapshots |
| Entra administrator of the Postgres server | The Postgres server, as principal type ServicePrincipal | `shipelle db` |

Assign to the **pull** identity: AcrPull on the registry, and nothing else.

The server calls Azure Container Apps (`Microsoft.App`) with the API version `2025-01-01`. That version is the first stable one in which an app can be kept from using the pull identity, which the server does while an entry is [limited to named apps](#people). It reads the list and the status of apps with `2024-03-01`. A policy or a proxy that allows only some API versions has to allow both.

The custom roles exist so the server gets no broader built-in one. These four have only actions, with no data actions:

```
Registry token issuer
  Microsoft.ContainerRegistry/registries/read
  Microsoft.ContainerRegistry/registries/scopeMaps/read
  Microsoft.ContainerRegistry/registries/scopeMaps/write
  Microsoft.ContainerRegistry/registries/scopeMaps/delete
  Microsoft.ContainerRegistry/registries/scopeMaps/operationStatuses/read
  Microsoft.ContainerRegistry/registries/tokens/read
  Microsoft.ContainerRegistry/registries/tokens/write
  Microsoft.ContainerRegistry/registries/tokens/delete
  Microsoft.ContainerRegistry/registries/tokens/operationStatuses/read
  Microsoft.ContainerRegistry/registries/generateCredentials/action

Environment storage
  Microsoft.App/managedEnvironments/read
  Microsoft.App/managedEnvironments/storages/read
  Microsoft.App/managedEnvironments/storages/write
  Microsoft.App/managedEnvironments/storages/delete

App certificates
  Microsoft.App/managedEnvironments/read
  Microsoft.App/managedEnvironments/managedCertificates/read
  Microsoft.App/managedEnvironments/managedCertificates/write
  Microsoft.App/managedEnvironments/managedCertificates/delete
```

```
Scheduled jobs
  Microsoft.App/jobs/read
  Microsoft.App/jobs/write
  Microsoft.App/jobs/delete
  Microsoft.App/jobs/executions/read
```

Scheduled jobs is assigned on the resource group because the jobs do not exist before the first deploy, and Azure has no narrower scope that covers a job to come. Container Apps Contributor does not cover jobs. Reader covers the two reads, so without Scheduled jobs everything works for an app that has no schedules, and only setting up, changing and removing schedules fails. The built-in role Container Apps Jobs Contributor works in its place, but it also permits starting jobs and listing their secrets. The server changes only jobs that it made.

A scheduled command runs as an identity of its own, which Azure makes with its job. Shipelle gives that identity the databases, data sets and services of the app. An Azure role that you assign by hand to the app's own identity does not reach it. When a scheduled command needs such a role, assign the role to a user-assigned identity, list that in `SHIPELLE_SERVER_APP_IDENTITIES`, and let the app name it in `identities` in its `deploy/app.toml`: the app and its scheduled commands then both carry it.

Sandbox reader has no actions and one data action:

```
Sandbox reader
  Microsoft.App/sandboxGroups/sandboxes/read
```

The built-in role Container Apps SandboxGroup Data Owner works in its place, but it also permits creating, deleting and running commands in sandboxes.

Sandbox deployer has no actions and ten data actions. It is needed beside Sandbox reader, and only for apps with `type = "sandbox"`:

```
Sandbox deployer
  Microsoft.App/sandboxGroups/sandboxes/write
  Microsoft.App/sandboxGroups/sandboxes/delete
  Microsoft.App/sandboxGroups/diskimages/read
  Microsoft.App/sandboxGroups/diskimages/write
  Microsoft.App/sandboxGroups/diskimages/delete
  Microsoft.App/sandboxGroups/sandboxes/stop/action
  Microsoft.App/sandboxGroups/sandboxes/resume/action
  Microsoft.App/sandboxGroups/sandboxes/executeCommand/action
  Microsoft.App/sandboxGroups/snapshots/read
  Microsoft.App/sandboxGroups/snapshots/delete
```

The server makes the registry's scope maps itself. The server never gets a right to assign roles.

## 4. Entra

Needed for private apps. Without it, only `public` and `internal` apps deploy.

1. Create one application registration, single tenant, with ID token issuance on and no redirect address. All private apps share it.
2. Make the server's identity an **owner** of it. The server adds and removes redirect addresses, and makes and rotates the client secret, which it keeps in the vault. Do not create a secret yourself.
3. Create its service principal, and grant tenant-wide consent for the Microsoft Graph delegated permissions `openid`, `profile`, `email` and `User.Read`.
4. Give the server's identity the Graph application permission `Application.ReadWrite.OwnedBy`, which reaches only applications it owns.
5. For `shipelle db users` with people's names, also give it `User.ReadBasic.All`.
6. For `shipelle db connect`, create a second registration: a public client with device code flow allowed and the delegated permission `user_impersonation` on Azure OSSRDBMS Database. Its client id is `SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID`.

Steps 3 to 6 need an Entra administrator. The registration in step 6 is single tenant too, needs its own service principal, and needs tenant-wide consent where people may not consent for themselves. The portal cannot give a managed identity a Graph permission or make it an owner: use Terraform, the Azure CLI or Graph, with the identity's principal (object) id.

## 5. Clerk

People sign in to the CLI and the dashboard with Clerk. Use one Clerk instance for each environment; a production instance needs records under `<domain>`, which Clerk lists.

1. Turn on OAuth access tokens as JWTs. Require a verified email address, and restrict sign-up to `<email-domain>`: the server refuses everyone else, but Clerk would still keep them.
2. Create an OAuth application for the CLI: public, device authorization grant.
3. Create an OAuth application for the dashboard: confidential, authorization code with PKCE, redirect address `https://<domain>/` with the final slash.
4. Give both the scopes `openid profile email offline_access`.

The issuer address is the `issuer` in `https://<clerk host>/.well-known/openid-configuration`; for a production instance the host is normally `clerk.<domain>`. It answers only after Clerk has verified the DNS records in the next section.

Keep the issuer address, both client ids and the dashboard's client secret. The first three are not secret. The secret goes only into the vault, in [First sign-in](#9-first-sign-in).

## 6. DNS and certificate

In the zone for `<domain>`:

| Record | Name | Value |
|---|---|---|
| A | `@` and `*` | The Container Apps environment's static IP address |
| TXT | `asuid` and `*` | The environment's custom domain verification id. The wildcard answers for every app's `asuid.<app>` |
| CNAME, TXT | As Clerk lists | A production Clerk instance's records |

Apps cannot be named `clerk`, `accounts`, `clkmail`, `clk` or `clk2`, because Clerk uses those names.

Get a certificate for `<domain>` and `*.<domain>` and add it to the Container Apps environment. The simplest that renews itself: keep it in a Key Vault, and have the environment read it from there with a user-assigned identity that is attached to the environment itself and holds Key Vault Secrets User on that vault. Store it as a Key Vault certificate, and give the environment the certificate's secret id without a version. Use a second Key Vault for it, with public network access on: the environment reads it from outside your network, and whatever renews the certificate never reaches the app secrets. Azure's free managed certificates cannot cover `*.<domain>`.

Do not set the environment's own DNS suffix. The server binds each app's name when it deploys it.

## 7. The image

Each release is at `ghcr.io/orbelle/shipelle:vX.Y.Z`. Its digest is in the release's notes and its `image.json`, at `https://github.com/orbelle/shipelle/releases`. If the package asks you to sign in, add `--username` and `--password` with a GitHub token that can read packages. Copy it into your registry by digest, under the repository `shipelle`:

```sh
az acr import --name <registry> --source ghcr.io/orbelle/shipelle@sha256:<digest> --image shipelle:vX.Y.Z
```

Do not run the server from ghcr.io directly. `shipelle deploy` and `shipelle release` use the registry and pull identity the server itself runs with, and a public image has neither.

## 8. The server

A container app named `<server-app>` in the environment:

| Setting | Value |
|---|---|
| Image | `<registry>.azurecr.io/shipelle:vX.Y.Z@sha256:<digest>` |
| Command | `/shipelle-server`. The image's default command is the CLI |
| Identities | Both, the server and the pull identity |
| Registry | `<registry>.azurecr.io`, pulled with the pull identity. Required: every app gets this same entry |
| Workload profile | `Consumption`. Every app gets the same one |
| Ingress | External, port 8080, HTTPS only |
| Probes | HTTP `/healthz` on 8080: startup, liveness and readiness. Let the startup probe wait 2 minutes, because the server opens its Postgres cache before it answers |
| Replicas | Exactly 1 |
| Size | 0.25 CPU and 0.5 GiB is enough to start |
| Revision mode | Single |
| Tags | `Environment=<env>`, `Protected=true` |

If your infrastructure code owns this app, choose one of two ways to update it. With a mix of both, `shipelle release` and your code undo each other.

- **The code updates the server.** It holds the tag and the digest, and does not ignore changes to the image. You update by changing them in the code, and never run `shipelle release`.
- **`shipelle release` updates the server.** The code sets the image once and ignores changes to the image after the first install.

When the app exists, bind `<domain>` to it with the certificate from the section before last.

Environment variables. [settings.md](settings.md) has every one, with defaults.

| Variable | Value | |
|---|---|---|
| `SHIPELLE_SERVER_ENV` | `<env>` | Required |
| `SHIPELLE_SERVER_PUBLIC_URL` | `https://<domain>` | Required |
| `SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN` | `<email-domain>` | Required |
| `SHIPELLE_SERVER_SUBSCRIPTION` | Subscription id | Required |
| `SHIPELLE_SERVER_RESOURCE_GROUP` | Resource group name | Required |
| `SHIPELLE_SERVER_VAULT_URL` | `https://<vault>.vault.azure.net` | Required |
| `SHIPELLE_SERVER_REGISTRY` | `<registry>.azurecr.io` | Required |
| `AZURE_CLIENT_ID` | Client id of the server identity, not the pull identity | Required |
| `SHIPELLE_SERVER_CLERK_ISSUER` | Clerk's issuer address | Sign-in |
| `SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID` | The CLI application's client id | Sign-in |
| `SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID` | The dashboard application's client id | Dashboard |
| `SHIPELLE_SERVER_DEPLOYERS` | Comma-separated `<address>=<level>`, and `agent:<name>=<level>` for an agent. `:<app>+<app>` after the level limits it to these apps | Who may use the environment. See [People](#people) |
| `SHIPELLE_SERVER_ADMINS` | Comma-separated addresses | The admins, when `SHIPELLE_SERVER_DEPLOYERS` is unset: who may change settings for everyone, and read and change the server's own secrets. One of the two is needed for [First sign-in](#9-first-sign-in) |
| `SHIPELLE_SERVER_STORAGE_ACCOUNT` | Storage account name | Buckets and volumes |
| `SHIPELLE_SERVER_REDIS_URL` | `rediss://<host>:6380`, without a password | `shipelle redis`. See [Redis](#redis) |
| `SHIPELLE_SERVER_ENTRA_TENANT_ID`, `SHIPELLE_SERVER_ENTRA_CLIENT_ID` | Tenant id, and the shared application's client id | Private apps. `shipelle db connect` and published services need the tenant id too |
| `SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID` | Client id of the second registration | `shipelle db connect` |
| `SHIPELLE_SERVER_APP_IDENTITIES` | Comma-separated resource ids | Identities apps may run as |
| `SHIPELLE_SERVER_SHARED_IMAGES` | Comma-separated repositories, such as `apps/base,tools/build` | Images that limited entries and app tokens may read besides their own. See [The registry sign-in and a limit](#the-registry-sign-in-and-a-limit) |
| `SHIPELLE_SERVER_SANDBOX_GROUPS` | Comma-separated `<region>/<sandbox group>` | Sandboxes shown beside the apps. Apps with `type = "sandbox"` run in the first group |
| `SHIPELLE_SERVER_SANDBOX_MAX_COUNT`, `SHIPELLE_SERVER_SANDBOX_MAX_CPU`, `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY` | A number, cores such as `4`, and a size such as `8Gi` | Optional limits on the sandboxes that shipelle deploys. See [Limits](settings.md#limits-on-sandboxes) |
| `SHIPELLE_SERVER_APP_MAX_COUNT`, `SHIPELLE_SERVER_APP_MAX_REPLICAS` | A number each | Optional limits on the number of container apps that shipelle makes, and on the replicas of one. See [Limits on container apps](settings.md#limits-on-container-apps) |
| `SHIPELLE_SERVER_APP_MAX_CPU`, `SHIPELLE_SERVER_APP_MAX_MEMORY` | Cores such as `2`, and a size such as `4Gi` | Optional limits on the size of one replica of a container app. `shipelle env` shows all four |
| `SHIPELLE_SERVER_SMOKE_JOB`, `SHIPELLE_SERVER_ISOLATION_JOB` | Job names | `shipelle test` |
| `SHIPELLE_WILDCARD_CERTIFICATE_ID` | Resource id of the certificate on the environment | `<app>.<domain>` |
| `SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX` | A short prefix of your choice | Apps published as services to other apps. Each also needs a single-tenant Entra application with the identifier `api://<tenant id>/<prefix><app>` |

### People

Set `SHIPELLE_SERVER_DEPLOYERS` to name the people of the environment with a level each, for example `ann@example.com=admin,bob@example.com=deployer,cat@example.com=reader`. While it is unset, everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets, see or replace the key of the health proofs and change the company setting, which are for the admins.

| Level | May |
|---|---|
| `reader` | See apps, their status and logs, the names of secrets, databases, buckets, volumes, tokens and settings. It changes nothing and reads no secret value |
| `deployer` | Also create, deploy, scale, stop and destroy apps, remove their old images, read and set their secrets, open sessions in apps and databases, make app tokens, and get health proofs with `shipelle prove` |
| `admin` | Also run `shipelle release`, delete databases with `shipelle db delete`, change the company setting, read and change the server's own secrets, and see and replace the key of the health proofs with `shipelle proof-key` and `shipelle proof-key replace`, which show only its public half |

Each level includes the one before it. Everyone who is not on the list is refused, and `SHIPELLE_SERVER_ADMINS` is not used, so give at least one person the level `admin`. The app tokens a person made stop working when they leave the list or become a reader, or for an app that is outside [their limit](settings.md#app-tokens-and-a-limit). A program that only starts and stops apps needs no entry: a deployer makes it a token with `shipelle tokens create <app> [<app>...] --scope start-stop`. The list is only in the container app's environment: change it there, and Azure starts a new revision that reads it.

An agent that creates, deploys or removes apps by itself gets an entry of its own, such as `agent:deploy-bot=deployer`, and a credential that an admin stores: see [Agents that sign in](settings.md#agents-that-sign-in).

App names after the level limit an entry to these apps, such as `bob@example.com=deployer:web+orders-api` or `agent:deploy-bot=deployer:web`. So far a limited entry may run `shipelle env`, `shipelle check login` and `shipelle settings`, see the list of apps, and read of its own apps the status and logs and what else its level shows. A limited deployer also creates, scales, restarts, stops, starts and destroys its own apps, removes their old images, and changes their secrets, domains, volumes, buckets and Redis. It deploys them, also with `--canary`, puts an earlier release back, and runs commands in them with `shipelle exec`. A limited deployer may deploy only images of the app's own repository and [shared images](#the-registry-sign-in-and-a-limit), and may name in `identities` only what the app already has: someone without a limit deploys the app with a new identity once. `shipelle auth docker` signs it in to push the images of its own apps and to read the shared images, and nothing else. A limited entry sees the databases that its own apps are attached to, with their backups and users, and a limited deployer opens `shipelle db connect` to them. It attaches a service or a data set only when the app and the service are both its own, reads the whole register of services and data sets, detaches its own apps from a database, a service or a data set, and runs `shipelle proxy` as one of its own apps, to a service that is its own or that the app is attached to. Someone without a limit creates and attaches databases, gives and takes roles, and attaches an app to a service of another team. It makes, lists and revokes app tokens for its own apps, and gets health proofs of them. A token carries the limit of the one who made it, also a limit that is added later. A token that someone without a limit made is not held by a limit, so do not give one to a limited person or agent. In the dashboard a limited person sees the same list, the page, load and logs of their own apps, and the settings, and a deployer acts there on their own apps and changes their own setting for agents. A limited entry is refused everything else, and every other app with its databases. A destroy by a limited deployer keeps the registry repository when something else runs an image of it or it is a shared image, and says so: then someone without a limit runs `shipelle destroy` for the same name. A limit does not reach the dashboard's agent key: whoever holds it reads the page, load and logs of every app, so do not give it to a limited person or agent. While any entry is limited, every deploy of a container app runs its image by digest and keeps the pull identity from the code of the app, and the server does the second at its start for the apps inside a limit that already run: look in its log for `pull identity`. Limits are not finished. Do not use them to separate teams. The server does not start with a limit that it cannot read, or with one on an admin. See [Limiting an entry to named apps](settings.md#limiting-an-entry-to-named-apps).

### Guarded environments

**Guarded environments are not finished. Make no environment a guarded one yet.** Set neither `SHIPELLE_SERVER_ENV_BEFORE` nor `SHIPELLE_SERVER_ENV_BEFORE_KEY`. What works by now:

- The server of an environment signs that an image digest is healthy there. It needs no new resource, right or setting. [Health proofs](settings.md#health-proofs) says what `shipelle prove` and `shipelle proof-key` do, and `shipelle proof-key replace`.
- A server that has one of the two settings is guarded. `shipelle deploy` then makes a request when it has a valid proof, and is refused when it has none, and `shipelle requests` shows the open requests.
- Nothing can approve a request yet, and there is no emergency deploy. So a guarded environment takes no deploy at all.

[Guarded environments](settings.md#guarded-environments) says more.

### A database and an app that is made again

A Postgres role belongs to the identity of an app, not to its name. An app that is made again under the same name has another identity, so it starts without the database rights of the old one:

- **`shipelle destroy` removes the Postgres role of the app**, with its rights on every database, and takes the rights of its schedules. Databases and tables stay.
- **A schedule gets only the rights of its own app.** The server compares the id of the identity that the role belongs to with that of the app. A role that an old app left gives a schedule of the new app nothing.
- **`shipelle db attach` replaces a role that an old app left.** The new app and its schedules get the rights of that attachment and no others.

You have to do something only when a message says so:

| Message | What to do |
|---|---|
| `shipelle destroy` says that the Postgres role may be left, because Postgres cannot be reached | Nothing. The app is destroyed, a new app of the name gets no right from the role, and the next `shipelle db attach` replaces it. To take its rights sooner, run `shipelle db users remove <database> <app>` |
| `shipelle destroy` or `shipelle db attach` says that objects depend on the role | The role owns tables, or someone gave it rights by hand. Shipelle removes no table. Sign in as the Microsoft Entra administrator of the server. Run `REASSIGN OWNED BY "<app>" TO <role>;` in each database that the message names, and take the rights that are left with `REVOKE`. Then run `DROP ROLE "<app>";` in the database `postgres`, and `shipelle db attach` again |
| `shipelle db attach` says that it does not remove the role, because it is not the role of an app, is an administrator, or is in a group that shipelle did not give it | Something else may use the role. Find out what, and when nobody needs it, run `DROP ROLE "<app>";` in the database `postgres` as that administrator. Otherwise give the app another name |

A server of v0.12.0 or earlier does none of this, and gives the schedules of the new app the rights of the old role. There, run `shipelle db users remove <database> <app>` for each database that lists the app before its name goes to someone else, and `DROP ROLE "<app>";` before the new app is attached.

### The registry sign-in and a limit

`shipelle auth docker` gives Docker a registry token that lasts an hour, and Azure checks it, not the server. So a limit does not reach a sign-in that was made before it:

- **A sign-in from before a limit works for up to an hour more.** It still pushes to every `apps/<app>`, or to the apps of the old limit when the limit was changed.
- **To end it at once**, delete the registry's tokens whose names begin with `shipellepush-`, in the portal under Repository permissions, Tokens, or with the Azure CLI. Do it when the server runs with the new list. Everyone, pipelines included, then runs `shipelle auth docker` again:

```sh
az acr token list --registry <registry> --query "[?starts_with(name, 'shipellepush-')].name" --output tsv |
  while read -r token; do az acr token delete --registry <registry> --name "$token" --yes; done
```

A registry holds a limited number of tokens and scope maps, by its tier:

| Tier | Tokens | Scope maps |
|---|---|---|
| Basic | 100 | 100 |
| Standard | 500 | 500 |
| Premium | 50,000 | 50,000 |

- Each `shipelle auth docker` makes one token. The server removes expired ones at the next sign-in, so Basic is enough for about 100 sign-ins in an hour, pipelines included.
- The server uses two scope maps for everyone, one for each app whose deploy token signed in, one for each different set of apps that limits name, and for an hour or so one for each app that a limited entry signs in to alone with `--app`. Azure's own three may count too.

`SHIPELLE_SERVER_SHARED_IMAGES` names repositories that every limited deployer and every app token may read, such as base images. When it names the repository of an app, whoever may push that app changes the image for everyone. When it is unset, they read only the images of their own apps. The server exits with code 2 and one line when it cannot read the setting.

Never put a secret in an environment variable. The server exits with code 2 and names every required variable that is missing.

## 9. First sign-in

The vault is private, so its first secret goes in through shipelle itself. Only an admin may put it there: the server refuses its own secrets to everyone else, and to everyone while the environment has no admin.

The first admin is named without shipelle. When you set `SHIPELLE_SERVER_DEPLOYERS`, it is a person there with the level `admin`. Otherwise set `SHIPELLE_SERVER_ADMINS` on the container app `<server-app>` to the address they sign in with, in your infrastructure code, the portal or the Azure CLI. Azure starts a new revision, and the server reads its admins as it starts:

```sh
az containerapp update --name <server-app> --resource-group <resource-group> --set-env-vars SHIPELLE_SERVER_ADMINS=<address>
```

Steps 2 and 3 are for that admin.

1. `curl https://<domain>/healthz` answers with `"env":"<env>"` and the version.
2. Install the CLI, which goes in `~/.local/bin`, and sign in:

   ```sh
   curl -fsSL https://<domain>/download/install.sh | bash -s -- --from https://<domain>
   ~/.local/bin/shipelle login
   ```

3. Give the server the dashboard's client secret, on standard input so that it is never in a command line, and restart the server so it reads it:

   ```sh
   shipelle secrets set <server-app> clerk-client-secret --stage < <file>
   shipelle restart <server-app>
   ```

4. Open `https://<domain>` and sign in.

An agent cannot do steps 2 and 4: both need a person at a browser. Once an admin has signed in, an agent can be given [a sign-in of its own](settings.md#agents-that-sign-in) for the CLI. If an agent is to check the dashboard later, store a random key of 32 or more characters the same way, as `agent-key`. It can only read, and it counts from the next restart.

## 10. Check the install

Do these in order. Each proves the rights and resources in its row.

| Command | Proves |
|---|---|
| `shipelle check login` | Clerk: issuer, keys, both applications and the dashboard's secret |
| `shipelle apps` | The server reads its resource group |
| `printf hi \| shipelle secrets set hello greeting --stage` | Vault rights. The example needs this secret |
| `shipelle auth docker`, then build `examples/hello` and push it as `<registry>.azurecr.io/apps/hello:<tag>` | Registry token issuer |
| `shipelle deploy --image hello:<tag> --dir examples/hello` | Container Apps rights, the pull identity, address and certificate |
| The same, after changing `access` to `private` in the example's `deploy/app.toml` | Entra: opening the address must ask for a sign-in, and the sign-in must work |
| `shipelle scale hello --min 1 --max 1` | Keeps one replica up for the checks below |
| `shipelle logs hello` | Workspace rights |
| `printf x \| shipelle secrets set hello CHECK` | A secret rolls a new revision |
| `shipelle db create check`, then `shipelle db attach check -a hello` | Postgres administrator, private DNS |
| `shipelle storage create -a hello` | Storage account rights |
| `shipelle redis attach -a hello` | The Redis, its password and its ACL file |
| `shipelle volumes create check -a hello` | Environment storage role |
| `shipelle exec hello -- /bin/true` | Exec |
| `shipelle storage destroy hello --confirm hello`, then `shipelle destroy hello --confirm hello` | Clean-up, including the image, the volume and the Redis credential. The database `check` stays: shipelle has no command that removes one |

The install is done when every row you chose works. A part that is missing or misconfigured says so when its command runs. The server's log also says at start why sign-in, the dashboard or its cache is off.

### The test jobs

`shipelle test` starts jobs that you write, in the same Container Apps environment, and reads their logs from the same workspace. Give each its own identity, with only the rights its checks need, never the server's. Without them it says none is configured. `SHIPELLE_SERVER_SMOKE_JOB` and `SHIPELLE_SERVER_ISOLATION_JOB` name them.

- **Smoke** checks from inside the environment that the vault and Postgres answer. It must log `smoke: all checks passed`, or a line starting `smoke: FAIL`, and exit accordingly.
- **Isolation** tries to reach what this environment must not, such as another environment's vault. Its template must have the variable `ISOLATION_CONTROL`. With 0 it must log `isolation: result: all refused` and succeed. With 1 it tries one target it can reach, and must log `FAIL reached: control` and fail, which proves that the test can fail.

## 11. Update and go back

1. Read the new version's section in [releases.md](releases.md), and that of each version you skip. Make the changes to settings, rights and resources that they name.
2. Import the new release into your registry, as in [The image](#7-the-image).
3. `shipelle release vX.Y.Z`. The server sets its own image to the tag and the digest that your registry gives for it, and changes nothing else. The old version keeps serving until the new one is healthy.
4. `shipelle update` brings each person's CLI to the server's version.

If your infrastructure code owns the server app, choose one of two ways for step 3, the same as in [The server](#8-the-server):

- **The code updates the server.** It holds the tag and the digest, and does not ignore changes to the image. Change both in the code and apply it, and never run `shipelle release`.
- **`shipelle release` updates the server.** The code ignores changes to the image after the first install, and step 3 is as written.

Going back one version is supported, unless the section of the newer version in [releases.md](releases.md) says otherwise. That section also says what going back loses. Going back further is not promised.

To go back, release the tag of the version before, or, when your code updates the server, put the earlier tag and digest back in the code. If the new server starts but does not work, it cannot release for you: set the server app's image to the earlier tag and digest in Azure.

## 12. Known problems

| Sign | Cause |
|---|---|
| Azure refuses a resource because its type is not allowed | An Azure Policy on the subscription. See the child type in [Azure resources](#2-azure-resources) |
| Postgres cannot be created in the region | New subscriptions often need Microsoft to open Postgres there. Ask early; it can take days |
| The server exits at once with code 2 | A required variable is missing. The log names it |
| The server cannot reach the vault | The private DNS zone is not linked to the network, or the role was assigned moments ago and has not taken effect |
| `shipelle deploy` says the server names no registry pulled with an identity | The server app has no registry entry. See [The server](#8-the-server) |
| A private app's sign-in fails with a consent message | Step 3 of [Entra](#4-entra) |
| An app's address does not bind | The `*` TXT record is missing |
| `shipelle certs add` says there is no access to `managedCertificates` | The server's identity lacks the role App certificates on the Container Apps environment. See [Rights](#3-the-servers-rights) |
| `shipelle certs add` says Azure made no certificate | The app was stopped, or a CAA record of the domain does not allow `digicert.com`. Correct it and run the command again |
| `shipelle deploy` says that the app is deployed but its schedules are not in line, with no access to `jobs` | The server's identity lacks the role Scheduled jobs on the resource group. Assign it and deploy again. See [Rights](#3-the-servers-rights) |
| `shipelle secrets set` says that the secret is stored, but that the Key Vault did not list it | The vault is slow to list a new or recovered secret. Run the same command again before the next deploy |
| A deploy fails and names a secret that the Key Vault does not give | The secret is disabled in the vault, or was purged a moment ago. Set it again or unset it, and deploy again |
| The server refuses its own secrets with 403 | The person is not an admin, or there is none. See [First sign-in](#9-first-sign-in) |
| A person, an agent or an app token is refused with 403 that says they are limited to apps | Their entry in `SHIPELLE_SERVER_DEPLOYERS`, or that of the one who made the token, names apps after the level. See [People](#people) |
| `shipelle db attach` for an app that was made again says that shipelle does not remove the Postgres role | An old role has the name of the app, and objects depend on it or something else may use it. See [A database and an app that is made again](#a-database-and-an-app-that-is-made-again) |
| `shipelle prove` says that the app runs its image by tag | A deploy runs the tag while no entry names apps. Run `shipelle releases rollback <version> -a <app>` with the version that serves: it runs the same release by its digest. See [Health proofs](settings.md#health-proofs) |
| A deploy or `shipelle releases rollback` is refused with 403 that names `image` or `identities` | The caller, or the one who made the app token, is limited to apps. The image must be of the repository `apps/<app>` of this app or one of `SHIPELLE_SERVER_SHARED_IMAGES`, in `SHIPELLE_SERVER_REGISTRY`. Someone without a limit deploys the app with a new identity once |
| `shipelle auth docker` leaves out an app, or `shipelle auth docker` or `shipelle exec` is refused because the code of an app can still use the identity that pulls every image | Someone without a limit deploys that app once, or you restart the server and look in its log for `pull identity`. An app that shipelle did not make stays out |
| A person is refused with 403 that names a level or the people of the environment | `SHIPELLE_SERVER_DEPLOYERS` does not give them that level. See [People](#people) |
| `shipelle apps` says a sandbox group could not be read | The server's identity lacks the role Sandbox reader on that group, or `SHIPELLE_SERVER_SANDBOX_GROUPS` gives the wrong region or name. See [Rights](#3-the-servers-rights) |
| The deploy of a sandbox says there is no access to `diskimages` or `sandboxes` | The server's identity lacks the role Sandbox deployer on the first sandbox group. See [Rights](#3-the-servers-rights) |
| `shipelle stop`, `start` or `exec` on a sandbox says there is no access | The role Sandbox deployer lacks the data actions for `stop`, `resume` or `executeCommand`. See [Rights](#3-the-servers-rights) |
| `shipelle destroy` or a deploy leaves a snapshot in the sandbox group, and the server logs `sandboxes.snapshots` | The role Sandbox deployer lacks the data actions for `snapshots`. Add them, and remove the snapshot by hand |
| `shipelle logs` says it cannot show what a sandbox printed | Azure does not document how to read it. Let the program write to a file as well, and read that with `shipelle exec <app> -- cat <file>` |
| The deploy of a sandbox fails while its disk image is built | The first sandbox group does not carry the pull identity, or that identity lacks AcrPull on the registry |
| The server logs `app.deploy.late` with an error | A deploy of a sandbox failed or the server stopped while Azure still worked on a request. The disk image or sandbox with the revision in the log may be left. The next deploy of the app that succeeds, or its destroy, removes it |
| An app's page says that the metrics are missing | The log line `app.load` gives the reason: the server's identity lacks the role Reader on the resource group, the resource provider `Microsoft.Insights` is not registered, or Azure did not answer in time |
| The dashboard is off | The log line `dashboard off` gives the reason, usually the client secret |

## 13. Behind a firewall

Optional. Without a web application firewall, skip this section: nothing in the others changes.

Choose this before you make the Container Apps environment. Azure cannot change an internal environment to external or back, so changing your mind means a new environment. An external environment does not do: it also serves each app at its own `azurecontainerapps.io` address, around anything that stands in front of `<domain>`.

The layout is an **internal** Container Apps environment with one Azure Application Gateway, tier `WAF_v2`, in front of it. Each environment has its own gateway. The gateway's public IP address is the only way in from the internet to the server and the apps.

### What differs

Follow the other sections, with these changes:

| Section | Instead of | Do |
|---|---|---|
| [Azure resources](#2-azure-resources) | External load balancer | Make the environment internal: `--internal-only true` in the Azure CLI, `vnetConfiguration.internal` in a template. Its static IP address is then a private one in your network |
| [DNS and certificate](#6-dns-and-certificate) | A records `@` and `*` with the environment's static IP address | A records `@` and `*` with the gateway's public IP address. The TXT records and Clerk's records stay as they are |
| [DNS and certificate](#6-dns-and-certificate) | One reader of the certificate | Two: the environment keeps its certificate, and the gateway reads the same one from the same vault. It must cover both `<domain>` and `*.<domain>` |

The server's ingress stays external, and so does that of the apps that are not `internal`: in an internal environment that means reachable from your network, where the gateway is. The server needs no new right or setting.

Make the gateway after `<domain>` is bound to the server, because its health probe asks for that name. Point the A records at it last, before [First sign-in](#9-first-sign-in).

### Resources and rights

| Resource | Must have |
|---|---|
| Subnet for the gateway | In the same virtual network, with nothing but Application Gateways in it. Microsoft recommends /24 |
| Public IP address | Standard, static |
| Managed identity, gateway | User-assigned, attached to the gateway. Key Vault Secrets User on the certificate's vault, and nothing else |
| Three WAF policies | See [Firewall policies](#firewall-policies) |
| Application Gateway | Tier `WAF_v2`, in that subnet, with that address and identity. See [The gateway](#the-gateway) |

Whoever creates the gateway needs `Microsoft.Network/virtualNetworks/subnets/join/action` on the subnet, which Network Contributor includes.

If you put a network security group on the gateway's subnet, allow inbound 443 from your users, 65200-65535 from `GatewayManager` and everything from `AzureLoadBalancer`, and do not block outbound to the internet. If you put one on the apps subnet, allow inbound 443 and 31443 from the gateway's subnet, beside what Container Apps itself needs.

### The gateway

| Setting | Value |
|---|---|
| Certificate | The certificate's secret id in Key Vault, without a version. The gateway then takes a renewed one by itself, within about four hours |
| Listeners | Two, multi-site, HTTPS on 443 with that certificate: `<domain>`, and `*.<domain>`. Give the rule of `<domain>` the smaller priority number |
| Backend pool | The environment's static IP address. No private DNS zone is needed for it |
| Backend protocol | HTTPS on 443, with the certificate checked. A certificate from a public authority needs no root certificate here |
| Host name | Not overridden, and not picked from the backend. An app is bound as `<app>.<domain>` and sign-in returns there, so the name the client used must arrive |
| Health probe | A custom one: HTTPS, host `<domain>`, path `/healthz`. The default probe asks for `127.0.0.1`, which no app answers |
| Request timeout | 180 seconds. The default of 20 is too short for shipelle |
| Response buffering | Off: `globalConfiguration.enableResponseBuffering=false`. The dashboard's server-sent events need it. The portal cannot set it, and it holds for the whole gateway |

Both rules are path-based. Everything goes to the same pool, and these paths get settings of their own:

| Listener | Path | Request timeout | Request body inspection |
|---|---|---|---|
| `<domain>` | `/v1/*` | 3600 seconds | Off |
| `*.<domain>` | `/.auth/*` | 180 seconds | Off |
| Both | Everything else | 180 seconds | On |

- `/v1/*` is what the CLI calls. `shipelle exec` and `shipelle db connect` are WebSockets there, and the request timeout holds for WebSockets too. The bodies there carry secret values.
- `/.auth/*` is the sign-in of private apps, where tokens are posted.
- The rule for `/v1/*` cannot be narrower: the app's name is in the middle of a path such as `/v1/apps/<app>/secrets/<name>`, and a gateway takes `*` only at the end.

### Firewall policies

Every policy is enabled, in **Prevention** mode, with the OWASP managed rules: CRS 3.2 or later.

| Policy | Attached to | Differs in |
|---|---|---|
| General | The gateway | Request body inspection on |
| CLI | The path rule `/v1/*` | Request body inspection off, and the maximum request body limit not enforced, because a call to a service through shipelle may be up to 4 MiB |
| Sign-in | The path rule `/.auth/*` | Request body inspection off |

The policy of a path replaces the general one there, so set the mode and the rules in each.

With body inspection off, the firewall still checks the address, headers and cookies. When a rule matches, it logs what matched in clear text. Before you send the firewall's log anywhere, add log scrubbing rules to each policy for the request header `Authorization` and for the cookies.

When a call that should work is answered with 403 by the gateway, find its rule in the firewall's log, and exclude that field from that rule or turn that rule off, in that one policy. Leave the policy in Prevention mode. The CLI uses `PUT` and `DELETE`; if rule 911100 refuses them, turn it off in the CLI policy.

`shipelle exec` needs no exception for the default shell, `/bin/sh`: the CLI leaves it out of the request. Another shell, such as `--shell /bin/bash`, is still in the query, so the firewall may refuse it, for example with rule 932160.

### What does not work through it

| What | Why, and what to do |
|---|---|
| gRPC to an app from outside | The gateway always speaks HTTP/1.1 to the environment. Between apps of the environment gRPC still works, on an extra port |
| Server-sent events while response buffering is on | They arrive late or not at all. With buffering off, as above, they work, for the dashboard and for apps |
| A stream or WebSocket of an app that is silent for longer than the request timeout | The gateway ends it. Let the app send something more often than every 180 seconds; the dashboard does so every 25 |
| A request that takes longer than 180 seconds to answer | The gateway answers 504. A longer timeout helps little, because Container Apps ends a request after 240 seconds |
| A request body above 128 KB to an app | The firewall refuses it by default. Raise the limit in the general policy, to at most 2 MB, or do not enforce it. Files sent as `multipart/form-data` have a limit of their own, 100 MB by default |
| Inspection of what goes over a WebSocket | The firewall sees only the request that opens it |

Azure Front Door Premium is not an alternative: it does not support server-sent events, which the dashboard needs, and it closes a WebSocket that is idle for five minutes.

### Check the firewall

Do these from outside your network, before and beside [Check the install](#10-check-the-install). `<environment>` is the Container Apps environment.

| Check | Must give |
|---|---|
| `az containerapp env show -n <environment> -g <resource-group> --query "properties.[vnetConfiguration.internal, staticIp]"` | `true`, and a private address |
| `az role assignment list --assignee <gateway identity's principal id> --all --query "[].[roleDefinitionName, scope]"` | Key Vault Secrets User on the certificate's vault, and nothing else |
| `az network application-gateway show -n <gateway> -g <resource-group> --query "[sku.tier, globalConfiguration.enableResponseBuffering]"` | `WAF_v2` and `false` |
| The same with `--query "sslCertificates[].keyVaultSecretId"` | The certificate's secret id, without a version |
| The same with `--query "backendHttpSettingsCollection[].[protocol, requestTimeout, hostName, pickHostNameFromBackendAddress]"` | `Https` everywhere, 180 and 3600, no host name, and not `true` |
| `az network application-gateway waf-policy show -n <policy> -g <resource-group> --query "[policySettings, managedRules.managedRuleSets]"`, for each policy | `Enabled`, `Prevention`, the rule set, and `requestBodyCheck` as in the table above |
| `az network application-gateway show-backend-health -n <gateway> -g <resource-group>` | `Healthy` for every server |
| `dig +short <domain>` and `dig +short hello.<domain>` | The gateway's public IP address, both times |
| `curl https://<domain>/healthz` | `"env":"<env>"`, with no complaint about the certificate |
| `curl https://hello.<domain>/`, once the example app `hello` is deployed as `public` | The app, with no complaint about the certificate |
| `curl -s -o /dev/null -w '%{http_code}\n' -G --data-urlencode 'q=<script>alert(1)</script>' https://<domain>/healthz`, then the same for `https://hello.<domain>/` | `403`: the firewall blocks |
| `curl --max-time 20 https://<server-app>.<the environment's default domain>/healthz` | No connection: there is no way around the gateway |
| `printf x \| shipelle secrets set hello CHECK`, then `shipelle secrets unset hello CHECK` | Both work: the rules let the CLI's `PUT` and `DELETE` through |
| `shipelle exec hello -- /bin/sh`, left alone for four minutes, then a command in it | The session is still there |
| The dashboard, left open while you run `shipelle stop hello`, then `shipelle start hello` | Both changes show without a reload |
| A private app, opened in a browser | The sign-in returns to `https://<app>.<domain>` |
