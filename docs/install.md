# Installing shipelle

This page is for the person or agent who installs shipelle in an Azure subscription. It names every resource, right, record and setting shipelle needs, and the order to make them in. Nothing outside this repository is needed to follow it.

Shipelle creates none of this itself and does not care which tool you use: Terraform, Bicep or the Azure CLI all work. Keep that code in your own repository. The values in angle brackets are yours, and none of them belongs in this one.

Contents: [What you decide](#1-what-you-decide) · [Azure resources](#2-azure-resources) · [Rights](#3-the-servers-rights) · [Entra](#4-entra) · [Clerk](#5-clerk) · [DNS and certificate](#6-dns-and-certificate) · [Image](#7-the-image) · [Server](#8-the-server) · [First sign-in](#9-first-sign-in) · [Check](#10-check-the-install) · [Update](#11-update-and-go-back) · [Problems](#12-known-problems)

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

The installer needs rights that the server never gets: create the resources below, assign roles, create an Entra application and grant it consent, and write DNS. Shipelle's users need no Azure or Entra rights.

## 2. Azure resources

Register these resource providers first: `Microsoft.App`, `Microsoft.ContainerRegistry`, `Microsoft.KeyVault`, `Microsoft.ManagedIdentity`, `Microsoft.Network`, `Microsoft.OperationalInsights`, `Microsoft.Storage` and, for databases, `Microsoft.DBforPostgreSQL`. If an Azure Policy limits resource types, it must also allow the child type `Microsoft.App/managedEnvironments/certificates`.

Everything goes in one resource group, because the server reaches no other.

### Required

| Resource | Must have | Why |
|---|---|---|
| Resource group | Tag `Environment=<env>` | The server compares the tag with its own name |
| Virtual network | A subnet delegated to `Microsoft.App/environments`, at least /27 and better /23, and one for private endpoints. A third, at least /28, delegated to `Microsoft.DBforPostgreSQL/flexibleServers`, if you want databases | Keeps the vault and Postgres off the internet |
| Log Analytics workspace | A daily cap is wise | `shipelle logs` reads it |
| Container Apps environment | Workload profiles with the `Consumption` profile, on the apps subnet, external load balancer, logs sent to the workspace above | The server and every app run here |
| Key Vault | RBAC authorization. Private endpoint in the endpoints subnet, private DNS zone `privatelink.vaultcore.azure.net` linked to the network, public access off | Holds every secret of every app, and the server's own |
| Container registry | Admin user off, anonymous pull off, public network access on, so developers can push. The Basic tier is enough, tokens and scope maps included | Holds `shipelle` (the server's image) and `apps/<app>` (what developers push) |
| Managed identity, server | User-assigned | What the server acts as |
| Managed identity, pull | User-assigned | What Container Apps pulls images as, for the server and for every app |
| Container app, server | See [The server](#8-the-server) | |

### By feature

Leave out what you do not want. The server starts without it and refuses only the commands that need it.

| Feature | Resource | Must have |
|---|---|---|
| `shipelle db`, and a dashboard cache that survives restarts | Postgres flexible server | Version 16 or later; 17 is what shipelle is tested on. Entra sign-in on, password sign-in off, private access through the delegated subnet, a private DNS zone linked to the network whose name ends in `.postgres.database.azure.com`, and the server's identity as an Entra administrator, by its principal (object) id. Shipelle makes the databases and roles, its own cache database included |
| `shipelle storage` and `shipelle volumes` | Storage account, StorageV2 | Any redundancy. Reachable from the Container Apps environment and by whoever holds a bucket's key, shared key access on, public blob access off, TLS 1.2, and soft delete for blobs, containers and shares. Shared keys are needed because Azure Files mounts and bucket keys depend on them |
| Private apps, which is the default access for an app | Entra application | See [Entra](#4-entra) |
| An app's own domain, with `shipelle certs` | None to create | The role App certificates in [Rights](#3-the-servers-rights), and an environment that is reachable from the internet. Azure makes and renews the certificate |
| `<app>.<domain>` addresses | Wildcard certificate on the Container Apps environment | See [DNS and certificate](#6-dns-and-certificate) |
| Sandboxes shown beside the apps | Azure sandbox groups (`Microsoft.App/sandboxGroups`) | In the resource group of the environment. Shipelle shows the sandboxes in them |
| Apps with `type = "sandbox"` | The first of those sandbox groups | The pull identity assigned to it as a user-assigned identity. Shipelle makes the disk images and sandboxes in it |
| `shipelle test` | Two manually started Container Apps jobs | See [The test jobs](#the-test-jobs) |

Shipelle does not use Redis, a deploy pipeline, a Front Door or a secret store of any other kind. Do not create them for shipelle.

## 3. The server's rights

Assign these to the **server** identity, at the scope shown and no wider.

| Role | Scope | For |
|---|---|---|
| Reader | Resource group | Finding what is there |
| Container Apps Contributor | Resource group | Creating and changing apps, exec, sign-in on private apps, address bindings |
| Key Vault Secrets Officer | The Key Vault | Secrets, tokens and settings |
| Log Analytics Reader | The workspace | `shipelle logs` |
| Managed Identity Operator | The pull identity | Giving each app the identity it pulls with |
| Registry token issuer (custom, below) | The registry | `shipelle auth docker`, deploy tokens, and removing images with `shipelle images prune` and `shipelle destroy` |
| Storage Account Contributor | The storage account | Buckets and volumes |
| Environment storage (custom, below) | The Container Apps environment | Mounting volumes |
| App certificates (custom, below) | The Container Apps environment | `shipelle certs`: a certificate for an app's own domain |
| Container Apps Jobs Operator | Each test job | `shipelle test` |
| Managed Identity Operator | Each identity in `SHIPELLE_SERVER_APP_IDENTITIES` | Letting an app run as an identity you allow |
| Sandbox reader (custom, below) | Each sandbox group in `SHIPELLE_SERVER_SANDBOX_GROUPS` | Showing its sandboxes |
| Sandbox deployer (custom, below) | The first sandbox group in `SHIPELLE_SERVER_SANDBOX_GROUPS` | Only for apps with `type = "sandbox"`: making, stopping, starting and removing their sandboxes, running commands in them, and removing their disk images and snapshots |
| Entra administrator of the Postgres server | The Postgres server, as principal type ServicePrincipal | `shipelle db` |

Assign to the **pull** identity: AcrPull on the registry, and nothing else.

The custom roles exist so the server gets no broader built-in one. These three have only actions, with no data actions:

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
| `SHIPELLE_SERVER_DEPLOYERS` | Comma-separated `<address>=<level>`, and `agent:<name>=<level>` for an agent | Who may use the environment. See [People](#people) |
| `SHIPELLE_SERVER_ADMINS` | Comma-separated addresses | The admins, when `SHIPELLE_SERVER_DEPLOYERS` is unset: who may change settings for everyone, and read and change the server's own secrets. One of the two is needed for [First sign-in](#9-first-sign-in) |
| `SHIPELLE_SERVER_STORAGE_ACCOUNT` | Storage account name | Buckets and volumes |
| `SHIPELLE_SERVER_ENTRA_TENANT_ID`, `SHIPELLE_SERVER_ENTRA_CLIENT_ID` | Tenant id, and the shared application's client id | Private apps. `shipelle db connect` and published services need the tenant id too |
| `SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID` | Client id of the second registration | `shipelle db connect` |
| `SHIPELLE_SERVER_APP_IDENTITIES` | Comma-separated resource ids | Identities apps may run as |
| `SHIPELLE_SERVER_SANDBOX_GROUPS` | Comma-separated `<region>/<sandbox group>` | Sandboxes shown beside the apps. Apps with `type = "sandbox"` run in the first group |
| `SHIPELLE_SERVER_SANDBOX_MAX_COUNT`, `SHIPELLE_SERVER_SANDBOX_MAX_CPU`, `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY` | A number, cores such as `4`, and a size such as `8Gi` | Optional limits on the sandboxes that shipelle deploys. See [Limits](settings.md#limits-on-sandboxes) |
| `SHIPELLE_SERVER_SMOKE_JOB`, `SHIPELLE_SERVER_ISOLATION_JOB` | Job names | `shipelle test` |
| `SHIPELLE_WILDCARD_CERTIFICATE_ID` | Resource id of the certificate on the environment | `<app>.<domain>` |
| `SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX` | A short prefix of your choice | Apps published as services to other apps. Each also needs a single-tenant Entra application with the identifier `api://<tenant id>/<prefix><app>` |

### People

Set `SHIPELLE_SERVER_DEPLOYERS` to name the people of the environment with a level each, for example `ann@example.com=admin,bob@example.com=deployer,cat@example.com=reader`. While it is unset, everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets and change the company setting, which are for the admins.

| Level | May |
|---|---|
| `reader` | See apps, their status and logs, the names of secrets, databases, buckets, volumes, tokens and settings. It changes nothing and reads no secret value |
| `deployer` | Also create, deploy, scale, stop and destroy apps, remove their old images, read and set their secrets, open sessions in apps and databases, and make app tokens |
| `admin` | Also run `shipelle release`, change the company setting, and read and change the server's own secrets |

Each level includes the one before it. Everyone who is not on the list is refused, and `SHIPELLE_SERVER_ADMINS` is not used, so give at least one person the level `admin`. The app tokens a person made stop working when they leave the list or become a reader. The list is only in the container app's environment: change it there, and Azure starts a new revision that reads it.

An agent that creates, deploys or removes apps by itself gets an entry of its own, such as `agent:deploy-bot=deployer`, and a credential that an admin stores: see [Agents that sign in](settings.md#agents-that-sign-in).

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
| `shipelle volumes create check -a hello` | Environment storage role |
| `shipelle exec hello -- /bin/true` | Exec |
| `shipelle storage destroy hello --confirm hello`, then `shipelle destroy hello --confirm hello` | Clean-up, including the image and the volume. The database `check` stays: shipelle has no command that removes one |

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
| The server refuses its own secrets with 403 | The person is not an admin, or there is none. See [First sign-in](#9-first-sign-in) |
| A person is refused with 403 that names a level or the people of the environment | `SHIPELLE_SERVER_DEPLOYERS` does not give them that level. See [People](#people) |
| `shipelle apps` says a sandbox group could not be read | The server's identity lacks the role Sandbox reader on that group, or `SHIPELLE_SERVER_SANDBOX_GROUPS` gives the wrong region or name. See [Rights](#3-the-servers-rights) |
| The deploy of a sandbox says there is no access to `diskimages` or `sandboxes` | The server's identity lacks the role Sandbox deployer on the first sandbox group. See [Rights](#3-the-servers-rights) |
| `shipelle stop`, `start` or `exec` on a sandbox says there is no access | The role Sandbox deployer lacks the data actions for `stop`, `resume` or `executeCommand`. See [Rights](#3-the-servers-rights) |
| `shipelle destroy` or a deploy leaves a snapshot in the sandbox group, and the server logs `sandboxes.snapshots` | The role Sandbox deployer lacks the data actions for `snapshots`. Add them, and remove the snapshot by hand |
| `shipelle logs` says it cannot show what a sandbox printed | Azure does not document how to read it. Let the program write to a file as well, and read that with `shipelle exec <app> -- cat <file>` |
| The deploy of a sandbox fails while its disk image is built | The first sandbox group does not carry the pull identity, or that identity lacks AcrPull on the registry |
| The server logs `app.deploy.late` with an error | A deploy of a sandbox failed or the server stopped while Azure still worked on a request. The disk image or sandbox with the revision in the log may be left. The next deploy of the app that succeeds, or its destroy, removes it |
| The dashboard is off | The log line `dashboard off` gives the reason, usually the client secret |
