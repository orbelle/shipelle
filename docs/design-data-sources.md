# Design: one list of data sources, where apps register themselves at startup

**Nothing in this document is built.** [SPEC.md](SPEC.md), [settings.md](settings.md) and [install.md](install.md) say how shipelle behaves.

**The recommendation:** the register of services of today becomes the one list of data sources. An app adds its own description to it when it starts, and proves who it is with its managed identity. An app that cannot be changed is described in its `deploy/app.toml`. What exists and what runs comes from Azure at each reading, never from what an app once said. `shipelle data-sources list --json` shows all of it, with Postgres, Redis, buckets and data sets.

It was written from the code of 2027-01-02 and from fly.io's pages, which are linked in [6](#6-how-flyio-does-it) and were read on the same day. Nothing was tried against Azure: see [Not verified](#not-verified).

## How it works today

| Part | What happens | File |
|---|---|---|
| The Data sources page | The server reads Postgres, Redis, buckets and data sets side by side, with the attached apps and whether each answers. A kind that cannot be read is named. There is no command for it, and published services are not on it | `internal/server/dashsources.go`, `internal/front/datasources.go` |
| The register | An app is in it when a setting of the server names it, or when it has `publish = true` with `access = "internal"`. A deploy writes the tag `Published` | `internal/server/services.go`, `internal/server/deploy.go` |
| The description | `shipelle services list` and `describe` read `GET /` of the running service as markdown, and `shipelle data list` does so for the data service | `internal/server/services.go`, `internal/server/data.go` |
| Attach | `shipelle attach` gives a calling app `<SERVICE>_URL` and `<SERVICE>_AUDIENCE`. The caller asks Entra for a token for that audience | `internal/server/services.go` |

Two kinds of app do not fit:

- **An app whose `GET /` is not markdown.** When it answers 200 with something else, `services list` shows no routes and `services describe` prints the page as it is. When it answers 401 or 404, both say so in place of a description, and `shipelle attach` fails.
- **An app whose callers need an address and a key.** `shipelle attach` knows only the Entra audience, so it sets one that the app does not check, and nothing says that a key is needed or which setting holds it.

## 1. What an app says of itself

**Recommendation:** one JSON object of at most 4 KiB, sent with `POST /v1/data-sources` at each start. An app has one entry.

```json
{
  "name": "search",
  "kind": "search",
  "holds": "The product catalogue, updated each night",
  "example": "curl -H \"api-key: $SEARCH_API_KEY\" \"$SEARCH_URL/query?q=blue\"",
  "sign_in": "key",
  "settings": [
    {"name": "SEARCH_URL", "holds": "The address"},
    {"name": "SEARCH_API_KEY", "holds": "The key, from the team of search", "secret": true}
  ],
  "revision": "search--r7"
}
```

