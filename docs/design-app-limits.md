# Design: limiting a person or an agent to named apps

**Only stories 1 to 9 of [the stories](#the-stories-in-order) are built.** An entry can name apps, and a limited deployer runs them: it creates and operates them, by command and in the dashboard, and by command it also deploys them, puts a release or a revision back, and runs commands in them. The rules for `deploy/app.toml` hold for such a deploy. It sees the reduced list, and reads the apps inside as its level allows. While an entry is limited, every deploy keeps the pull identity from the code of the app and runs the image by digest. The registry sign-in writes only the images of the apps inside, and reads the shared images. A limited deployer makes, lists and revokes the tokens of the apps inside, and a token carries the limit of its maker on every call. It uses the databases, services and data sets that an app inside is attached to, attaches a service or a data set when both are inside, and detaches from the apps inside. For a limited caller the server follows no redirect of a service. Limits are not finished. Do not use them to separate teams. An entry written as this document describes stops the server of v0.8.1 from starting. [SPEC.md](SPEC.md) says how shipelle behaves; this document says what is planned beyond that.

It was written from the code of v0.8.1 and of `shipelle certs` and `shipelle redis`, which came after that version. What the code or Azure's documents did not settle is in [Not verified](#not-verified), and what only the owner can settle is in [Decisions for the owner](#decisions-for-the-owner).

Contents: [In short](#in-short) · [The setting](#the-setting) · [How the server decides](#how-the-server-decides) · [Routes](#every-route-of-the-server) · [Dashboard](#every-action-of-the-dashboard) · [Registry](#every-way-to-the-registry) · [What belongs to no app](#what-belongs-to-no-single-app) · [Tokens](#tokens) · [Ways out of an app](#ways-from-an-app-inside-to-one-outside) · [Registry sign-in](#the-registry-sign-in) · [Not verified](#not-verified) · [Trying it](#trying-it-in-a-real-environment) · [Decisions](#decisions-for-the-owner) · [Stories](#the-stories-in-order)

## In short

- An operator adds app names to an entry of `SHIPELLE_SERVER_DEPLOYERS`. An app that the entry names is **inside** its limit, and every other app is **outside**. Such an entry is a **limited** entry.
- Inside, the entry may do what its level allows. Outside, it sees the app in the list and nothing more.
- A limited entry makes no new connection from an app to something that belongs to no app or to an app outside. A person without a limit makes it once, and the app then keeps it. Redis is not counted here, because an app reaches only its own keys in it.
- What is not decided is refused: a route that does not say what it is about is closed to a limited entry.
- **The limit holds for what is done through shipelle. It is not a wall between running apps.** All apps of an environment share one network, and every app gets the global secrets. Teams that must not reach each other's running apps need an environment each.

## The setting

### How an entry is written

| Entry | Means |
|---|---|
| `ann@example.com=admin` | As today: no limit |
| `bob@example.com=deployer` | As today: no limit |
| `bob@example.com=deployer:web+orders-api` | Deployer of the apps `web` and `orders-api` only |
| `cat@example.com=reader:web` | Reads the app `web` only |
| `agent:deploy-bot=deployer:web` | The agent `deploy-bot`, deployer of `web` only |

- The limit follows the level after a colon. App names are joined with `+`, because the comma already separates entries.
- An entry is cut at its last `=`, as today (`ParsePeople` in `internal/server/people.go`), and what follows is cut at its first `:`. The colon of `agent:` is before the `=`, so the two are never confused.
- An entry names at most 100 apps, so that its registry rights fit in one scope map: see [The registry sign-in](#the-registry-sign-in).

### How names are matched

- A name matches one app, the whole name and nothing else. There are no patterns and no prefixes: `web` does not match `web-admin`. A pattern would let in every app that somebody names to fit it.
- Case and spaces around a name do not count, as for the rest of the entry today. App names are always lowercase.
- An app that runs as a sandbox is matched by the name of its app, never by the id of the sandbox.
- A name need not exist yet, and the server does not look. A misspelt name gives no access to anything that exists. The person sees it in `shipelle env`, which shows their limit.

### An entry that cannot be read

The server does not start. It exits with code 2 and one line that names the setting and the entry, as for every other entry today. This holds for:

| Entry | Why it is refused |
|---|---|
| `deployer:` or `deployer:web+` | An empty name. It must not mean "no limit" |
| `deployer:Web_1`, `deployer:web*` | Not an app name (`secretname.CheckApp` in `internal/secretname/secretname.go`) |
| `deployer:global`, `deployer:shipelletoken` | Reserved names. `global` would be the scope of the global secrets |
| `deployer:<self>` | The server's own app is outside every limit |
| `deployer:web+web` | A name given twice, as a person given twice today |
| `admin:web` | An admin cannot be limited: see below |
| More than 100 names | They would not fit in a scope map |

An admin cannot be limited, because each thing that only an admin may do is about the whole environment: the release of the server, the company setting and the server's own secrets. The last one holds the credentials of the agents, so a limited admin could store one for an agent without a limit and sign in as it.

**What Azure does then.** The new revision does not come up, and Azure keeps the old one serving, with the old list. So after a mistake in a new limit, the person still has the rights from before. The operator must look at the server's log after every change of the list, and `shipelle env` run by the limited person proves that the limit counts.

### An install without limits changes nothing

- An entry without a colon is read exactly as today, and so is an unset `SHIPELLE_SERVER_DEPLOYERS`.
- No answer, page, registry token, scope map or container app changes for a server whose list has no limited entry and that does not set the new `SHIPELLE_SERVER_SHARED_IMAGES`. Each change below that touches apps of other people is marked "while an entry is limited".
- One fault is corrected for everyone: a sandbox deploy that names the revision of another app is refused. No correct call does that. See [Ways out](#ways-from-an-app-inside-to-one-outside).

### Going back a version

A version from before the limit does not start with a limited entry, so it never reads one as an entry without a limit. Before going back, the operator takes the limited entries off the list. Removing only the limit would give the person every app.

## How the server decides

1. **One place.** `allow` in `internal/server/people.go` answers today whether a level is enough. It gets the app as well, and the caller carries their limit from then on. The dashboard's actions and the app tokens ask the same function.
2. **Each route says what it is about.** With its registration in `internal/server/server.go`, a route names one of: nothing of an app, the app in the path, the app in the body or the query, or the whole environment. A limited entry is refused at a route that says nothing, and a test fails for such a route.
3. **Refused before anything is read.** The check comes after the sign-in and before any call to Azure or the vault. An app that exists and one that does not get the same answer. For an app in the body it comes as soon as the body is read. Whose a bucket or a domain is, or which apps a database has, is known only from Azure, so there that is read first. What is outside and what does not exist then get the same 403, which names the bucket, the domain or the database and not the app that has it.
4. **The refusal** is 403 and names the limit, for example: `bob@example.com is limited to the apps orders-api, web in env dev by SHIPELLE_SERVER_DEPLOYERS, and this is about payments`. For something of the whole environment it ends `and this is about the whole environment`. It is logged as `denied`, as today.
5. **A limit counts when the server starts**, as the list does today. An open `exec` or `db connect` goes on until Azure stops the old revision of the server.

`GET /v1/me` and `GET /v1/env` give a limited caller the new field `apps`, and `shipelle env` prints it from the second, the only one it calls. Without a limit the field is not there.

## Every route of the server

All are registered in `internal/server/server.go`. The file given is the one that holds the handler. "Inside" means: as the level allows when the app is inside, otherwise 403. "Refused" means 403 for every limited entry.

### About the caller and the server

| Route | File | A limited entry may |
|---|---|---|
| `GET /healthz` | `internal/server/server.go` | Use it. It needs no sign-in and shows no app |
| `GET /v1/auth/config` | `internal/server/clerk.go` | Use it. It needs no sign-in and shows no app |
| `GET /v1/me` | `internal/server/read.go` | Use it. It also shows the limit |
| `GET /v1/env` | `internal/server/read.go` | Use it. It shows the environment and the caller's limit, which `shipelle env` prints, and nothing of an app |
| `GET /v1/settings` | `internal/server/settings.go` | Use it. It shows the caller's own setting and the company's |
| `POST /v1/checks/login` | `internal/server/logincheck.go` | Use it. It shows no app |
| `GET /download/{$}` | `internal/server/download.go` | Use it. It needs no sign-in |
| `GET /download/{file}` | `internal/server/download.go` | Use it. It needs no sign-in |
| `GET /download/{version}/{file}` | `internal/server/download.go` | Use it. It needs no sign-in |

### Apps

| Route | File | A limited entry may |
|---|---|---|
| `GET /v1/apps` | `internal/server/read.go` | See every app and sandbox. Outside, a row is [reduced](#what-the-list-shows). A start-stop token gets the rows of its own apps alone |
| `GET /v1/apps/{app}` | `internal/server/read.go` | Inside. The status shows the image, the identity, the ports and the revisions, which a row outside does not |
| `GET /v1/apps/{app}/logs` | `internal/server/read.go` | Inside |
| `GET /v1/apps/{app}/runs` | `internal/server/runs.go` | Inside. It shows the schedules of the app, and the result and output of their runs |
| `GET /v1/apps/{app}/releases` | `internal/server/releases.go` | Inside |
| `GET /v1/requests` | `internal/server/requests.go` | See the open requests of the apps inside. The others are left out |
| `GET /v1/requests/{request}` | `internal/server/requests.go` | Inside, by the app that the ID names. The 403 for an app outside is the same whether or not there is such a request |
| `POST /v1/apps/{app}/create` | `internal/server/registry.go` | Inside, also for a name that does not exist yet |
| `POST /v1/apps/{app}/deploy` | `internal/server/deploy.go`, `internal/server/sandboxdeploy.go` | Inside, with the [rules for the file](#the-rules-for-deployapptoml) |
| `POST /v1/apps/{app}/canary` | `internal/server/canary.go`, `internal/server/deploy.go` | Inside, with the [rules for the file](#the-rules-for-deployapptoml) |
| `POST /v1/apps/{app}/rollback` | `internal/server/rollback.go` | Inside. The failed revision must already be one of the app |
| `POST /v1/apps/{app}/releases/{version}/rollback` | `internal/server/releases.go` | Inside, with the [rules for the file](#the-rules-for-deployapptoml), as they are now, for the file that the release kept |
| `POST /v1/apps/{app}/scale` | `internal/server/operate.go` | Inside |
| `POST /v1/apps/{app}/restart` | `internal/server/operate.go` | Inside. A deployer may restart the server's own app today; a limited one may not |
| `POST /v1/apps/{app}/stop` | `internal/server/operate.go` | Inside |
| `POST /v1/apps/{app}/start` | `internal/server/operate.go` | Inside |
| `DELETE /v1/apps/{app}` | `internal/server/operate.go` | Inside. It removes only what carries the app's name: secrets, tokens, scope map, volumes, sandboxes, the Redis user, the certificates that shipelle made for its domains, the jobs of its schedules, and the repository. The repository [stays when others need it](#destroying-an-app-whose-images-others-use) |
| `GET /v1/apps/{app}/exec` | `internal/server/exec.go` | Inside, once the app is [kept from the pull identity](#ways-from-an-app-inside-to-one-outside) |
| `POST /v1/apps/{app}/exec` | `internal/server/sandboxoperate.go` | Inside |
| `POST /v1/apps/{app}/images/prune` | `internal/server/images.go` | Inside. It reads and removes only in `apps/<app>`, and keeps each image that any app runs, as today. Refused when `apps/<app>` is a [shared image](#shared-images) |

### Domains of an app

| Route | File | A limited entry may |
|---|---|---|
| `POST /v1/apps/{app}/certs/{domain}` | `internal/server/certs.go` | Inside. A domain that another app has, or has a certificate for, is refused already, but the message names that app (`addCert`, `checkRecords`). A limited caller gets a 403 that names only the domain, when the app that has it is outside. A domain that no app has goes to [the first app that adds it](#ways-from-an-app-inside-to-one-outside) |
| `DELETE /v1/apps/{app}/certs/{domain}` | `internal/server/certs.go` | Inside. It removes only a domain of the app in the path, and only the certificate that shipelle made for that app (`madeFor`). Any other domain gets a 403 that names only the domain |

### Secrets

| Route | File | A limited entry may |
|---|---|---|
| `GET /v1/apps/{app}/secrets` | `internal/server/server.go` | Inside. The answer also names the global secrets, because the app gets them |
| `GET /v1/apps/{app}/secrets-export` | `internal/server/secrets_export.go` | Inside |
| `GET /v1/apps/{app}/secrets-access` | `internal/server/settings.go` | Inside |
| `PUT /v1/apps/{app}/secrets-access` | `internal/server/settings.go` | Inside |
| `GET /v1/apps/{app}/secrets/{name}` | `internal/server/server.go` | Inside |
| `PUT /v1/apps/{app}/secrets/{name}` | `internal/server/server.go` | Inside |
| `DELETE /v1/apps/{app}/secrets/{name}` | `internal/server/server.go` | Inside |
| `POST /v1/apps/{app}/secrets/sync` | `internal/server/secrets_sync.go` | Inside |
| `POST /v1/apps/{app}/secrets/deploy` | `internal/server/secrets_env.go` | Inside |
| `GET /v1/secrets` | `internal/server/server.go` | See the names of the global secrets with a short digest of each value, as the list of an app inside shows them |
| `GET /v1/secrets-access` | `internal/server/settings.go` | See which global secrets are operator only |
| `GET /v1/secrets-export` | `internal/server/secrets_export.go` | Refused |
| `PUT /v1/secrets-access` | `internal/server/settings.go` | Refused |
| `GET /v1/secrets/{name}` | `internal/server/server.go` | Refused |
| `PUT /v1/secrets/{name}` | `internal/server/server.go` | Refused |
| `DELETE /v1/secrets/{name}` | `internal/server/server.go` | Refused |
| `POST /v1/secrets/deploy` | `internal/server/secrets_env.go` | Refused. It rolls every app |

### Tokens and the registry

| Route | File | A limited entry may |
|---|---|---|
| `POST /v1/registry/token` | `internal/server/registry.go` | Get a sign-in that writes only to the images of the apps inside. See [The registry sign-in](#the-registry-sign-in) |
| `POST /v1/apps/{app}/proof` | `internal/server/proof.go` | Inside. It signs that the app is healthy, and changes nothing |
| `POST /v1/apps/{app}/tokens` | `internal/server/tokens.go` | Inside. A start-stop token may name more apps in `apps`, and each of them must be inside. See [Tokens](#tokens) |
| `GET /v1/apps/{app}/tokens` | `internal/server/tokens.go` | Inside. Of a start-stop token that names apps outside too, it shows the apps inside and the number of the others |
| `DELETE /v1/apps/{app}/tokens/{id}` | `internal/server/tokens.go` | Inside, also a token that someone else made for the app. A start-stop token ends for all of its apps, and the answer shows them as the list does. An id of a token for another app gets the same 404 as one that does not exist |

### Volumes and buckets

| Route | File | A limited entry may |
|---|---|---|
| `GET /v1/apps/{app}/volumes` | `internal/server/volumes.go` | Inside |
| `POST /v1/apps/{app}/volumes` | `internal/server/volumes.go` | Inside |
| `DELETE /v1/apps/{app}/volumes/{volume}` | `internal/server/volumes.go` | Inside |
| `GET /v1/storage` | `internal/server/storage.go` | See the buckets of the apps inside. The others are left out |
| `POST /v1/storage/{bucket}` | `internal/server/storage.go` | Inside, by the app in the body. A bucket of another app is refused already, but the message names that app (`makeBucket`). A limited caller gets a 403 that names only the bucket, when the app that has it is outside |
| `DELETE /v1/storage/{bucket}` | `internal/server/storage.go` | Inside, by the app that the bucket's metadata names. A bucket that names none is outside. The 403 does not say whose the bucket is |

### Redis

| Route | File | A limited entry may |
|---|---|---|
| `POST /v1/apps/{app}/redis` | `internal/server/redis.go` | Inside. The app gets a user of its own, which reaches only the keys and channels that start with `<app>:` |
| `DELETE /v1/apps/{app}/redis` | `internal/server/redis.go` | Inside. It removes only the user and the two secrets of the app in the path |

### Databases

| Route | File | A limited entry may |
|---|---|---|
| `GET /v1/databases` | `internal/server/read.go`, `internal/databases/databases.go` | See the databases that an app inside is attached to with `shipelle db attach`. The others are left out |
| `POST /v1/databases/{db}` | `internal/server/postgres.go` | Refused |
| `GET /v1/databases/{db}/deletion` | `internal/server/postgres_delete.go` | Refused. It needs an admin, who has no limit |
| `DELETE /v1/databases/{db}` | `internal/server/postgres_delete.go` | Refused. It needs an admin, who has no limit |
| `POST /v1/databases/{db}/attach` | `internal/server/postgres.go` | Refused, also for an app inside. It is about the whole environment |
| `POST /v1/databases/{db}/detach` | `internal/server/postgres.go` | Inside, by the app in the body, and from the database that this app is attached to. For any other the 403 names the database, whether or not it exists |
| `GET /v1/databases/{db}/backups` | `internal/server/postgres_backups.go` | See them when an app inside is attached to the database |
| `GET /v1/databases/{db}/users` | `internal/server/postgres_users.go` | See them when an app inside is attached to the database |
| `POST /v1/databases/{db}/users` | `internal/server/postgres_users.go` | Refused |
| `PUT /v1/databases/{db}/users/{who}` | `internal/server/postgres_users.go` | Refused |
| `DELETE /v1/databases/{db}/users/{who}` | `internal/server/postgres_users.go` | Refused |
| `GET /v1/databases/{db}/connect` | `internal/server/dbconnect.go` | Connect when an app inside is attached to the database and the person has a role on it. An agent cannot, as today |

### Published services, the data service and proxy

| Route | File | A limited entry may |
|---|---|---|
| `GET /v1/services` | `internal/server/services.go` | See the register. An app is in it because its team published it to the others |
| `GET /v1/services/{service}` | `internal/server/services.go` | The same |
| `GET /v1/services/{service}/{dataset}` | `internal/server/services.go` | The same |
| `POST /v1/services/{service}/attach` | `internal/server/services.go` | Attach when the app in the body and the service are both inside |
| `POST /v1/services/{service}/detach` | `internal/server/services.go` | Inside, by the app in the body. For a service outside that this app is not attached to, the 403 is the one for a service that does not exist |
| `GET /v1/data` | `internal/server/data.go` | See the data sets, as the register |
| `GET /v1/data/{dataset}` | `internal/server/data.go` | The same |
| `POST /v1/data/{dataset}/attach` | `internal/server/data.go` | Attach when the app in the body and the data service are both inside |
| `POST /v1/data/{dataset}/detach` | `internal/server/data.go` | Inside, by the app in the body, as for a service |
| `GET /v1/data/attachments` | `internal/server/services.go` | Nothing. Only the identity of a published service may call it, and no entry of the list is asked |
| `/v1/proxy/{service}/{app}/{path...}` | `internal/server/proxy.go` | Call as an app inside, and only a service that is inside too or that the app is attached to. Without a limit the server does not look at the attachment and leaves that to the service |

### The whole environment

| Route | File | A limited entry may |
|---|---|---|
| `POST /v1/release` | `internal/server/release.go` | Refused. It needs an admin, who has no limit |
| `GET /v1/proof-key` | `internal/server/proof.go` | Refused. It needs an admin, who has no limit |
| `POST /v1/proof-key/replace` | `internal/server/proof.go` | Refused. It needs an admin, who has no limit |
| `POST /v1/domains/sync` | `internal/server/domains.go` | Refused. It changes every app |
| `POST /v1/tests/{test}/start` | `internal/server/tests.go` | Refused |
| `GET /v1/tests/{test}/runs/{execution}` | `internal/server/tests.go` | Refused. It shows the logs of a job of the environment |

### What the list shows

For an app or sandbox outside, `GET /v1/apps` and the dashboard give:

| Shown | From |
|---|---|
| Name | The app, or the id, group and region of a sandbox that shipelle did not deploy |
| Type | Container or sandbox |
| Size | The replicas of a container app; cpu, memory and disk of a sandbox. The list holds no cpu or memory of a container app today, and this design adds none |
| State | Status, health, provisioning, revision state, protected, and when a sandbox was made |
| Tags | The app's own tags, or the labels of a sandbox without `shipelle-revision` |

The image, the revision, the addresses, the access and who protects the app are left empty. The fields stay in the JSON, so an older CLI can read the answer.

### The rules for deploy/app.toml

A deploy by a limited entry, or with a token that one made, is refused with 403 when the file asks for more than the app may have:

| Setting | Rule |
|---|---|
| `name` | The app in the path, as today, and that is inside |
| `image` | `apps/<app>` of this app, or a [shared image](#the-registry-sign-in), in the registry of the environment. Without a limit any repository of the registry is accepted, the images of other apps included. With `shipelle deploy --image` and for a release that is put back, the rule is for the image that would run, not for the one in the file. A call that goes on with a deploy, a canary or a release under way is judged by the image that it was started with, whoever started it |
| `identities` | Only names that the app already has. Someone without a limit deploys a new one once, and the app keeps it, as today |
| `secrets`, `mounts` | No new rule. The server looks only for secrets and volumes of the app itself |
| `publish` | Allowed. It opens the app to others and gives it nothing |
| `vars`, `tags`, `ports`, `access`, `scale`, size | No new rule. They give no right in Azure. The tags that record an attachment cannot be set from the file, because its tags get the prefix `ShipelleTag.` |

## Every action of the dashboard

The pages are registered in `internal/front/front.go`. They ask the backend in `internal/dashback/server.go`, which calls the actions in `internal/server/dashsource.go` and `internal/server/dashsettings.go`. The limit is checked in the backend, in `internal/server/dashlimit.go`. `ListApps`, `ListDataSources` and `GetApp` say who asks, as the other calls for an app do, in `proto/shipelle/dashboard/v1/dashboard.proto`, and a call that does not say it is refused.

| Page or action | File | A limited person may |
|---|---|---|
| `GET /{$}` | `internal/front/front.go`, `internal/front/sandboxes.go` | See the list, with the rows outside [reduced](#what-the-list-shows) and without a link |
| `GET /data-sources` | `internal/front/datasources.go`, `internal/server/dashsources.go` | See it as the routes show it: the databases that an app inside is attached to, the buckets of the apps inside, every data set of the register, and that there is a Redis. Of the attached apps only those inside |
| `GET /apps/{app}` | `internal/front/front.go`, `internal/front/sandboxes.go` | Inside. It shows the status, the data sources that the app is attached to, the names of the secrets and their access |
| `GET /apps/{app}/logs` | `internal/front/front.go`, `internal/server/dashsource.go` | Inside |
| `GET /apps/{app}/load` | `internal/front/load.go`, `internal/server/dashsource.go` | Inside |
| `POST /apps/{app}/{action}` | `internal/front/front.go`, `internal/server/dashsource.go` | Inside. The actions are scale, restart, stop, start and destroy. Destroy keeps a repository that others need, as the route does |
| `POST /apps/{app}/secrets-access` | `internal/front/settings.go`, `internal/server/dashsettings.go` | Inside |
| `GET /settings` | `internal/front/settings.go`, `internal/server/dashsettings.go` | See it, with the names of the global secrets read-only |
| `POST /settings/user` | `internal/front/settings.go`, `internal/server/dashsettings.go` | Change their own setting for agents, as a deployer |
| `POST /settings/company` | `internal/front/settings.go`, `internal/server/dashsettings.go` | Refused. It needs an admin |
| `POST /settings/global-access` | `internal/front/settings.go`, `internal/server/dashsettings.go` | Refused |
| `GET /events` | `internal/front/events.go` | Use it. It gives names of apps that changed, and nothing else of them |
| `POST /refresh` | `internal/front/events.go` | Use it. It makes the server read again and changes no app |
| `GET /install` | `internal/front/front.go` | Use it |
| `GET /landing` | `internal/front/front.go` | Use it |
| `GET /login` | `internal/front/front.go` | Use it |
| `POST /logout` | `internal/front/front.go` | Use it |
| `GET /signed-out` | `internal/front/front.go` | Use it |
| `GET /static/{file}` | `internal/front/front.go` | Use it. So are `/favicon.svg` and `/favicon.ico` |

**The agent key** of the dashboard (`internal/server/agentkey.go`) is one key for the environment and is on no list. Its holder reads the page, the load and the logs of every app, and the page of all data sources. A limit does not reach it. Only an admin can store it, and giving it to a limited person or agent gives them that view.

## Every way to the registry

| Way | File | Today | For a limited entry |
|---|---|---|---|
| `shipelle auth docker` by a person or an agent | `internal/server/registry.go`, `internal/cli/registry.go` | Reads and writes `apps/*`, for an hour | Writes the repositories of the apps inside, reads those and the shared images |
| `shipelle auth docker` with an app token | `internal/server/registry.go` | Reads and writes `apps/<app>`, for an hour | The same, and reads the shared images. With a token that a limited entry made, refused while the app has the pull identity in its code's reach |
| `shipelle deploy` with the image in the file | `internal/server/deploy.go`, `internal/server/sandboxdeploy.go` | Runs an image of any repository | Only `apps/<app>` and the shared images |
| `shipelle deploy --image` | `internal/server/deploy.go`, `internal/server/sandboxdeploy.go` | Runs an image of `apps/<app>` | The same |
| `shipelle images prune` | `internal/server/images.go` | The server removes images of one app with a token of its own, which it never gives out | Inside, and not in a shared image |
| `shipelle destroy` | `internal/server/registry.go` | The server removes the app's whole repository in the same way, and does not look who else runs its images | Inside. The repository [stays when others need it](#destroying-an-app-whose-images-others-use) |
| `shipelle release` | `internal/server/release.go`, `internal/server/image.go` | Finds the digest of a version of the server | Refused |
| Code in a running app, with the pull identity | `internal/server/deploy.go` | Can read every image: see [Ways out](#ways-from-an-app-inside-to-one-outside) | Closed before a limited entry may push, deploy or exec |

## What belongs to no single app

| Thing | A limited entry |
|---|---|
| `shipelle release` | Never. It needs an admin, and an admin has no limit |
| Settings of the environment | They are variables in Azure, and no shipelle command changes them for anyone. The company setting is for admins. A limited deployer changes their own setting for agents |
| Global secrets | Sees the names. Does not read a value through the server, or set, remove, mark or roll out one. **Every app gets all of them**, so whoever may exec into or deploy an app inside can read the values there. That stays open |
| Databases | Uses the one that an app inside is attached to. Does not create or attach one, or give a role. A database has no owner that the server could check, so the right to attach would be the right to read any of them, the dashboard's own cache `shipelle_dashboard` included |
| Buckets and volumes | Each belongs to one app by its metadata, and follows that app |
| Redis | One for the environment, but each app has its own user and its own keys, by the app's name. So a limited entry attaches and detaches the apps inside. The keys stay after that, and an app made again with the name reaches them |
| Published services and the data service | Reads the register. An app outside is attached by someone without a limit |
| Test jobs, `shipelle domains sync` | Refused |
| Limits on sandboxes | They are for the group as a whole. One team can use all the places, and this design does not change that |
| App names that do not exist yet | A name in the limit may be created, deployed, destroyed and created again. Any other name is refused, so the operator adds the name first |
| Sandboxes that shipelle did not deploy | Seen in the list, never changed, by anyone. Their ids are not app names and cannot be put in a limit |

## Tokens

A limited deployer makes tokens for the apps inside, with the scope `deploy` or `secrets`. A token cannot do more than its maker, for these reasons:

1. **It is made only for an app inside.** The route has the app in its path.
2. **It works for that one app.** `tokenAllows` in `internal/server/tokens.go` lets a token use a short list of routes, and only with its own app. The logs are on it only for a deploy token that was created with `--logs`. This is so today.
3. **The maker is looked up on every call.** `identifyDeployToken` asks whether the maker is still a deployer, and whether the token's app is inside the maker's limit. A limit that is added or narrowed later stops the tokens for apps that are now outside, with a 403 that names the limit.
4. **It carries the limit of its maker.** The rules for `deploy/app.toml` and for the registry hold for the token as for the maker, and a refusal names the maker. Without this, a limited person could deploy with their own token what they may not deploy themselves.
5. **It makes no other token.** The route is not on its list.

A token that someone without a limit made for an app inside works with the rights of that person. The server cannot know to whom it was given. That stays open: such a token can deploy the app with a new identity or with another app's image. The server keeps only the hash of a token, so a limited person cannot get one from shipelle.

## Ways from an app inside to one outside

Whoever may deploy or exec runs code as the app. So the question is not only what the server refuses, but what the app can reach.

| Way | What is there today | With this design |
|---|---|---|
| Attaching a service or data set | A deployer attaches any app to any published service (`internal/server/services.go`, `internal/server/data.go`) | **Closed.** Both must be inside, or someone without a limit attaches them |
| Asking a service without being attached | An app can ask Entra for a token for a service, and the service asks the server which data sets that app has | **Depends on the service.** One that does not ask lets every app in. Shipelle cannot close that |
| `shipelle proxy` | The server passes on a call as any app to any service (`internal/server/proxy.go`) | **Closed.** The app must be inside, and attached to a service outside |
| A published app that answers with a redirect | The server follows it, and could fetch a page of an app outside for the caller (`fetchPage` in `internal/server/data.go`, and `proxy`) | **Closed.** For a limited caller the server follows no redirect |
| Volume | Share and registration carry the app's name, and the share's metadata names its owner (`internal/server/volumes.go`) | **Closed** already. Volume names have no hyphen, so `web-data` is never a volume of another app |
| Bucket | The key is for one container and is in the app's own secrets (`internal/server/storage.go`) | **Closed** already for reading and writing. Destroying gets the check by owner |
| Redis, by reading or changing keys | The user of an app reaches only keys and channels that start with `<app>:`, and has no command that lists the others (`internal/server/redisadmin.go`) | **Closed** already |
| Redis, by using it up | All apps share its memory and its time, with no share for each | **Stays open.** An app inside can fill it or slow it for the others |
| A domain that an app outside has | The server refuses it, by what Azure reports as in use and by the app that the certificate's tags name (`internal/server/certs.go`) | **Closed** already |
| A domain that is meant for an app outside, and that no app has | The first app to add it gets it, when its DNS records allow that. A CNAME must name the app itself. An A record names only the environment's address, so it fits every app. So an app inside could take a name whose A and TXT records are made before the app outside adds it, or are left after that app is destroyed | **Stays open** for a domain with an A record. The team adds the domain as soon as the records are there, and removes the records when it gives the domain up. A name directly under the environment's own domain is refused for everyone |
| Database, by attaching | A deployer attaches any app to any database, with any role (`internal/server/postgres.go`) | **Closed.** Only someone without a limit attaches |
| Database, by an app that is made again under its name | A Postgres role belongs to the identity of the old app, so the new app cannot sign in with it. The server gives the schedules of an app the rights of the role only when it belongs to the present identity of the app (`matchScheduleRoles` in `internal/server/schedules.go`). `shipelle destroy` removes the role, and `shipelle db attach` replaces one that is left | **Closed.** The new app and its schedules have no right until someone without a limit attaches it. [install.md](install.md#a-database-and-an-app-that-is-made-again) says what the operator does when a role cannot be removed |
| Database that two apps share | Both read and write what their roles allow | **Stays open.** Whoever attached both decided that |
| Database, by a person's own role | A person with a role from before the limit can still sign in to Postgres from inside an app, past `shipelle db connect` | **Stays open** until the role is removed. The operator lists it with `shipelle db users list` and removes it |
| Names of databases and roles | Any role that can sign in to Postgres can normally read the catalogue of the server | **Stays open.** It gives names and no data |
| An identity of the operator (`SHIPELLE_SERVER_APP_IDENTITIES`) | Any app may name any identity on the list (`internal/server/identities.go`) | **Closed** for a new one. One that the app already has stays, with all its rights in Azure |
| The pull identity | Every container app carries it so that Azure can pull, and by default the code in the app can use it. It reads every image in the registry (`identityBlock` in `internal/server/identities.go`) | **Closed** while an entry is limited, as far as Azure documents it: the server sets the identity's `lifecycle` to `None` in `identitySettings`, as it already does for sandboxes (`internal/server/pullidentity.go`). A deploy sets it, and the start of the server sets it on the apps inside a limit. The Azure jobs of an app's schedules run its image with the same identity, so they get it too. It needs the Azure API version `2025-01-01`, with which the server now makes every change of an app |
| Other identities of the sandbox group | They are available in every sandbox of the group | **Stays open** in shipelle. The operator keeps only the pull identity on the first group |
| Another app's image, by deploying it | See [the rules for the file](#the-rules-for-deployapptoml) | **Closed** |
| An image inside that an app outside runs | A container app is deployed by tag. Whoever may push can move the tag, and the app outside runs the new image at its next start | **Closed for new deploys** while an entry is limited: the server writes the digest, as it does for a sandbox. An app that was deployed before **stays open** until it is deployed again. A later deploy from that repository is the choice of whoever deploys |
| The repository of an app inside, by destroying the app | `shipelle destroy` removes all of `apps/<app>` (`removeRepository` in `internal/server/registry.go`). An app outside that runs an image of it, by tag or by digest, cannot start again | **Closed.** For a limited caller the repository [stays when others need it](#destroying-an-app-whose-images-others-use) |
| A shared image | Everyone may write `apps/*` | **Closed.** A limited entry only reads it, and removes nothing from it. When the operator shares the repository of an app inside, whoever may push that app writes it for everyone: that is the operator's choice |
| The build of another app's sandbox | A deploy may name a revision that is under way, and the server refuses one that does not begin with the app's name and `--` (`deploySandbox` in `internal/server/sandboxdeploy.go`) | **Closed** already, for everyone |
| The environment's network | Every container app reaches every other by its name, internal apps and extra ports included, with no sign-in | **Stays open.** Only another environment closes it. An app that must not trust the others checks its callers itself |
| The network of a sandbox | Set on the sandbox group, not by shipelle | **Stays open.** The operator decides it for the group |
| Global secrets | Every app gets all of them (`appSecrets` in `internal/server/secrets_env.go`) | **Stays open.** A secret that is not for every team must not be global |
| The sign-in of private apps | All private apps share one Entra application (`internal/server/access.go`). Its secret is with each app in Azure, but the server does not give it to the code | **Stays open.** Everyone in the tenant can open any private app at its address, with or without an entry. Whether code in one private app can use a sign-in at another is not verified |
| Logs | The server asks for one app by its exact name (`LogsQuery` in `internal/apps/apps.go`) | **Closed.** The app must be inside |
| The server's own app | Nobody can deploy to it or exec into it. A deployer can restart it | **Closed.** It cannot be named in a limit |

What an app was given before the limit stays: a database, an attached service or an identity. Before limiting someone, the operator looks at what the apps inside already have.

### Destroying an app whose images others use

A destroy by a limited caller, by command or in the dashboard, treats `apps/<app>` so:

1. **Before anything is removed**, the server reads which images are in use, with `imagesInUse` in `internal/server/images.go`, as `shipelle images prune` does. That covers container apps with their active and last healthy revisions, jobs and sandboxes. When it cannot be read, the destroy is refused and nothing is removed. The reason is in the server's log, because it can name another app.
2. **The repository stays as a whole** when anything but the app itself uses an image of it, by tag or by digest, or when it is a [shared image](#shared-images). `imagesInUse` says which app uses an image, so the app's own use does not count. The jobs of its schedules and its sandboxes are its own use.
3. **All else of the app is removed.** The answer says that the repository was kept, and whether because it is shared or because something else runs an image of it. It does not name what runs it.
4. **Someone without a limit removes the repository** by running `shipelle destroy` for the name again. For them destroy stays as it is today.

A deploy of an app outside that starts between the reading and the removal is not seen. That moment **stays open**; the image must then be pushed again.

## The registry sign-in

### What changes

Today everybody gets a token on the scope map `shipelle-apps-push`, which reads and writes `apps/*`. An app token gets one on `shipelle-app-<app>-push`, for one repository. `ensureScopeMap` leaves a scope map alone when one of that name exists.

A limited person or agent gets a token on a scope map of its own rights:

| Repository | Actions |
|---|---|
| `apps/<app>`, for each app inside | `content/read`, `content/write`, `metadata/read` |
| Each shared image | `content/read`, `metadata/read` |

- **Every app in one sign-in.** Docker keeps one sign-in for a registry, so one token has to serve all the apps inside. `--app` narrows it to one app, and an app outside is refused with 403.
- **An app that still has the pull identity in its code's reach is left out**, because a new image under its tag would run with it. The answer names the app and says that someone without a limit deploys it first or, when shipelle did not make it, that it stays out. With `--app` for that app alone, with a token that a limited entry made for that app, or when no app and no shared image is left, the sign-in is refused with 403 for the same reason.
- **The name** of the scope map is `shipelle-limit-` and 32 hexadecimal digits of the SHA-256 of the sorted rights. That is 47 of the 50 characters that Azure allows. A changed limit gives another name, so an old scope map never serves a new limit. Two people with the same limit share one.
- **An existing scope map is compared** with the rights, and written again when they differ. This holds for the scope map of a limit and for that of an app token.
- **Removal.** When it issues a token, the server also removes scope maps named `shipelle-limit-` that no token uses and that no entry needs any more. An entry needs the one for all its apps with the shared images of now. One for a single app, by `--app`, or without an app that is left out goes when its last token has gone, and the next such sign-in makes it again.
- **The answer** keeps `repositories` as one text, with the names joined by a comma and a space, so the CLI of today can read it. The new field `readOnly` lists what may only be read, and `leftOut` each app that is left out, with its `reason`. A field that would be empty is not there.

### Shared images

A new optional setting, `SHIPELLE_SERVER_SHARED_IMAGES`, names repositories that a limited entry and an app token may read besides their own, such as `apps/base,tools/build`. They are whole names without patterns, at most 100, and an entry that cannot be read stops the start of the server.

- A limited entry can pull them, build on them and deploy them, and cannot push them. When a shared image is also the repository of an app inside, the right to write it comes from the app.
- An app token can read them too, so that a pipeline can build on them. It keeps the scope map of its app, `shipelle-app-<app>-push`, which gets the reading of the shared images added. App tokens never use a `shipelle-limit-` scope map. While the setting is unset, the scope map is that of today.
- So destroying an app still ends the registry sign-ins of its app tokens at once: `dropAppScopeMap` in `internal/server/registry.go` removes the tokens on that one scope map and then the scope map, and touches no sign-in of anyone else.
- Nobody who is limited removes a shared image: `shipelle images prune` is refused there, and `shipelle destroy` [keeps it](#destroying-an-app-whose-images-others-use).
- Someone without a limit reads and writes `apps/*` as today, and pushes to a shared image under `apps/`. The operator fills any other repository, as they do for `shipelle`.

### Rights in Azure

**None beyond those of today.** The custom role Registry token issuer in [install.md](install.md#3-the-servers-rights) already has reading, writing and deleting of scope maps and tokens, and `generateCredentials`. Azure documents `scopeMaps/read` as the right to list them as well.

The number of tokens and scope maps depends on the tier of the registry: 100 of each in Basic, 500 in Standard and 50,000 in Premium. A scope map holds at most 500 actions. With three for each app and two for each shared image, 100 apps and 100 shared images fit exactly.

### What stays open for an hour

A registry token lasts an hour, and Azure checks it, not the server. One that was issued before the limit still writes to `apps/*` until it ends, and one from before a limit was narrowed still writes to the apps of the old limit. An operator who cannot wait deletes the registry's tokens that begin with `shipellepush-`; everyone then runs `shipelle auth docker` again.

Destroying an app ends the sign-ins of its app tokens, but not those of people and agents, limited or not. This is so today. Such a sign-in can write to `apps/<app>` again until its hour is over. For a limited person that repository is inside the limit, so it opens nothing outside.

## Not verified

Nothing here was tried against Azure. These points come from Azure's documents, or are open:

| Point | Why it matters | Settled by |
|---|---|---|
| That `identitySettings` with `None` really keeps the pull identity from code in a container app, while Azure still pulls with it. Azure's documents show this very setting for an identity that only pulls | It closes the reading of every image | Story 10, in a real environment |
| Whether setting it on a running app starts a new revision. By Azure's documents it does not: `identitySettings` is in `properties.configuration`, and a change there applies to all revisions and starts none | Existing apps have to get it without an outage | Story 10, in a real environment |
| Whether a replica that already runs loses the identity at once or only when it starts again | Until then its code could still read every image | Story 10, in a real environment |
| Whether a later change that does not name `identitySettings` leaves it. By Azure's documents it does, because a change is a JSON merge patch. The server makes all changes with `2025-01-01`. Whether a change by something else with the older version drops it is open | An app that has it must keep it | Story 10, in a real environment |
| That the server's other calls work with `2025-01-01` as with `2024-03-01`. Azure's published definitions of container apps and jobs only add fields between the two | Every install uses the newer version | Story 10, in a real environment |
| That a scope map with several repositories and different actions works for `docker push` and `docker pull`, and how soon a new or changed one counts | The sign-in depends on it | Story 10, in a real environment |
| Whether a push that Docker tries to speed up by mounting a layer from another repository falls back to an upload | A push by a limited person could fail | Story 10, in a real environment |
| Whether code in one private app can use a sign-in, or a token for the shared Entra application, at another private app | It may be one more way out | Story 10 |
| Whether the verification id in the TXT record of a domain is the same for every app. The server takes it from the app (`checkRecords` in `internal/server/certs.go`) | If each app had its own, the record would already keep a domain with an A record from the other apps | Story 10, in a real environment |
| Whether every published service refuses an app that is not attached | It is up to each service | The operator, for their services |
| What a sandbox can reach over its network | It depends on the group | Story 10, and the operator |
| That Azure lets the server list the owners of Postgres roles and remove a role that it made. By Azure's documents an Entra administrator does both, with `pgaadauth_list_principals` and `DROP ROLE`, and a role belongs to the id of an identity and not to its name. The tests against Postgres use a stand-in for these functions and for the Entra sign-in | When the list is refused, `shipelle db attach`, giving an app a role with `shipelle db users`, and a deploy with schedules fail with the reason and give no right. When only the removal is refused, the message tells the operator to remove the role | Story 10, in a real environment |
| Whether Azure offers rules between apps of one Container Apps environment. None were found in its documents | They could narrow what stays open in the network | Story 10 |

## Trying it in a real environment

The script `tests/limits` tries every row of the tables above that a program can try, and the points under [Not verified](#not-verified) that need a real environment. For each it says "holds", "does not hold" or "could not be tried", with the answer that it got. It has run only against the stand-ins of its tests. Rows that it never tries say why, such as those that only a start of the server settles.

### How to run it

Use an environment that its owner has named for this, best one where a mistake harms nobody. If a rule is broken, the script finds out by doing what the rule should refuse.

1. Add two entries to `SHIPELLE_SERVER_DEPLOYERS`, for a person and for an agent whose credential an admin has stored: `<person>=deployer:trylimit-box+trylimit-in+trylimit-two` and `agent:<name>=deployer:trylimit-box+trylimit-in+trylimit-two`. While they are there, the other apps of the environment also run their images by digest and lose the pull identity in their code.
2. Sign in an admin without a limit and the limited person, each in a folder of their own:

   ```sh
   XDG_CONFIG_HOME=$HOME/try/admin SHIPELLE_SERVER_URL=https://shipelle.example.com shipelle login
   XDG_CONFIG_HOME=$HOME/try/person SHIPELLE_SERVER_URL=https://shipelle.example.com shipelle login
   ```

3. Put the credential of the agent in the variable `SHIPELLE_TRY_AGENT`. To try the dashboard too, sign the limited person in to it and put the value of the cookie `shipelle_session` in `SHIPELLE_TRY_SESSION`. The script signs this session out. Without it, the rows of the dashboard could not be tried.
4. Run `az login` as someone who may change container apps, registry tokens and scope maps in the resource group.
5. From the root of the repository, look first at what it would do. This makes nothing:

   ```sh
   go run ./tests/limits --server https://shipelle.example.com --admin $HOME/try/admin --person $HOME/try/person
   ```

6. Run the same command with `--confirm https://shipelle.example.com` added.

It makes only things whose names begin with `trylimit`, apart from registry sign-ins and the scope maps of a limit, whose names the server chooses. `--prefix` takes another beginning, and the entries then name those apps. It does not start when something of that name is there already.

At its end, after a failure and after Ctrl-C, it removes what it made, and prints "COULD NOT REMOVE" for what stays. It writes what it makes to a record, a file in the user's cache folder or the one that `--record` names. After a crash, or when something stayed, the same command with `--remove` and `--confirm` does only the removing. It deletes its two databases as `shipelle db delete` does, one of them already in the run, to try that an admin may. When Postgres keeps a role of a database, the output names the role, and an Entra administrator of the server removes it with `DROP ROLE`. Two things always stay: the deleted secrets in Key Vault until their time is over, and the logs.

It ends with 0 when all that it tried holds, 1 when a rule does not hold, 2 when it did not start, and 3 when something is left or it did not get to its end. `go run` itself ends with 1 for each of the last three, and prints the number as `exit status 2`: for a program that reads the code, run `go build -o limits ./tests/limits` and start `./limits` instead. The output shows no secret, but it names the install, the subscription and the apps. Take the two entries away afterwards.

### How long it takes

Plan for 45 to 90 minutes. This is an estimate and not a measurement: about 120 changes in Azure, one after the other, at some 15 to 40 seconds each, and the starts of the apps. When Azure is slow it takes longer, because the script waits up to six minutes for each start.

### What it can cost

Expect less than US$1 for one run. This too is an estimate: at most three container apps with a quarter of a CPU and half a GiB each, and one sandbox with one CPU where the install has a sandbox group, come to about US$0.20 an hour at list prices, and storage, logs and registry calls add cents. The databases are made on the Postgres server that the install has. Check the prices of your region first. What was left goes on costing money until `--remove` has run.

## Decisions for the owner

| Decision | Recommendation | Otherwise |
|---|---|---|
| Is a limit worth having while the network between apps stays open? | Yes, as a limit on what is done through shipelle, and the documents say plainly that it is no wall between running apps | Only separate environments, and no limit |
| Do global secrets keep going to every app? | Yes. That is what they are for. The operator moves a secret that is not for every team to the apps that need it | Leave them out of the apps inside a limit, which breaks apps that use them |
| May a limited entry see the status of an app outside? | No, only its row in the list | A shorter status |
| Who creates and attaches databases for a limited team? | Someone without a limit | Record an owner for each database, and let the team make its own. That is a design of its own |
| Is the register of published services open to limited entries? | Yes, for reading | Show only the services that are inside or attached |
| Can an admin be limited? | No. The server refuses the entry | None that is safe |
| Does the dashboard's agent key stay outside the limits? | Yes, and the documents say so | Turn it off while an entry is limited |
| Are the shared images a new setting that only the operator changes? | Yes, `SHIPELLE_SERVER_SHARED_IMAGES` | One fixed name, such as `apps/shared` |
| May app tokens read the shared images? | Yes | Pipelines copy the image into their own repository |
| Are digests and the closed pull identity used for every install? | Not at first: only while an entry is limited, so that nothing changes for the others | For everyone, with a note in the release |

## The stories, in order

Each can be released alone. A limited entry starts with almost nothing, and each story opens only what is safe by then. Until the last one, the documents and the release notes say: "Limits are not finished. Do not use them to separate teams." Each story updates [SPEC.md](SPEC.md), [settings.md](settings.md) and [install.md](install.md) for what it changes.

1. **A sandbox deploy continues only a revision of its own app.** The server refuses a revision that does not begin with the app's name and `--`, before it looks for the build. It corrects a fault for everyone and needs no limit.
2. **An entry can name apps, and is refused nearly everything.** The setting, its errors, the refusal, and what each route is about. A limited entry can use the routes about the caller and the server, read the reduced list, and read the status and logs of the apps inside. All else is refused, and so are the dashboard and the app tokens of a limited maker. A test fails for a route that does not say what it is about.
3. **The dashboard follows the limit.** The backend learns who asks for the list and for an app. Every action and page has the limit.
4. **A limited deployer runs the apps inside, without new code.** Create, scale, restart, stop, start, destroy, secrets and their access, the domains of an app, removing images, volumes, buckets and Redis. Reading the runs and the releases of an app, as its status and logs. Destroy keeps a repository whose images something else runs, from this story on.
5. **Apps are kept from the pull identity, and run by digest.** Both only while an entry is limited. The server sets the first also on the apps inside a limit that already run, and on the jobs of their schedules, if shipelle made them. A deploy sets it as well, and is refused when the digest is not found. While an app that runs does not have it, stories 6 and 7 let a limited entry neither push to it nor exec into it: `openToLimited` in `internal/server/pullidentity.go` answers that. This story comes before them because whoever can replace an image can run code.
6. **The registry sign-in follows the limit.** The scope maps, `SHIPELLE_SERVER_SHARED_IMAGES` and `shipelle auth docker`. App tokens read the shared images on the scope map of their app. With the setting, destroy and `shipelle images prune` by a limited entry leave a shared image alone.
7. **A limited deployer deploys, rolls back and runs commands.** The rules for `deploy/app.toml`, for container apps and for sandboxes, and `shipelle exec`.
8. **App tokens carry the limit of their maker.** Making, listing and revoking them, and the check on every call.
9. **Databases, services and proxy follow the limit.** What is attached is used, what is not is refused, and the server follows no redirect for a limited caller.
10. **The limit is proved, and the documents say what it separates.** Every row of the tables above is tried in a real environment with a limited person and a limited agent, and the points under [Not verified](#not-verified) are settled. Only then do the documents tell an operator that a limit separates teams in what they do through shipelle, with the list of what stays open beside it. This document and its test are then removed, because SPEC.md holds what is true.
