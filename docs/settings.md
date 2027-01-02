# shipelle-server settings

Every setting the shipelle server reads is an environment variable listed here. The code holds no operator value: no subscription, tenant, client or workspace id, no registry, vault, Postgres, storage or container-apps name, and no operator host or email address. The operator's infrastructure code sets them on the server's container app (see [Provisioning belongs to the operator](#provisioning-belongs-to-the-operator)).

The server refuses to start while a required variable is unset. It exits 2 and names every missing variable in one line, for example:

```
shipelle-server: required settings not set: SHIPELLE_SERVER_PUBLIC_URL, SHIPELLE_SERVER_REGISTRY (each is described in docs/settings.md)
```

## Secrets

The server takes no secret value from an environment variable or a file. A secret is named by a Key Vault reference, a `*_NAME` (or `SHIPELLE_SERVER_ENTRA_SECRET`) setting that holds the name of a secret in the vault at `SHIPELLE_SERVER_VAULT_URL`, which the server reads with its managed identity. `SHIPELLE_SERVER_CLERK_SECRET_NAME` is the model. `SHIPELLE_SERVER_CACHE_DSN` is refused when it carries a password, whether in the string, in `PGPASSWORD` or in a password file.

## Required

| Variable | Meaning |
|----------|---------|
| `SHIPELLE_SERVER_VAULT_URL` | URL of the env's Key Vault, which holds the apps' secrets and the server's own (`https://<vault>.vault.azure.net`). |
| `SHIPELLE_SERVER_ENV` | Name of the env the server runs in, such as `dev`. The resource group must be tagged `Environment=<env>`. |
| `AZURE_CLIENT_ID` | Client id of the server's user-assigned managed identity, which every Azure call uses. |
| `SHIPELLE_SERVER_SUBSCRIPTION` | Id of the Azure subscription that holds the env. |
| `SHIPELLE_SERVER_RESOURCE_GROUP` | Name of the env's resource group, the only one the server reaches. |
| `SHIPELLE_SERVER_PUBLIC_URL` | Public URL of the shipelle server, such as `https://shipelle.example.com`. It is the dashboard's origin, the sign-in redirect and the `install.sh --from` URL the dashboard shows. |
| `SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN` | The one email domain whose verified addresses may sign in to the CLI and the dashboard, and that names people in `shipelle db users`. |
| `SHIPELLE_SERVER_REGISTRY` | Login server of the env's container registry, such as `<registry>.azurecr.io`, where apps push `apps/<app>`. The CLI learns it from `GET /v1/env`. |

## Optional

`<self>` is the name of the server's own container app. The server logs at start each part that is off because its settings are unset, as `off` with the part and the reason.

| Variable | Meaning | When unset |
|----------|---------|------------|
| `SHIPELLE_SERVER_STORAGE_ACCOUNT` | Name of the env's storage account for buckets and volumes. | `shipelle storage` and `shipelle volumes` are refused, naming this setting. |
| `SHIPELLE_SERVER_REDIS_URL` | Address of the env's Redis, as `rediss://<host>:<port>` or `rediss://<user>@<host>:<port>`, with `redis://` for one without TLS. The user is the one the server makes the apps' users as, by default `default`. The server does not start with a password in it or with an address it cannot read. What the Redis must have is in [install.md](install.md#redis). | `shipelle redis` is refused, naming this setting. |
| `SHIPELLE_SERVER_REDIS_PASSWORD_NAME` | Key Vault reference: the server's own secret holding the password of that user, read each time it is needed. | `redis-password`. |
| `SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX` | Prefix of the Entra application id URIs of the env's services: service `<name>` has audience `api://<tenant>/<prefix><name>`. The data service's audience derives from it unless `SHIPELLE_SERVER_DATA_AUDIENCE` is set. | `shipelle attach`, `shipelle data attach` and `shipelle proxy` are refused, naming this setting. |
| `SHIPELLE_SERVER_CLERK_ISSUER` | Clerk issuer URL for CLI and dashboard sign-in. | Read from the server's vault secret `<self>--clerk-issuer`; without either, sign-in is off. |
| `SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID` | Clerk OAuth client id of the `shipelle` CLI's device sign-in. | Read from the vault secret `<self>--clerk-cli-client-id`. |
| `SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID` | Clerk OAuth client id of the dashboard. | Read from the vault secret `<self>--clerk-dashboard-client-id`; without either, the dashboard is off. |
| `SHIPELLE_SERVER_CLERK_SECRET_NAME` | Key Vault reference: the server's own secret holding the Clerk dashboard client's secret. | `clerk-client-secret`. |
| `SHIPELLE_SERVER_AGENT_KEY_NAME` | Key Vault reference: the server's own secret holding the dashboard agent key. | `agent-key`. |
| `SHIPELLE_SERVER_ENTRA_CLIENT_ID` | Client id of the Entra app registration that private apps sign in with. | Private apps are refused. |
| `SHIPELLE_SERVER_ENTRA_TENANT_ID` | Entra tenant id, for private apps, the data service and `shipelle db connect`. | Those are off. |
| `SHIPELLE_SERVER_ENTRA_SECRET` | Key Vault reference: the name of the secret holding the Entra app registration's client secret. | `shipelle-entra-client-secret`. |
| `SHIPELLE_SERVER_ENTRA_LOGIN_URL` | Entra login endpoint. | `https://login.microsoftonline.com`. |
| `SHIPELLE_SERVER_GRAPH_URL` | Microsoft Graph endpoint. | `https://graph.microsoft.com`. |
| `SHIPELLE_SERVER_DB_CONNECT_CLIENT_ID` | Client id of the Entra public client that `shipelle db connect` signs in with. | `shipelle db connect` is refused. |
| `SHIPELLE_SERVER_POSTGRES_SERVER` | Name of the env's Postgres flexible server that `shipelle db` uses. | The env's only Postgres server; with several, `shipelle db` is refused. |
| `SHIPELLE_SERVER_POSTGRES_ADMIN` | Entra principal name the server administers Postgres as. | The administrator whose object id is the server's identity. |
| `SHIPELLE_SERVER_DEPLOYERS` | The people of the env, as comma-separated `<address>=<level>`, and its agents, as `agent:<name>=<level>`, with the level `reader`, `deployer` or `admin`: see [Who may do what](#who-may-do-what). `:<app>+<app>` after the level limits the entry to these apps: see [Limiting an entry to named apps](#limiting-an-entry-to-named-apps). The server does not start with an entry it cannot read. | No list: everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets, see or replace the key of the health proofs and change the company setting, which are for the admins. The server logs this at start. |
| `SHIPELLE_SERVER_ENV_BEFORE` | The name of the env before this one, such as `staging`. Setting it, or the next one, makes this env [guarded](#guarded-environments). **Guarded environments are not finished: set neither yet.** The server does not start with a value that is not the name of another env. | Not guarded, unless the next one is set: then every deploy of an app is refused, naming this setting. |
| `SHIPELLE_SERVER_ENV_BEFORE_KEY` | The public key of the health proofs of the env before this one: the line that `shipelle proof-key` prints there. It is no secret. The server does not start with a value that is not such a key. | Not guarded, unless the one above is set: then every deploy of an app is refused, naming this setting. |
| `SHIPELLE_SERVER_ADMINS` | Comma-separated email addresses of the admins, who may change the company setting and use the server's own secrets. Not used while `SHIPELLE_SERVER_DEPLOYERS` is set: its people with the level `admin` are the admins. | Read from the vault secret `<self>--admins`; without either, no one may. |
| `SHIPELLE_SERVER_APP_IDENTITIES` | Comma-separated resource ids of the user-assigned identities an app may name in `identities` in `deploy/app.toml`. The server's own identity needs Managed Identity Operator on each. | No app may name one. |
| `SHIPELLE_SERVER_SHARED_IMAGES` | Comma-separated repositories of the registry that a [limited entry](#limiting-an-entry-to-named-apps) and an app token may read besides their own, such as `apps/base,tools/build`: at most 100 whole names, without the registry, a tag or a pattern. The server does not start with a name it cannot read. | They read only the images of their own apps. |
| `SHIPELLE_SERVER_SANDBOX_GROUPS` | Comma-separated Azure sandbox groups of the env, each as `<region>/<sandbox group>`, such as `australiaeast/workers`. The groups are in `SHIPELLE_SERVER_RESOURCE_GROUP`. `shipelle apps` and the dashboard then show their sandboxes, and `shipelle deploy` puts an app with `type = "sandbox"` in the first group. The server's identity needs a right on each group: see [Sandboxes](#sandboxes). The server does not start with an entry it cannot read. | No sandboxes are shown, the server asks Azure for none, and the deploy of a sandbox is refused, naming this setting. |
| `SHIPELLE_SERVER_SANDBOX_MAX_COUNT` | The highest number of sandboxes in the first group of `SHIPELLE_SERVER_SANDBOX_GROUPS`, as a whole number of at least 1. The deploy of one more is refused: see [Limits](#limits-on-sandboxes). The server does not start with another value. | No limit on the number. |
| `SHIPELLE_SERVER_SANDBOX_MAX_CPU` | The most cpu of one sandbox, in cores as in `deploy/app.toml`, such as `4`. The deploy of a larger one is refused. The server does not start with a value that is not a number above 0. | No limit but Azure's. |
| `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY` | The most memory of one sandbox, in Gi as in `deploy/app.toml`, such as `8Gi`. The deploy of a larger one is refused. The server does not start with a value that is not a size above 0 in Gi. | No limit but Azure's. |
| `SHIPELLE_SERVER_APP_MAX_COUNT` | The highest number of container apps that shipelle makes in the env, as a whole number of at least 1. The deploy of one more new app is refused: see [Limits on container apps](#limits-on-container-apps). The server does not start with another value. | No limit on the number. |
| `SHIPELLE_SERVER_APP_MAX_CPU` | The most cpu of one replica of a container app, in cores as in `deploy/app.toml`, such as `2`. A larger one is refused. The server does not start with a value that is not a number above 0. | No limit but Azure's. |
| `SHIPELLE_SERVER_APP_MAX_MEMORY` | The most memory of one replica of a container app, in Gi as in `deploy/app.toml`, such as `4Gi`. A larger one is refused. The server does not start with a value that is not a size above 0 in Gi. | No limit but Azure's. |
| `SHIPELLE_SERVER_APP_MAX_REPLICAS` | The highest maximum of replicas of one container app, as a whole number of at least 1. A higher one is refused. The server does not start with another value. | No limit but Azure's. |
| `SHIPELLE_SERVER_SANDBOX_URL` | Endpoint of the sandbox data plane, for every group. | `https://management.<region>.azuredevcompute.io`, with the region of each group. |
| `SHIPELLE_SERVER_DATA_APP` | Name of the data service app. | The `shipelle data` commands say that no data service is configured. |
| `SHIPELLE_SERVER_DATA_AUDIENCE` | Entra audience of the data service. | `api://<tenant>/<SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX><SHIPELLE_SERVER_DATA_APP>`. |
| `SHIPELLE_SERVER_DATA_URL` | URL of the data service. | `https://` and the data app's own internal host name. |
| `SHIPELLE_SERVER_PUBLISHED_APPS` | Comma-separated names of the apps published as services to other apps. | Only the data app. |
| `SHIPELLE_WILDCARD_CERTIFICATE_ID` | Resource id of the env's wildcard certificate for app domains. | Apps get only their Azure host name, and `shipelle domains sync` binds nothing. |
| `SHIPELLE_APP_DOMAIN` | DNS domain under which apps get `<app>.<domain>`. | The domain the wildcard certificate is for. |
| `SHIPELLE_SERVER_REGISTRY_URL` | Data-plane URL of the env's registry, also for finding the digest of an image in it. | `https://<SHIPELLE_SERVER_REGISTRY>`. |
| `SHIPELLE_SERVER_ARM_URL` | Azure Resource Manager endpoint. | `https://management.azure.com`. |
| `SHIPELLE_SERVER_LOGS_URL` | Log Analytics query endpoint. | `https://api.loganalytics.io`. |
| `SHIPELLE_SERVER_SMOKE_JOB` | Name of the env's smoke-test job. | `shipelle test` says the smoke test is not configured. |
| `SHIPELLE_SERVER_ISOLATION_JOB` | Name of the env's isolation-test job. | `shipelle test` says the isolation and control tests are not configured. |
| `SHIPELLE_SERVER_DIST` | Directory of the CLI builds served under `/download/`. | `/dist`. |
| `SHIPELLE_SERVER_ADDR` | Address the server listens on. | `:8080`. |
| `SHIPELLE_SERVER_BACKEND_ADDR` | Address of the dashboard's internal gRPC backend. Only a loopback host is accepted. | `127.0.0.1:8081`. |
| `SHIPELLE_SERVER_CACHE_DATABASE` | Postgres database of the dashboard cache. | `shipelle_dashboard`. |
| `SHIPELLE_SERVER_CACHE_DSN` | Password-less Postgres connection string of another dashboard cache (the e2e harness). A password is refused. | The cache database on the env's Postgres, as the server's Entra identity. |
| `SHIPELLE_SERVER_COLLECT_EVERY` | How often the dashboard collects every app, as a duration of at least `10s`. | `30s`. |
| `SHIPELLE_SERVER_REFRESH_GAP` | Shortest gap between two dashboard refreshes, as a duration. | `5s`. |

## Set by the platform

| Variable | Meaning |
|----------|---------|
| `CONTAINER_APP_NAME` | Name of the server's own container app, such as `shipelle`, which names its own vault secrets `<self>--<name>`. Azure Container Apps sets it. |
| `IDENTITY_ENDPOINT`, `IDENTITY_HEADER` | The managed identity endpoint. Azure Container Apps sets them. |

## Provisioning belongs to the operator

The settings above are everything the server reads. What it takes to create the resources they name is not among them: the subscription and resource group, the managed identity and its role assignments, the Key Vault and the secrets in it, the registry, the storage account, the Postgres server, the container-apps environment, DNS and the wildcard certificate, the Clerk and Entra registrations, and whichever secret store or pipeline the operator fills the vault from. The operator provisions those with their own infrastructure code and passes the server only the names and ids above.

That boundary is deliberate:

- **The server cannot use them.** It runs with a managed identity scoped to one resource group. It never creates an Azure resource outside it, never writes DNS, and never calls the operator's secret store, so a setting for any of those would be configuration with no reader.
- **They differ per operator.** One operator keeps secrets in a separate secret manager and syncs them into Key Vault, another writes Key Vault directly; one names resources by region, another does not. Putting that choice in the server would compile one operator's layout into everyone's binary, which is what this document exists to prevent.
- **Secrets stay out of reach.** The server reads a secret only by its Key Vault name. A credential for the operator's provisioning tooling would be a secret value in the server's environment, which [Secrets](#secrets) forbids.

So the server documents what it needs, refuses to start without it, and leaves how it gets there to the operator.

## The server's own secrets

The server reads its own secrets from the vault, each as `<self>--<name>`. Only an admin reads, lists or changes them, in the CLI and on the dashboard. Everyone else and every app token is refused with 403, and so is everyone while there is no admin: [install.md](install.md#9-first-sign-in) says how the first one is named. An admin sets one with shipelle itself, the value on stdin:

```sh
shipelle secrets set <self> clerk-client-secret --stage < <file>
```

The server's app is protected, so a change is staged and never rolled out by `shipelle secrets deploy`; the server reads it when it next starts, with `shipelle restart <self>` or `shipelle release`. Only an agent's `sign-in-<name>` counts at once, with no restart. `shipelle secrets list <self>` shows each one's digest.

| Secret | Holds |
|--------|-------|
| `clerk-client-secret` | The Clerk dashboard client's secret. Without it the dashboard is off. |
| `clerk-issuer`, `clerk-cli-client-id`, `clerk-dashboard-client-id` | The Clerk settings of the same names, when their variables are unset. |
| `admins` | The admins, when `SHIPELLE_SERVER_DEPLOYERS` and `SHIPELLE_SERVER_ADMINS` are both unset. |
| `agent-key` | The dashboard's agent key. Without it no key is admitted. |
| `sign-in-<name>` | The credential of the agent `agent:<name>`: see [Agents that sign in](#agents-that-sign-in). The server reads it on each call, so a change counts at once. |

The server writes other entries to the same vault for itself: `shipelletoken--<id>` holds the hash of an app's token, `shipellesetting--proof-key` the key that signs [health proofs](#health-proofs), `shipellesetting--request-<app>` the open [request](#guarded-environments) of an app, other `shipellesetting--<...>` the agent settings, the operator-only marks, the list of each app's releases and the `deploy/app.toml` of each, `global--<name>` a global secret, and the secret named by `SHIPELLE_SERVER_ENTRA_SECRET` the Entra client secret. `shipelletoken`, `shipellesetting` and `global` are therefore not app names.

## Sign-in

- From a person, the server accepts only an access token from the configured Clerk issuer, made for one of its two client ids, and asks Clerk for the person's address with it. An unverified address, another domain and an impersonated session are refused. The answer is kept for at most 5 minutes, so a revoked sign-in stops within that time. What a person may then do is set by [their level](#who-may-do-what).
- `shipelle check login` checks, without signing anyone in, that the issuer answers, that it has signing keys, that it refuses a call with no token, that the CLI client can start a sign-in, and that the dashboard client's secret is right.
- A dashboard session is a sealed cookie, and its key comes from the dashboard client's secret. The server stores no sessions, so a restart signs nobody out, and **rotating that secret signs everyone out**.

## Who may do what

`SHIPELLE_SERVER_DEPLOYERS` names the people of the env with a level each, such as `ann@example.com=admin,bob@example.com=deployer,cat@example.com=reader`. Each level includes the one before it.

| Level | May |
|---|---|
| `reader` | See apps, their status and logs, the names of secrets, databases, buckets, volumes, tokens and settings. It changes nothing and reads no secret value |
| `deployer` | Also create, deploy, scale, stop and destroy apps, read and set their secrets, open sessions in apps and databases, make app tokens, and get [health proofs](#health-proofs) |
| `admin` | Also run `shipelle release`, delete databases with `shipelle db delete`, change the company setting, read and change the server's own secrets, and see the public key of the health proofs and have the key replaced |

- A refusal is a 403 that names the person's level and the one that is needed. The dashboard follows the same levels.
- A person who is not on the list may sign in, but every `/v1` call except `GET /v1/auth/config`, and every dashboard page, is refused.
- An app token works only while the person who made it is on the list as a deployer or an admin, and only while its app is inside [their limit](#limiting-an-entry-to-named-apps), if they have one. A token with the scope `start-stop`, which only starts and stops the apps that it names, needs no entry on the list either, and works for each of its apps by the same rule.
- The list is read from the environment only, never from the vault, so nobody changes it through shipelle. A change counts when the server starts again, which Azure does when the variable changes.
- While it is unset, everyone who signs in may do everything, `shipelle release` included, except use the server's own secrets, see or replace the key of the health proofs and change the company setting, which are for the admins.

### Limiting an entry to named apps

**Limits are not finished. Do not use them to separate teams.** A limited entry may run, deploy and open the apps that it names, make app tokens for them, and use the databases and services that they are attached to. None of this was tried in a real environment yet.

App names after the level, behind a colon and joined with `+`, limit a person or an agent to these apps: `bob@example.com=deployer:web+orders-api`, `cat@example.com=reader:web` or `agent:deploy-bot=deployer:web`. An entry without a colon after its level has no limit.

| A limited entry | |
|---|---|
| May use | `shipelle env`, which also shows the limit, `shipelle check login`, `shipelle settings`, and `GET /v1/me`, which also shows the limit |
| Sees in `shipelle apps` | Every app and sandbox. Of those outside the limit only the name, the type, the size, the state and the tags. A sandbox that shipelle did not deploy has its id, group and region in place of a name |
| Reads | Of the apps inside the limit: the status and logs, the runs of their schedules, their releases, the names of their secrets and the access of these, their volumes and their buckets. The names of the global secrets and their access |
| Changes, as a deployer | The apps inside the limit: create, scale, restart, stop, start and destroy, their secrets and the access of these, their domains, volumes, buckets and Redis, and `shipelle images prune`. A deployer also reads the values of their secrets. A reader changes nothing |
| Deploys, as a deployer | The apps inside the limit, also one that does not exist yet: `shipelle deploy` as a container app or a sandbox, with `--canary` too, and `shipelle releases rollback`. See [What a limited entry may deploy](#what-a-limited-entry-may-deploy) |
| Runs commands, as a deployer | `shipelle exec` in the apps inside the limit. It is refused in a container app while the code of the app, or of one of its schedules, can still use the identity that Azure pulls images with. The answer says what to do: someone without a limit deploys the app, or you restart the server. A sandbox takes commands without this condition |
| Signs Docker in, as a deployer | `shipelle auth docker` gives one sign-in that pushes and pulls the images of the apps inside, pulls the shared images, and reaches nothing else. With `--app` it is for one app. See [The registry sign-in of a limited entry](#the-registry-sign-in-of-a-limited-entry) |
| Makes app tokens, as a deployer | `shipelle tokens create`, `list` and `revoke` for the apps inside the limit, also to revoke a token that someone else made. A limited reader only lists them. See [App tokens and a limit](#app-tokens-and-a-limit) |
| Asks for deploys to a guarded environment | As it deploys: `shipelle deploy` makes the request. `shipelle requests` shows those of the apps inside the limit, also to a reader |
| Gets health proofs, as a deployer | `shipelle prove` for the apps inside the limit |
| Uses databases | Those that an app inside is attached to with `shipelle db attach`: `shipelle db list`, `shipelle db backup list` and `shipelle db users list`, and as a deployer `shipelle db connect`, for a person with a role of their own, and `shipelle db detach` from an app inside. The users of such a database can be apps outside. See [Databases, services and proxy of a limited entry](#databases-services-and-proxy-of-a-limited-entry) |
| Uses services and data sets | `shipelle services` and `shipelle data` show the whole register. A deployer attaches one when the app and the service are both inside, detaches one from an app inside, and runs `shipelle proxy` as an app inside to a service that is inside or that the app is attached to |
| Sees in the dashboard | The same list, where an app outside has no link. The page, the load and the logs of the apps inside, with the names of their secrets. The page Data sources, with the databases that they are attached to, their buckets, every data set and whether there is a Redis, and of the attached apps only those inside. The settings, with the names of the global secrets. The install page. A deployer scales, restarts, stops, starts and deletes the apps inside there, and changes the access of their secrets and their own setting for agents |
| Is refused | Everything else, also for the apps inside: `shipelle db create`, `shipelle db attach`, `shipelle db delete`, and to add, change or remove a user of a database. The values of the global secrets and every change of them, and everything of the whole environment |

- A refusal is a 403 that names the limit and what the call was about, whether or not that app exists. The server reads nothing of the app before it refuses, and logs `denied`.
- Whose a bucket or a domain is, the server knows only from Azure, so it reads that first. It changes nothing, and the 403 names the bucket or the domain and not the app that has it. A bucket that does not exist gets the same answer when it is to be destroyed, and so does a domain that the app does not have when it is to be removed.
- `shipelle destroy` by a limited entry, and Delete in the dashboard, keep the registry repository of the app when something else runs an image of it: another app, a job or a sandbox. They also keep one that is a shared image. All else of the app is removed. The answer says that the repository is kept, in `repositoryKept` and `repositoryKeptReason` with `--json`, and not what runs the image. Someone without a limit removes it with `shipelle destroy` for the same name. When the server cannot read which images are in use, it refuses the destroy and removes nothing.
- **While any entry is limited, the server deploys every container app differently, whoever deploys it.** The app runs its image by digest, so an image that is pushed again under the same tag does not reach it, and a deploy is refused when the registry does not give the digest. The code of the app and of its schedules can no longer use the identity that Azure pulls images with. Its other identities stay as they are.
- **`image` then includes the digest.** In `shipelle status <app> --json` and `shipelle apps --json`, `image` of a container app is `<registry>/apps/<app>:<tag>@sha256:<digest>` from its next deploy on, and `<registry>/apps/<app>:<tag>` again from the next deploy after the last limit is gone. Scripts should read the tag from its own field, `tag`, which is the same in both cases, and not from the end of `image`. The digest is in `digest`, which is left out when `image` has none.
- When the server starts with a limited entry, it also keeps that identity from the apps inside a limit that already run and that shipelle made, and from their schedules. It logs each one as `pull identity kept from the code`, and each that it could not change as an error `pull identity`. Someone without a limit then deploys that app, or you restart the server. An app that has the setting keeps it, also after the last limit is gone.
- A name matches one whole app name: `web` does not match `web-admin`, and there are no patterns. Case and spaces around a name do not count. The app need not exist yet, and the server does not say when it does not.
- The server does not start, and ends with code 2 and one line that names the setting and the entry, for an empty name, something that is not an app name, a reserved name such as `global`, the server's own app, a name given twice, a limited `admin`, or more names than the limit holds, which is at most 100. Azure then keeps the old revision with the old list, so look at the server's log after a change, and let the limited person run `shipelle env`.
- The dashboard's agent key is on no list, so a limit does not reach it: its holder reads the page, the load and the logs of every app, and the page of all data sources. Do not give it to a limited person or agent.
- Repositories in `SHIPELLE_SERVER_SHARED_IMAGES` can be read by every limited deployer and by every app token. A limited entry cannot push one, unless it is also the repository of an app inside: then the right comes from that app, and whoever may push it changes the image for everyone. `shipelle images prune` by a limited entry is refused there. Someone without a limit pushes to `apps/<name>` as always, and you fill any other repository.
- A version of the server from before limits does not start with a limited entry. Before you go back to one, take the whole entry off the list: without its limit it would reach every app.

### What a limited entry may deploy

A deploy by a limited entry, or with an app token that one made, is refused with a 403 that names the setting, and nothing changes, when `deploy/app.toml` asks for more than the app may have:

- **`image`** must be the repository `apps/<app>` of this app or one of `SHIPELLE_SERVER_SHARED_IMAGES`, in the registry of `SHIPELLE_SERVER_REGISTRY`. `shipelle deploy --image` always runs an image of `apps/<app>`, whatever the file names.
- **`identities`** may only name what the app already has. Someone without a limit deploys the app with a new identity once, and the app keeps it. A new app has none.

`shipelle releases rollback` follows the same rules as they are now, for the image and the `deploy/app.toml` of that release. The other settings have no rule of their own. Without a limit nothing is refused for these reasons.

### The registry sign-in of a limited entry

- **An app can be left out.** While the code of an app inside, or of one of its schedules, can still use the identity that Azure pulls images with, a new image could read the whole registry. The sign-in then leaves that app out. The answer names it, in `leftOut` with `--json`, and says what to do: someone without a limit deploys it, or you restart the server. An app that shipelle did not make stays out. When only that app is asked for, or nothing else is left, the answer is a 403 that says the same.
- **The answer** names the repositories that can be pushed in `repositories`, joined by a comma and a space, and those that can only be read in `readOnly`.
- **The scope map** is named after its rights, so two entries with the same apps share one, and a changed limit or list of shared images gets another. At every `shipelle auth docker`, whoever runs it, the server removes the ones that no token uses and no entry needs.
- **A changed limit counts at the next sign-in.** One that was made before works for up to an hour more, with its old rights. [install.md](install.md#the-registry-sign-in-and-a-limit) says how to end it at once, and how many tokens and scope maps a registry holds.

### Databases, services and proxy of a limited entry

- **Someone without a limit makes the connection to what is outside.** They run `shipelle db attach`, and `shipelle attach` or `shipelle data attach` for a service outside, once, and the app keeps it. A role that `shipelle db users add` gave to an app is no attachment, so it does not open the database to a limited entry.
- **Which apps a database has, and what an app is attached to,** the server knows only from Azure, so it reads that first. The 403 names the database or the service that was asked for, not the app that has it, and is the same when there is none of that name.
- **The register of services and data sets is open to every entry.** It is what teams publish to each other.
- **No redirect.** For a limited caller the server does not follow a redirect of a service. `shipelle proxy` passes its status on, without the address.
- **A database outlives its app, and the rights of the app do not.** An app that is made again under the name gets none of them, and neither do its schedules. See [A database and an app that is made again](install.md#a-database-and-an-app-that-is-made-again).

### App tokens and a limit

- **A token carries the limit of the one who made it.** The server looks the maker up on every call. The rules for `deploy/app.toml` and for the images hold for the token as for its maker. The registry sign-in with a token is for its own app and the shared images, and is refused with 403 while a sign-in by the maker would leave that app out.
- **A limit that is added or narrowed later counts for the tokens made before.** A token for an app that is now outside is refused with a 403 that names the limit. It works again when the app is inside again, so revoke a token that must not come back. A start-stop token for several apps goes on working for those that are still inside.
- **A limited deployer makes a start-stop token only for apps inside.** In `shipelle tokens list` they see the other apps of such a token only as a number. `shipelle tokens revoke` at an app inside ends the token for all of its apps.
- **A token that someone without a limit made is not held by a limit, whoever holds it.** It can deploy its app with an image of another app or with a new identity. Someone without a limit gives such a token to nobody who is limited. `shipelle tokens list` shows who made each token.

### Agents that sign in

An agent runs the CLI, or calls `/v1`, under its own name and level, with no browser and no person's sign-in. Its entry in `SHIPELLE_SERVER_DEPLOYERS` is `agent:<name>=<level>`, such as `agent:deploy-bot=deployer`. The name is up to 56 lowercase letters, digits and single hyphens. Its credential is `shipelleagent_<name>_<random>`, with 32 or more random characters.

1. Make the credential in a file that only you can read: `(umask 077 && printf 'shipelleagent_deploy-bot_%s' "$(openssl rand -hex 32)" > <file>)`.
2. An admin stores it: `shipelle secrets set <self> sign-in-deploy-bot --stage < <file>`.
3. Add `agent:deploy-bot=deployer` to `SHIPELLE_SERVER_DEPLOYERS`. Azure starts a new revision that reads the list.
4. Give the file to the agent, which sets `SHIPELLE_SERVER_URL` to the server and `SHIPELLE_TOKEN` to the credential, for example `SHIPELLE_TOKEN="$(cat <file>)" shipelle apps`. A call to `/v1` without the CLI sends it as `Authorization: Bearer <credential>`, with the header `X-Shipelle-Client`.

- The agent may do what its level allows and is refused the rest with 403, as a person is. The log names it as `agent:<name>`, never its credential.
- It always counts as an agent for secret values: the company setting holds for it, and it never reads an operator-only secret. It cannot sign in to the dashboard or use `shipelle db connect`.
- **Remove:** take its entry off the list. Every call from it is then refused, and so are the app tokens it made. The other entries are not affected.
- **Rotate:** store a new credential in the same secret. The old one stops at once. `shipelle secrets unset <self> sign-in-<name> --stage` ends it without another.
- While `SHIPELLE_SERVER_DEPLOYERS` is unset, no agent can sign in, and the app tokens an agent made are refused.

## Health proofs

**Guarded environments are not finished. Make no environment a guarded one yet.** The server makes the proofs, and the server of a [guarded environment](#guarded-environments) checks them. Making them needs no setting, and an environment where nobody asks for a proof or for the public key does not change.

- **The proof.** `shipelle prove <app> <guarded environment>` gives a signed statement that the app's serving revision runs an image digest and is healthy. It names this environment, the guarded one, the app, the digest, the revision, when it was made and when it ends, 24 hours later. It holds no secret. A deployer may ask for it, and so may a deploy token of the app.
- **Refused.** An app that is not healthy, is stopped, runs another digest than `--digest` names, divides its traffic between two releases, runs as a sandbox, or is [protected](#running-a-server). So is an app that runs its image by tag, which every deploy does while no entry is limited: a tag can move. `shipelle releases rollback <version> -a <app>`, with the version that serves, runs the same release by its digest.
- **The key.** The server makes an Ed25519 key when a proof or the public key is first asked for, and keeps it in its vault as `shipellesetting--proof-key`. No command, page or log shows it, and the commands for secrets refuse it. That first call takes about 30 seconds: the server waits until no other server, such as the old one during an update, can still be writing a key, and both then use the same one.
- **The public key.** `shipelle proof-key` shows it to an admin, as one line of base64 (the DER form of a SubjectPublicKeyInfo). That line is what an operator gives to the server of the guarded environment, as `SHIPELLE_SERVER_ENV_BEFORE_KEY`.
- **Replace the key.** An admin runs `shipelle proof-key replace`, which also takes about 30 seconds and prints the new public key. New proofs are signed with the new key. A proof by the old one stays valid for whoever still trusts the old public key, until it ends. Key Vault keeps the old key as an earlier version of the entry, which the server no longer reads.
- **The format.** A proof is a JWT signed with EdDSA, with the type `shipelle-health-proof` and the claims `iss`, `aud`, `app`, `digest`, `revision`, `iat` and `exp`.

## Guarded environments

**Guarded environments are not finished. Make no environment a guarded one yet.** Nothing can approve a request yet, and there is no emergency deploy, so a guarded environment takes no deploy at all.

- **What makes one.** `SHIPELLE_SERVER_ENV_BEFORE` or `SHIPELLE_SERVER_ENV_BEFORE_KEY` on its server. Only an operator sets them, in Azure. While one of the two or `SHIPELLE_SERVER_DEPLOYERS` is missing, every deploy of an app is refused, and the answer names what is missing. At its start the server logs `guarded environment`.
- **A deploy makes a request.** The server finds the digest of the tag in its own registry and checks the proof: its signature, the two envs, the app, the digest and its end. A valid one makes a request, and nothing is deployed. Without one nothing is made, and the answer names the reason.
- **What needs one.** [SPEC.md](SPEC.md#what-needs-a-request) has the table. A canary and a sandbox are refused. Only a release that was healthy in this env is put back.
- **Where a request is.** In the server's vault, one for each app, as `shipellesetting--request-<app>`. So it outlives a restart. It ends with its proof, with a newer request for the app, when the app is destroyed, and when the operator takes the public key away.
- **Who sees it.** `shipelle requests` lists the open ones for everyone who may read, a limited entry those of its own apps.
- **Apps that run by tag.** Pin each app before its env is guarded, with `shipelle releases rollback <version> -a <app>` and the version that serves. Otherwise a tag that moves brings another image to the app when Azure starts a replica, and the server cannot refuse that.

## The dashboard

- A collector reads every app every `SHIPELLE_SERVER_COLLECT_EVERY`, and after each change the server makes. Pages are drawn from what it collected, never from Azure directly, except an app's logs and its load. When a collect fails, the pages keep the last good data and say so.
- What it collects is kept in the database `SHIPELLE_SERVER_CACHE_DATABASE` on the env's Postgres, which the server creates itself. Without Postgres it is kept in memory and collected again after a restart. The log line `dashboard.cache` says which, `postgres` or `memory`, and `dashboard.collect` records each collect.
- An app's page shows its load of the last hour, from the metrics that Azure Monitor keeps for the container app: requests, those answered with a 5xx status, response time, CPU and memory of a replica, and the most replicas that one revision had. When Azure does not give them within 5 seconds, the rest of the page is shown and says that the metrics are missing, and the server logs the reason as `app.load`. The page of an app that runs as a sandbox shows no load.
- The page Data sources lists the Postgres databases, the Redis, the buckets and the data sets of the environment, each with the apps that are attached to it and whether it answers. An app's page names those that the app is attached to. Both only show: `shipelle db`, `redis`, `storage` and `data` attach and detach, and the operator makes the servers. No password, key or address is shown.
  - **Answers** is `yes`, `no` or `not checked`, from one try of at most 5 seconds in each collect. The server signs in to Postgres, sends the Redis a `PING`, asks the storage account without a key, and reads the page of each data set. A database has the answer of its server, and a bucket that of its storage account. `not checked` means that the server cannot try: it is not an administrator of that Postgres server, or has no password for the Redis.
  - When a kind cannot be read, the page says so, and the log line `dashboard.sources` gives the reason. After a restart the page says that nothing has been read, until the first collect.
- When the dashboard is off, `/` answers 404, the log line `dashboard off` gives the reason, and the CLI works as before.

### Sandboxes

With `SHIPELLE_SERVER_SANDBOX_GROUPS` set, `shipelle apps` and the Apps page list the sandboxes that shipelle deployed among the apps, with the type `sandbox`, and each other sandbox in those groups in a table of its own with its id, group, labels, size, state and age, as far as Azure gives them. Shipelle changes only the sandboxes that it deployed, by the name of their app: a command that changes an app is refused for a sandbox's id. The server reads the groups again before each such command. For a group that it cannot read within 5 seconds it goes by the last list it has, so an app can still be changed while Azure does not answer for sandboxes.

- **The right to show.** Give the server's identity, on each group, a custom role with only the data action `Microsoft.App/sandboxGroups/sandboxes/read`. The built-in role Container Apps SandboxGroup Data Owner works too, but it also permits creating, deleting and running commands in sandboxes, which showing them does not need.
- **The rights to deploy.** Only for apps with `type = "sandbox"`, and only on the first group, the server's identity also needs the data actions `Microsoft.App/sandboxGroups/sandboxes/write`, `Microsoft.App/sandboxGroups/sandboxes/delete`, `Microsoft.App/sandboxGroups/diskimages/read`, `Microsoft.App/sandboxGroups/diskimages/write` and `Microsoft.App/sandboxGroups/diskimages/delete`. `shipelle stop`, `start` and `exec` need `Microsoft.App/sandboxGroups/sandboxes/stop/action`, `Microsoft.App/sandboxGroups/sandboxes/resume/action` and `Microsoft.App/sandboxGroups/sandboxes/executeCommand/action`. That group must also carry the pull identity as a user-assigned identity, because Azure builds the disk image with it. Shipelle keeps that identity out of the sandboxes it makes; any other identity of the group is available in them.
- **What shipelle makes.** For each deploy a disk image and a sandbox, both with the labels `shipelle-env`, `shipelle-app` and `shipelle-revision`, by which shipelle finds its own. Do not set these labels yourself. The app's vars and secrets are the sandbox's environment variables, and whoever may run commands in the group's sandboxes can read them.
- **Snapshots.** Azure keeps a snapshot of a sandbox that is stopped, with what was in its memory. When shipelle removes a sandbox, it removes its snapshots too, which needs `Microsoft.App/sandboxGroups/snapshots/read` and `Microsoft.App/sandboxGroups/snapshots/delete`. Without the right to read them they stay, and the server logs `sandboxes.snapshots`.
- **Changing the first group.** Shipelle looks for its sandboxes only in the first group. Destroy them before you put another group first.
- **A group that cannot be read.** The apps are still shown. `shipelle apps` and the Apps page name the group and the reason, and the server logs it as `sandboxes.list`. When only the disk images cannot be read, the sandboxes are listed without their image, and the server logs `sandboxes.images`.
- The sandboxes are kept in memory only. After a restart the Apps page says that they have not been read, until the first collect.

### Limits on sandboxes

`SHIPELLE_SERVER_SANDBOX_MAX_COUNT`, `SHIPELLE_SERVER_SANDBOX_MAX_CPU` and `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY` limit how many sandboxes the first group has and how large each may be. Each works without the others. A deploy above a limit is refused with 409, names the setting, and leaves no sandbox and no disk image.

- **What counts.** Every sandbox in the first group, also one that is stopped or suspended, because it can be started again, and one that shipelle did not make. The other groups are not counted.
- **An app that already runs as a sandbox** can be deployed again when the number is reached, because its new sandbox takes the place of the old one. Both run for a short time, until the new one is running and the old one is removed, so for that time the group has one more than the number for each such deploy. While both are there, both count for the deploy of another app.
- **Size.** The limits are compared with `cpu` and `memory` in `deploy/app.toml`, or with the default where they are not given: 0.5 cores, and 2Gi for each core. They also hold when an app is deployed again.
- **Two deploys at once.** The server counts before it builds the disk image, and again just before it makes the sandbox. When another app took the last place meanwhile, the deploy is refused then, and its disk image is removed.
- **A group that cannot be read.** With a limit on the number, no sandbox is made while the server cannot count.
- **What they do not limit.** They hold only for what shipelle deploys, and not for a sandbox that is made in Azure directly. They remove and stop nothing that is there, also when you lower them. They are not a limit on money: shipelle reads no price and no budget.

### Limits on container apps

`SHIPELLE_SERVER_APP_MAX_COUNT`, `SHIPELLE_SERVER_APP_MAX_CPU`, `SHIPELLE_SERVER_APP_MAX_MEMORY` and `SHIPELLE_SERVER_APP_MAX_REPLICAS` limit how many container apps shipelle makes and how large each may be. Each works without the others, and `shipelle env` shows those that are set. A deploy, `shipelle scale`, a scale in the dashboard, a rollback or a release that is put back that would go above one is refused with 409 before anything changes. The answer names the setting and its value, how much is used, and that the operator can raise it.

- **What counts.** The container apps with the tag `ManagedBy=shipelle`, also those that are stopped or protected. The server itself, apps that shipelle did not make, sandboxes and the jobs of schedules are not counted.
- **Two deploys at once.** The server counts an app from the moment that it starts to make it, so two new apps do not both take the last place. While it cannot count, it makes no new app.
- **Size.** The limits are compared with `cpu`, `memory` and `[scale]` in `deploy/app.toml`, or with the default where they are not given: 0.5 cores, 2Gi for each core, and as `max` the larger of `min` and 1.
- **An app that is above a limit that was set later** keeps running. Stop, start, restart, destroy, and a change of its secrets or what it is attached to, still work. So does a deploy or scale that makes it smaller, also when it is then still above the limit: its cpu, memory and maximum of replicas may not grow, and one of them, or the minimum of replicas, must be less. A deploy at the same size is refused.
- **A canary or a release that is put back** is measured when its revision is made, and again when that revision gets traffic, by the size that the revision has in Azure. If a limit was set in between, a revision above it gets no traffic unless it is no larger than the one that has the traffic. Larger and smaller always mean compared with the revision that has the traffic.
- **A rollback after a deploy that failed** goes back to a revision above a limit while that revision still runs, because nothing is added. When Azure has already stopped it, the rollback is refused unless it makes the app smaller.
- **What they do not limit.** For a short time during a deploy, and for the whole of a canary, an app has the replicas of two revisions, and each has the maximum of its own. An app that is made or changed in Azure directly is not refused. They are not a limit on money: shipelle reads no price and no budget.

### The agent key

An agent cannot sign in at a browser. With the agent key, a random value of 32 or more characters, it reads the dashboard: the Apps list, Data sources, each app's page, load and logs with its Secrets table read-only, Settings and the install page. Every action is refused with 403 and every `/v1` route with 401 (403 without the header `X-Shipelle-Client`), and no page shows a secret's value. Anyone who holds the key is the agent, so use it where that is acceptable, and not in production.

- **Turn on:** `(umask 077 && openssl rand -hex 32 > <file>)`, then `shipelle secrets set <self> agent-key --stage < <file>`, then restart the server. The log line `dashboard agent key` says whether it is on, and why not.
- **Use:** put `Authorization: Bearer <key>` in a file of mode 600 and name the file in `SHIPELLE_AGENT_HEADER_FILE`, so that the key is never on a command line.
  - `scripts/agent-check.sh https://shipelle.example.com <app>` loads the pages and proves the refusals.
  - `scripts/agent-browse.sh https://shipelle.example.com <app>` runs `tests/e2e/browser/live/agent.spec.ts` in a browser and saves screenshots in `SHIPELLE_AGENT_OUTPUT_DIR`, by default `./agent-browse-results`.
  - `scripts/page-time.sh --url <page> --key-file <file>` times a page; this file holds the key alone.
- **Rotate or turn off:** stage a new value, or `shipelle secrets unset <self> agent-key --stage`, then restart the server.

## Running a server

- **Protected apps.** The server refuses to deploy, stop, destroy, scale to zero or roll the secrets of its own app, of an app tagged `Protected=true`, and of an app that lacks the tag `ManagedBy=shipelle`, which it did not make.
- **Releases.** `shipelle release <vX.Y.Z>` sets the image of the server's own app to the tag and the digest that the registry gives for it, `<registry>/<repository>:<tag>@<digest>`, and changes nothing else. It stays within the repository the server already runs. When the tag is not there, or the registry gives no valid digest for it, nothing is released.
- **Entra client secret.** For private apps the server makes the client secret itself, as the credential `shipelle-server` on the application, valid 180 days. It checks it at start and every 6 hours, and 30 days before the end makes the next one, gives it to every private app and removes the old one. The log lines start `signin.secret`.
- **Wildcard certificate.** A renewal in place keeps its resource id, and nothing is to be done. A replaced certificate has a new id: set `SHIPELLE_WILDCARD_CERTIFICATE_ID`, then run `shipelle domains sync` once.
- **Registry tokens.** `shipelle auth docker` gets a registry token named `shipellepush-<...>` that lasts an hour, on the scope map `shipelle-apps-push`, `shipelle-app-<app>-push` for an app's deploy token, or `shipelle-limit-<32 hexadecimal digits>` for a [limited entry](#the-registry-sign-in-of-a-limited-entry). `shipelle destroy` uses one named `shipelledel-<...>` on `shipelle-apps-delete`. The server makes a missing scope map and removes its own expired tokens.
- **Postgres.** The server signs in as the Entra administrator whose object id is its own. It creates each database with three roles, `<db>_schema_admin`, `<db>_writer` and `<db>_reader`; no app and no person owns one. `shipelle db delete` deletes only a database that belongs to this administrator in Postgres and has the three roles, which is so for every one that shipelle created, in earlier versions too. It is refused when the server signs in as another administrator than the one that created the database. It removes the three roles as well, ends the open connections, and leaves the logins.
- **Storage.** A bucket's key is a signature bound to an access policy on its container, valid a year. The server looks every 5 minutes and, 30 days before the end, makes the next key and gives it to the app in a new revision. The old key ends 70 minutes after the server sees that the new revision serves. When that revision does not become healthy, the old key stays and the server tries again a day later. An app that is stopped, protected or being deployed is not changed: the server moves the end of its present key on, a week at a time, until it may give it a new one. A lease on the container keeps two servers from renewing the same key. The log lines are `storage.renew`, with the bucket and the app and never a key. Running `shipelle storage create` again replaces the key, and every old one stops working at once. The storage account's key never leaves the server.
- **Redis.** Each attached app has the Redis user `shipelle-app-<app>`, limited to keys and channels that start with `<app>:`. Redis gets only the SHA-256 of its password. The user has no command that lists the keys of others, changes the Redis or loads functions. Running `shipelle redis attach` again replaces the password. While the setting is set, `shipelle destroy` also removes the user of the app, and says so when the Redis does not answer. The server changes no other user.
- **Only shipelle calls the API.** Every caller of `/v1` must send the header `X-Shipelle-Client`, which the CLI fills with its version, also in a pipeline. A call without it is refused with 403 before its sign-in is looked at, the answer says how to install or update shipelle, and the log has a line `denied`. The one exception is a published service, which asks `GET /v1/data/attachments` with its own identity and needs no mark. A CLI of v0.6.0 or older does not send the mark, so it is refused until `shipelle update` has run; that command, `/healthz`, `/download/` and the dashboard work without the mark. A script that calls `/v1` by itself sends the header with any value. The mark is no protection: any client can send it, and it gives no right.
- **Agents and secrets.** The CLI sends `X-Shipelle-Agent` when it finds an agent's own marker in its environment. The client declares it, so it keeps an honest agent within the settings and is no defence against a dishonest one.
- **Downloads.** An image built with `--build-arg ARCHIVE_FROM=<server>` also carries the last `ARCHIVE_KEEP` versions of the CLI (5 by default) that this server offers, under `/download/v<version>/`.

Every change is one JSON line in the server's log with who asked, never a secret's value or a token. The names to search for:

| Area | `msg` |
|------|-------|
| Apps | `app.create`, `app.deploy`, `app.canary`, `app.rollback`, `app.scale`, `app.stop`, `app.start`, `app.restart`, `app.destroy`, `app.release` |
| Secrets and settings | `secret.set`, `secret.unset`, `secret.read`, `secrets.deploy`, `secrets.sync`, `secrets.export`, `secrets.access`, `settings.change` |
| Health proofs | `app.prove`, `proof.key.make`, `proof.key.show`, `proof.key.replace` |
| Requests of a guarded environment | `app.request`, with who asked, the token if there was one, the app, the digest, the SHA-256 of `deploy/app.toml`, and the env, revision and times of the proof |
| Tokens | `token.create`, `token.revoke`, `registry.token` |
| Databases | `db.create`, `db.delete`, `db.attach`, `db.detach`, `db.users.add`, `db.users.remove`, `db.connect.start`, `db.connect.end` |
| Storage | `storage.create`, `storage.renew`, `storage.destroy`, `volume.create`, `volume.destroy` |
| Redis | `redis.attach`, `redis.detach` |
| Services | `services.attach`, `services.detach`, `data.attach`, `data.detach`, `data.lookup`, `proxy` |
| Sessions in an app | `exec.start`, `exec.end` |
| The agent key | `dashboard.agent admitted`, `dashboard.agent refused` |

A refusal is logged under the same name followed by `refused`, or as `denied`.

## The shipelle CLI

The `shipelle` CLI compiles in no server. `install.sh --from <server>` runs `shipelle env add <server>`, which asks the server for its name and records it in shipelle's config file, `config.json` in shipelle's directory under the user config directory (`$XDG_CONFIG_HOME/shipelle` or `~/.config/shipelle` on Linux, `~/Library/Application Support/shipelle` on macOS, `%AppData%\shipelle` on Windows), as `{"default": "dev", "environments": {"dev": {"server": "<server>"}}}`. Another server is added beside it, and the default stays. `credentials.json` beside it holds one sign-in per server, as `{"servers": {"<server>": {...}}}`. `SHIPELLE_SERVER_URL` overrides the file. The CLI learns everything else, such as the subscription, the resource group, the registry and how to sign in, from the server.