| Field | Holds | Rule |
|---|---|---|
| `name` | The name of the app, which is also the name for `shipelle attach` | Must be the app that the identity proves. See [2](#2-how-the-server-knows-the-app) |
| `kind` | One word for what it is, such as `api`, `search` or `postgres` | Lowercase letters, digits and `-`. No fixed list, because the server cannot know them all. The list marks what is an app, so an app of kind `postgres` is not taken for a database of the environment |
| `address` | Where callers reach it, such as `search:9090` for an extra port | Usually left out: the server then takes the address from Azure, as `shipelle services list` does, and it is right in every environment. When given, its host must be the app's own: its ingress host name, its name with one of its `[[ports]]`, or a domain of its own. User info and a query are refused |
| `holds` | What data it has, in a sentence or two | Required |
| `example` | One call that works, written with the names of the settings | Required. It names `$SEARCH_URL`, never an address or a key |
| `sign_in` | How a caller signs in: `identity`, `key` or `none` | `identity` is the token of today for `<SERVICE>_AUDIENCE`. With `key` the example shows where the key goes |
| `settings` | The name of each setting that a caller needs, what it holds, and whether it is a secret | Names only. There is no field for a value |
| `revision` | The revision that says it, from `CONTAINER_APP_REVISION` | Must be a revision of this app |

**Never a secret value.** A field that is not in this table is refused, so a value has no place to go. The server also refuses a description that contains the value of a secret of that app of 8 characters or more. The answer and the log name the secret and the field, and never the value. This catches a mistake. It cannot find a key that the app did not get through shipelle, and the help says so.

The texts are shown as the words of the app. Control characters are refused.

## 2. How the server knows the app

**Recommendation:** the app sends a token of its own managed identity, as [design-publish.md](design-publish.md) plans for its tokens, and with the same Entra application: one for each environment, registered once by the operator. No app needs a step in Entra.

1. Each deploy already gives a container app an identity of its own (`internal/server/identities.go`). It will also give it `SHIPELLE_OIDC_URL`, the address of the server, and `SHIPELLE_OIDC_AUDIENCE`, the audience of that one application. Both names are those of design-publish.md. Whichever design is built first makes them.
2. The app asks Azure's identity endpoint for a token for that audience, as `examples/data/main.go` does for a service, and sends it with the description.
3. The server checks the token against Entra's keys, as it does for `GET /v1/data/attachments`, and looks for the container app with that principal id, only among the apps that shipelle made.
4. **The identity decides which app it is, never the body.** Another `name` in the body is refused, so an app registers only itself. An app token, a person's sign-in and the identity of a schedule are refused too. So is an identity of `identities`, because several apps can share one.

The audience is not that of any service. Otherwise a service could take the token that a caller sent it, and register as that caller.

The route needs no `X-Shipelle-Client`, as its caller is an app and not the CLI. It becomes an exception in `internal/server/clientmark.go`, beside `GET /v1/data/attachments`.

**Not chosen: a key for each app, given at deploy.** It needs nothing in Entra, but it is one more secret that does not end and can be copied. An environment without the one application loses only the registration at startup. `deploy/app.toml` still works there: see [7](#7-an-app-that-cannot-be-changed).

## 3. What happens over the life of an app

**Recommendation:** the server keeps only the description, for each revision. Whether the app exists and runs is read from Azure each time the list is read, as `internal/server/dashsources.go` does for apps today. So nothing has to be reported when an app ends, and there is no heartbeat.

The description is kept in the server's Key Vault, in an entry for each app beside its releases (`internal/server/releases.go`), with the principal id of the app. It needs no new right. The entry keeps the revision that serves and the newest one.

| Event | What happens |
|---|---|
| The app starts again | It sends the same again. The server writes only when something changed |
| It has several copies | All send the same for one revision, so there is one entry. The last one counts if they differ |
| It is deployed anew | The new revision sends its own. The list shows the description of the revision that serves, so a canary, or a deploy that fails, changes nothing until it has the traffic |
| The new revision says nothing | The description of the old one is not shown for it. The entry falls back to `deploy/app.toml`, then to the markdown of `GET /` |
| It is stopped | It stays in the list with the state `stopped`, because `shipelle start` brings it back |
| It has scaled to zero | It is `ready`, because a call wakes it. Reading the list does not call an app that is described at startup or in `deploy/app.toml` |
| Its revision is not healthy | It is in the list as `not answering` |
| It is destroyed | It is gone at the next reading, because Azure no longer has it. `shipelle destroy` also removes the entry. If that fails, an app that is made again under the name has another principal id, and the old description is not shown for it |
| The server cannot be reached at the start | **The app starts all the same.** It registers in the background, after it has begun to serve, and never as part of its health check. It tries again after 5 seconds, then at growing intervals of up to 5 minutes, until the server answers. Until then the entry shows what Azure and `deploy/app.toml` say |
| The server refuses the description | The app logs the answer and goes on. It does not try again on a 4xx other than 429, except for 401 and 403, since a new identity can take a while to be known |
| Azure or the Key Vault cannot be read | Without Azure, the list names the kinds that it could not read, as the page does today. Without the vault, the apps are listed and marked as not described. Neither is shown as an empty list |

**Not chosen: an entry that ends unless the app renews it.** The app would have to go on calling, and a server that was down for a while would come back to an empty list although everything runs.

## 4. Where the list is read

**Recommendation:** one new command, `shipelle data-sources list`, with `shipelle data-sources describe <name>` for one entry, both with `--json`. The name is that of the page of the dashboard.

| Place | What it shows |
|---|---|
| `shipelle data-sources list` | Every Postgres database, the Redis, each bucket, each data set, and each app in the register: name, kind, state, what it holds, how to sign in and the attached apps |
| `shipelle data-sources describe <name>` | The same for one, with the address, the example, the settings and the next command, such as `shipelle attach search -a <app>`. When two kinds have one of that name, it asks for `--kind` |
| `--json` | All fields of both in `list` already, so that an agent needs one call, and `unread` with the kinds that could not be read |
| The Data sources page | The same list, with `holds`, the sign-in and the names of the settings. It shows no address, as SPEC.md says today, and names the command that does |
| `shipelle help data-sources` and `shipelle --skill` | The overview, which an agent reads first, says: before you guess an address, or ask for a key, run `shipelle data-sources list --json`. The topics `data` and `services` begin with the same line (`internal/cli/docs`) |

An entry for what shipelle itself attaches is filled by the server, from the names that the commands set today:

| Kind | Command | Settings |
|---|---|---|
| `postgres` | `shipelle db attach` | `DATABASE_URL`, `PGHOST` and the others |
| `redis` | `shipelle redis attach` | `REDIS_URL` |
| `bucket` | `shipelle storage create` | `BUCKET_NAME`, `AZURE_STORAGE_ACCOUNT`, `AZURE_STORAGE_BLOB_ENDPOINT`, `AZURE_STORAGE_SAS_TOKEN` |
| `data-set` | `shipelle data attach` | `DATA_URL`, `DATA_AUDIENCE` |

The command and the page use one function of the server, which grows out of `dashboardDataSources`. Who sees what does not change: the rules of `ShownSources` in the same file hold for the command too. Each app in the register is shown to everyone who may read, as the register is today: a team puts an app there, by publishing or describing it, for the others to find.

## 5. What becomes of publish = true and the register

**Recommendation:** there is one register, and it is this list. `publish = true` stays, and goes on meaning that other apps may be attached to the app. Registering only describes an app. It never publishes one.

| An app that | Is in the list | Can be attached and called through `shipelle proxy` |
|---|---|---|
| Has `publish = true`, or is named in `SHIPELLE_SERVER_PUBLISHED_APPS` or `SHIPELLE_SERVER_DATA_APP` | Yes, as today, also when it says nothing of itself | Yes, as today |
| Describes itself, at startup or in `deploy/app.toml`, without `publish` | Yes, with its address and how to call it | No, as today |

So what an app says when it runs opens nothing. What opens it is still in `deploy/app.toml`, which a guarded environment approves.

- **The description comes from one place, whole:** what the serving revision sent, else its `deploy/app.toml`, else its `GET /`. They are not mixed.
- **Routes and data sets** are still read from the markdown of `GET /` and `/docs/<dataset>`. An app that has them keeps them there. A description does not repeat them.
- **The commands of today stay:** `shipelle services list` and `describe`, `shipelle data list` and `describe`, `shipelle attach` and `shipelle proxy` keep their output and their `--json`. The services commands show the published apps of the one list, and `shipelle data list` shows its data sets. Their `next:` line, or their help where there is none, names the new command.
- **An app of today changes nothing.** Its variables, its tags and its audience stay.
- **An address and a key.** For a published app with `sign_in = "key"` or `"none"`, `shipelle attach` sets `<SERVICE>_URL` and no audience, and does not need markdown from `GET /`. For a key it names the settings that are still missing, which a person sets with `shipelle secrets set`. Shipelle never copies a key from one app to another. `shipelle proxy` passes no key on, as today, and says so for such an app.

## 6. How fly.io does it

**Recommendation:** keep fly.io's way of knowing what exists, which is that the platform says it and not the app, and add only the description, which fly.io does not have.

- **Apps** are found by DNS, which the platform fills: the TXT record `_apps.internal` names all apps of the organization, and `<app>.internal` gives only the Machines that are started ([Private networking](https://fly.io/docs/networking/private-networking/)). An app registers nothing. What it holds and how to call it is nowhere.
- **Managed data** has a command for each kind: [`fly mpg list`](https://fly.io/docs/flyctl/mpg-list/), [`fly redis list`](https://fly.io/docs/flyctl/redis-list/) and [`fly storage list`](https://fly.io/docs/flyctl/storage-list/). No command lists them together.
- **`fly services list`** shows the ports of one app ([its page](https://fly.io/docs/flyctl/services-list/)). `shipelle services list` is already something else. This design does not change that.

This row goes on the list "Fly.io is the reference" in SPEC.md, with the story that builds the command:

| Fly.io | Shipelle | Why |
|---|---|---|
| The TXT record `_apps.internal` names the apps, and `fly mpg list`, `fly redis list` and `fly storage list` each list one kind. None says what an app holds or how to call it | `shipelle data-sources list` lists the databases, the Redis, the buckets, the data sets and the apps that serve data together, with how to use each. An app describes itself when it starts, or in `deploy/app.toml` | An agent or a developer finds a data source and its settings in one place and does not guess. Azure has no place for such a description |

The row about the Data sources page there then also names these apps, and "the register of internal APIs" in the sentence below the list becomes "the register of data sources".

## 7. An app that cannot be changed

**Recommendation:** yes, `deploy/app.toml` can say the same, in a table `[data_source]` with the fields of [1](#1-what-an-app-says-of-itself). `name` and `revision` are left out, because the deploy knows them.

```toml
[data_source]
kind = "search"
holds = "The product catalogue, updated each night"
example = 'curl -H "api-key: $SEARCH_API_KEY" "$SEARCH_URL/query?q=blue"'
sign_in = "key"

[[data_source.settings]]
name = "SEARCH_URL"
holds = "The address"

[[data_source.settings]]
name = "SEARCH_API_KEY"
holds = "The key, from the team of search"
secret = true
```

- `shipelle deploy` checks it by the same rules, refuses a wrong one by the name of the field before anything changes, and keeps it for the revision that it makes. `shipelle config` shows it.
- It suits every app whose description does not change while it runs, also one that could be changed. An app registers at startup when it only knows then what it holds.
- `[env.NAME]` can say something else for one environment, as for the rest of the file.
- An app with `type = "sandbox"` has no address that other apps call, and no identity that names it. It is refused `[data_source]` by name, as it is `publish`, and is not in the list.

## Who may do what

This design adds no rule on who may reach what, and nothing for one app or one install.

- **Calling a data source** is decided as today: by its own check, by the network of the environment, and by what an app is attached to.
- **Reading the list** takes the level reader, with the limits that the page and the register have today.
- **The new route** is open to no entry of `SHIPELLE_SERVER_DEPLOYERS`. An app uses it for its own description only. It gets a row in the table of routes of [design-app-limits.md](design-app-limits.md), and one under "What needs a request" in SPEC.md, which says that it needs none: it changes nothing that an app runs.

## Not verified

| Point | Why it matters | Settled by |
|---|---|---|
| That a container app gets a token for the one application with nothing assigned | It is the proof of an app. [design-publish.md](design-publish.md#not-verified) has the same question | Story 4, in a real environment |
| Whether an app reaches the server from inside in every layout, also [behind a firewall](install.md#13-behind-a-firewall) | Without it an app cannot register, and only `deploy/app.toml` describes it | Story 4, in both layouts |
| How long after its first deploy the identity of an app is known to Entra | The first tries may be refused. The app tries again | Story 4: measure it |

## The stories, in order

Each can be released alone, and each updates SPEC.md, settings.md, install.md and the help for what it changes.

1. **One command lists what there is.** `shipelle data-sources list` and `describe` with `--json` show the Postgres databases, the Redis, the buckets, the data sets and the published services, with the command and the settings for each. The help and the skill send an agent there first. The row goes on the list in SPEC.md, without the part about the description. This is useful alone: it needs no change of an app and nothing in Entra.
2. **An app is described in its file.** `[data_source]` in `deploy/app.toml`, its checks, the entry for each revision, the states of [3](#3-what-happens-over-the-life-of-an-app) and the removal with `shipelle destroy`. The row in SPEC.md gets the description in the file.
3. **The page shows the same list.** The Data sources page gets the apps, what each holds, the sign-in and the names of the settings, from the function of story 1.
4. **An app registers itself at startup.** `POST /v1/data-sources`, the proof, the two variables, and the one Entra application in install.md, unless design-publish.md has brought them already. `examples/hello` registers in the background and starts without the server. The row in SPEC.md gets the startup.
5. **An address and a key can be attached.** `shipelle attach` follows `sign_in`, sets no audience where there is none, and names the settings that are missing. The schedules of the app get the same.
6. **It is proved in a real environment.** An app that registers, one from a third-party image, a restart, two copies, a canary, a stop, a destroy and a start without the server are tried, and [Not verified](#not-verified) is settled. This document and its test are then removed, because SPEC.md holds what is true.
