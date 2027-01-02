An app repo holds `deploy/app.toml` (`shipelle init` writes a starter, `shipelle schema` prints its JSON Schema, `shipelle config` validates it and shows it for the environment) and a Dockerfile. Its image pipeline builds the image and pushes `<image>:<tag>` to the registry. `shipelle deploy --tag <tag>` sends `deploy/app.toml` and the tag to the shipelle server, which creates the app or updates it, with every secret of the app as an environment variable, and waits until the new revision is healthy. If it is not, the shipelle server rolls back: the last healthy revision serves all traffic and the failing one is deactivated, as fly deploy rolls back; `shipelle deploy` names the revision that serves and exits 1.

The whole flow for `examples/hello` in the shipelle repo, once its image tag is in the registry and you are signed in:

```sh
cd examples/hello
shipelle config
printf '%s' "$GREETING" | shipelle secrets set hello greeting --stage
shipelle deploy --tag "$TAG"
shipelle status hello
```

- `shipelle config` fails, naming the problem, if `deploy/app.toml` is not valid.
- A secret named in the file's `secrets` list must be set before the deploy, or the deploy is refused with the missing names. `--stage` stores it without rolling a revision; the deploy gives it to the app.
- `shipelle deploy` names the secrets that the app was given, never a value: the app's own and the global ones, declared or not (`secrets` with `--json`). A secret that is stored but cannot be read makes the deploy fail with its name; one that was removed is left out. `shipelle help secrets` says more.
- `shipelle deploy --no-wait` returns once Azure has the request (not for a sandbox); `--timeout` bounds the wait.
- A public or private app answers at `https://<app>.shipelle.example.com` (its own name under the environment's wildcard certificate) as soon as the deploy is healthy; `shipelle deploy` prints that URL. An internal app has none.
- `shipelle status <app>` shows the revisions, which one serves, health and the URL; `shipelle logs <app>` shows what the app printed.
- An app's database is never created by `shipelle deploy` (a `database` or `redis` in `deploy/app.toml` is refused). See "Databases, as fly mpg" and "Redis" below.

## Canary: part of the traffic first

```sh
shipelle deploy --tag "$TAG" --canary 10 --canary-for 15m
```

- `--canary` is a percentage from 1 to 99. The new release starts without traffic and gets that share once it is healthy; the earlier release keeps the rest.
- `--canary-for` (default 5m) is how long it must then stay healthy. After that it gets all traffic, and `shipelle deploy` exits 0.
- When it becomes unhealthy, the earlier release gets all traffic again, the new one is deactivated, and the exit code is 1. The same happens when another change of the app, such as a secret or a scale, makes a newer revision meanwhile; a newer `shipelle deploy` keeps the traffic it has, and the command names it (`newer` with `--json`, where `rolledBack` is then false).
- Only health counts, not the errors that the release answers with.
- `shipelle deploy` watches the canary, so `--no-wait` is refused with it. When the command is stopped, the traffic stays shared: the next `shipelle deploy` without `--canary` ends that.
- The port, access, tags and `[[schedules]]` of the app change when the new release gets all traffic. A deploy that changes `port` is refused with `--canary`, because an app has one port for all its traffic, and so is a sandbox. When a schedule cannot be set up, the release serves all the same, and the command says so (`problem` with `--json`) and exits 1.
- When no earlier release serves, the new one gets all traffic at once and the command says so. `--json` gives the share as `canary`, which is then 0.

## Sandboxes: the same image as an Azure sandbox

An app runs as an Azure container app unless its file names the type `sandbox`. The same image then runs as an Azure sandbox, in the first sandbox group of the environment:

```toml
version = 1
type = "sandbox"
name = "worker"
image = "worker"
cpu = 4
memory = "8Gi"

[vars]
QUEUE = "jobs"

[sandbox]
suspend_after = "30m"
```

- **Settings.** A sandbox has `version`, `name`, `type`, `image`, `cpu` (0.25 to 16 cores, default 0.5), `memory` (default 2Gi for each core), `secrets`, `vars`, `tags` and `[sandbox]`. `port`, `health`, `scale`, `access`, `ingress`, `database`, `redis`, `publish`, `[deploy]`, `[[ports]]`, `[[mounts]]`, `[[schedules]]` and `identities` are only for a container app: `shipelle config` and `shipelle deploy` refuse the file, name each one, and change nothing. `[sandbox]` is refused for a container app.
- **One file for both.** `[env.<name>] type = "sandbox"` makes the app a sandbox in one environment only. Put the settings that only a container app has under the `[env.<name>]` of the environments where it is one.
- **Suspending.** The sandbox is never suspended, unless `suspend_after` in `[sandbox]` gives a time such as `90s`, `30m` or `2h`. Azure then suspends it after that time without incoming traffic, a command, a shell or a file operation. A program that works or waits inside it does not count. The memory of the sandbox is kept, and its program goes on from there when it is started again.
- **The deploy.** `shipelle deploy` finds the digest of the tag, has Azure build a disk image from it, which takes a minute or more, and starts a sandbox. A large image takes longer to build, and `--timeout` (default 10m) has to allow for it: give a longer one, such as `--timeout 30m`. When the sandbox is running, the old one and its disk image are removed. When it does not come up within `--timeout`, it is removed, the old one stays, and the exit code is 1. What Azure still makes for it after that, the server removes as well. Between the two, both run for a moment. `--no-wait` is refused, because the deploy is finished while `shipelle deploy` waits: if you stop it, the next deploy removes what it left.
- **Running proves little.** Azure says that a sandbox is Running also when the program in it has ended, whatever its exit code, and shipelle cannot see the difference. Let the program report that it works.
- **No landlock when it was tried.** On 2026-12-30, in a sandbox in `australiaeast`, Linux answered "function not implemented" to a program that asked for landlock, with which a program limits what its child processes can reach: Azure gives the kernel, and shipelle cannot change it. Take processes that run as the same user in one sandbox as able to read each other's environment, with the secrets in it.
- **Secrets.** Every secret of the app is an environment variable, and there are no files in `/mnt/secrets`. A name in `secrets` must be set before the deploy. A changed secret reaches the sandbox with the next `shipelle deploy`: until then `shipelle secrets set` only stages it, and `shipelle secrets deploy` is refused.
- **Tags** are labels of the sandbox. A tag may not start with `shipelle-`: shipelle finds its own sandboxes by the labels `shipelle-env`, `shipelle-app` and `shipelle-revision`.
- **What works on it.** `shipelle status`, `exec` with a command, `stop`, `start` and `destroy`, and the dashboard's Stop and Start. `shipelle logs`, a shell, `scale`, `restart`, `db attach`, `redis attach` and the other commands for what a sandbox does not have are refused with the reason (see `shipelle help apps`).
- **Changing the type.** An app is one or the other. A deploy that would change its type is refused until `shipelle destroy <app>` has removed it, which also removes its secrets.
- The operator names the group in `SHIPELLE_SERVER_SANDBOX_GROUPS` and gives the server the rights for it. Without a group the deploy is refused and names that setting. The operator can also limit the number of sandboxes and the cpu and memory of one: a deploy above a limit is refused and names the setting.

## Volumes, as fly [[mounts]]

```toml
[[mounts]]
source = "data"
destination = "/data"
```

A volume made with `shipelle volumes create data -a <app>` is mounted read-write at `destination` by `shipelle deploy`, and its files survive restarts and new revisions. `shipelle help volumes` covers creating, listing and destroying volumes.

## Release command, as fly [deploy] release_command

An app that migrates its database names the command in `deploy/app.toml`, as an argv (the image needs no shell):

```text
[deploy]
release_command = ["/app", "migrate"]
```

- `shipelle deploy` runs it in the new image, with the app's vars, its secrets, its attached database variables and its own identity (so an app attached as schema_admin migrates as itself), before the new revision serves. `shipelle config` shows it as `release`.
- It runs as the `release` init container of each replica the new revision starts, before the app's container: with `scale.min` 0, before the first replica serves. It also runs when shipelle rolls a new revision (secrets, db, data and service attach). Make it safe to run again, as fly asks of migrations.
- A non-zero exit, or a command still running when `shipelle deploy --timeout` (default 10m) is up, fails `shipelle deploy` with exit 1, and the shipelle server rolls back: the last healthy revision serves all traffic and the failing one is deactivated. `shipelle logs <app>` shows what it printed.
- It runs the same with a deploy token (`SHIPELLE_API_TOKEN`): it is part of `shipelle deploy`, with no extra scope.
- Remove `release_command` from the file and the next `shipelle deploy` removes it from the app.

## Schedules: run a command at set times

Regular work, such as a nightly clean-up, is a command in `deploy/app.toml` with a schedule:

```text
[[schedules]]
name = "nightly"
schedule = "0 2 * * *"
command = ["/app", "clean"]
```

- `schedule` has five fields, as cron: minute, hour, day of month, month and day of week (0 is Sunday). Each takes numbers, `*`, ranges such as `1-5`, lists such as `0,30` and steps such as `*/15`. **Times are UTC.** `command` is an argv (the image needs no shell). `name` is up to 15 lowercase letters and digits, starting with a letter. An app has at most 10 schedules. `shipelle config` shows them, and refuses one that cannot be read with the reason.
- `shipelle deploy` makes an Azure job for each. It runs the command in the image of the deploy, with the app's vars, secrets, attached variables, volumes, cpu and memory. `shipelle secrets deploy`, `shipelle db attach` and the other verbs that roll a revision change the schedules too, and a deploy that is rolled back puts them back to the image that serves.
- `shipelle runs <app>` shows when each run started and ended, its result and what it printed.
- A run that fails is not tried again before its next time, and a run is ended after 1 hour. A run can start while the one before it still works, so make the command safe for that.
- **Access.** Azure gives no job the app's own identity, so each schedule has one of its own. Shipelle gives it the same databases, data sets and services as the app, with the same role and never more. What you attach later reaches it, and what you detach is taken from it. In a database its user has a name of its own, `<app>.<name>.<suffix>`, which `PGUSER` and `DATABASE_URL` hold. `shipelle db users list` shows it as a schedule.
- **An Azure role given by hand to the app's own identity does not reach its schedules.** Give the role to a shared identity instead, and name that in `identities` (see "Identities" below): the app and its schedules both carry it.
- Take a schedule out of the file and the next `shipelle deploy` removes its job, its access and its identity, with the list of its runs. `shipelle destroy` removes all of them. `shipelle stop` does not stop the schedules.
- When a schedule cannot be set up or removed, or its access cannot be given or taken, the command says so and exits 1. The app itself may be changed by then: run `shipelle deploy` again once the cause is fixed.

## Tags: group your apps

An app names its own key:value tags in `deploy/app.toml`, so the Apps list and `shipelle apps` can group one app family in a shared environment, as a fly.io org groups its apps:

```toml
[tags]
group = "shop"
team = "platform"
```

- `shipelle deploy` writes them to the app; `shipelle config` shows them. A deploy sets exactly the file's tags: a tag removed from the file is removed from the app. `shipelle secrets set`, `shipelle secrets deploy`, `shipelle db attach` and the other verbs that roll a revision keep them.
- `shipelle apps --json` and `shipelle status <app> --json` show them as `"tags": {"group": "shop", ...}`. The dashboard's Apps list shows each as a `group:shop` chip beside the tags shipelle computes (`active`, `type`, `access`, `health`, `protected`); a click on it, or the filter `group:shop`, lists only the apps that carry it.
- Keys are lowercase letters, digits and hyphens, starting with a letter (up to 31); values are lowercase letters, digits, `.`, `_` and `-` (up to 63); at most 10 tags. `active`, `access`, `health`, `protected` and `order` are refused, as shipelle sets them itself. `[env.<name>.tags]` overrides a value for one environment.

## Identities: attach a shared managed identity

An app can carry user-assigned managed identities beside its own, by name, in `deploy/app.toml`:

```toml
identities = ["reports-reader"]
```

- `shipelle deploy` attaches each named identity beside the registry pull identity and keeps it on every redeploy. It never detaches one: an identity already on the app stays.
- A name must be on the shipelle server's allow list for its environment, `SHIPELLE_SERVER_APP_IDENTITIES` (a comma list of user-assigned identity resource ids; the name is the last part of each id). When your entry is limited to named apps (see `shipelle help auth`), you may name only an identity that the app already has. A name off the list refuses the deploy, naming the identities the server allows, and nothing is written. Unset, the server allows none.
- The shipelle server's own identity needs Managed Identity Operator on each allowed identity, or Azure refuses the deploy.
- `shipelle status <app>` lists the app's attached user-assigned identities as `identities`; `--json` as `"identities": [...]`. `[env.<name>] identities` overrides the list for one environment.

## Extra internal ports, as fly [[services]]

An app serves more than one port, and other shipelle apps reach the extra ones inside the environment, as fly.io's `[[services]] internal_port` reached over flycast. Each `[[ports]]` entry is a TCP port (gRPC over plaintext h2c, or any protocol), never public: `access`, the custom domain, sign-in and the probes apply to `port` only.

```toml
port = 8080
health = "/healthz"

[[ports]]
port = 9090
name = "grpc"
```

Another app dials `<app>:<port>`, here `search:9090`, as plaintext h2c (a gRPC client with insecure credentials; callers authenticate in the app, as on flycast). `shipelle status <app>` shows each port and the address to dial; `shipelle config` shows them before a deploy. At most 5 extra ports; a port equal to `port` or given twice is refused. A deploy without `[[ports]]` removes them. `examples/grpc` is a stdlib-only gRPC server and client that proves the call between two shipelle apps.

## Limits on container apps

The operator of an environment can limit the cpu and memory of one replica, the most replicas of one app, and the number of container apps. `shipelle env` shows the limits that are set. Without a limit nothing is refused for it.

- A deploy, `shipelle scale`, a rollback or `shipelle releases rollback` that would go above a limit is refused, and nothing is changed. The message names the setting and its value, says how much is used now, and that the operator can raise it.
- What the file leaves out is measured by its default: 0.5 cores, 2Gi for each core, and as `max` in `[scale]` the larger of `min` and 1.
- An app that is already above a limit keeps running. It can be stopped, started, restarted, destroyed and made smaller, also when it is then still above the limit. Another deploy of it at the same size is refused.
- The number holds the container apps that shipelle made, also stopped ones. Sandboxes and the jobs of schedules are not in it.

## Scale by requests, as fly concurrency

`concurrency` in `[scale]` says how many requests one replica takes at once, as the concurrency setting of fly.io does:

```toml
[scale]
min = 0
max = 5
concurrency = 50
```

- When the replicas have more requests at once than that, Azure adds another, up to `max`. It is the target Azure scales by, not a cap: no request is refused for it. With `max` 1 it changes nothing.
- `shipelle deploy` writes it to the app's scale rule `shipelle-requests` in Azure, and leaves any other rule there as it is. `shipelle config` and `shipelle status <app>` show it as `requests`; `--json` has it as `concurrency`. `shipelle scale` keeps it.
- It is a whole number of at least 1; `shipelle config` and `shipelle deploy` refuse any other. Without it, `shipelle deploy` sets no such rule, and a deploy after you take it out of the file removes the one it made. An app with no scale rule at all has Azure's own limit.
- `[env.<name>.scale]` overrides it for one environment.

## One file, several environments

The file's top level is the base for every environment. A table `[env.<name>]` overrides it in that environment only:

```toml
name = "web"
port = 8080

[env.dev.scale]
min = 0

[env.staging]
access = "public"
```

`shipelle deploy`, `shipelle config`, `shipelle init` and `shipelle secrets sync` use the chosen environment: the one `--env <name>` or `SHIPELLE_ENV` names, or the default. `shipelle config --env staging` shows the result before a deploy.

## Several apps in one repo, as fly deploy --config

A repo that builds several apps (one module, one Dockerfile with a target per app) keeps one configuration file per app and names it with `--config <file>`, as `fly deploy --config`. `shipelle deploy`, `shipelle config`, `shipelle init` and `shipelle secrets sync` read that file in place of `<dir>/deploy/app.toml`:

```text
shipelle init --config deploy/web.toml --port 8080
shipelle init --config deploy/worker.toml --port 9090
shipelle config --config deploy/web.toml
shipelle deploy --config deploy/web.toml --tag "$TAG"
shipelle deploy --config deploy/worker.toml --tag "$TAG"
shipelle secrets sync web --config deploy/web.toml
```

- Each file is a whole `deploy/app.toml`: its own `name`, `image`, `port` and the rest. `shipelle init --config <file>` names the app after the file (`deploy/web.toml` is app `web`) unless `--name` says otherwise.
- A pipeline with a matrix over the apps passes each row's file: `shipelle deploy --image "$APP:$SHA" --config "deploy/$APP.toml"`. `--image <app>:<tag>` is refused when `<app>` is not the file's app.
- `--dir` keeps its meaning (the repo whose `deploy/app.toml` is read, default `.`); giving `--dir` and `--config` together is refused.

## Push your own image, as fly deploy --image

Without an image pipeline, push the image yourself to the environment's registry and deploy it. As fly.io: fly apps create, fly auth docker, docker push, fly deploy --image.

```sh
shipelle apps create web
shipelle auth docker
docker build -t exampleregistry.azurecr.io/apps/web:v1 .
docker push exampleregistry.azurecr.io/apps/web:v1
shipelle deploy --image web:v1
```

- `shipelle apps create <app>` checks the name and prints the app's repository, `exampleregistry.azurecr.io/apps/<app>`. Nothing is created until you push and deploy. `shipelle destroy <app>` deletes that repository with the app.
- `shipelle auth docker` logs Docker in to the environment's registry with a token that lasts 1h and may push to `apps/*` only (`apps/<app>` only with a deploy token, below, and only your own apps when the operator limits you to named apps, see `shipelle help auth`). shipelle passes the password to `docker login` on stdin and never prints it. Run it again when the hour is up.
- `shipelle deploy --image <app>:<tag>` deploys that image with `deploy/app.toml`, whose app must be `<app>`. It takes `--image` or `--tag`, not both.

## Deploy from a pipeline, as FLY_API_TOKEN

A repo's pipeline deploys its app with a deploy token, as fly.io's `fly tokens create deploy` and `FLY_API_TOKEN`. Nobody signs in, and the pipeline uses only shipelle and docker: no Azure command and no infrastructure code.

1. Once, signed in yourself: run `shipelle tokens create hello --name ci`. It prints the token once, on stdout. Keep it as the pipeline's secret `SHIPELLE_API_TOKEN` (an Azure DevOps secret variable or a GitHub Actions repository secret).
2. In the pipeline, with `SHIPELLE_API_TOKEN` set, `shipelle` sends the token instead of a sign-in. `shipelle auth docker` (its app read from `deploy/app.toml`, or `--app`) gets a 1h push token for `apps/<app>` only, which also pulls the images that the operator shares (`SHIPELLE_SERVER_SHARED_IMAGES`), such as a base image. `shipelle deploy --image <app>:<sha>`, `shipelle status <app>` and `shipelle prove <app> <guarded environment>` work for that app.
3. The token is refused (403) for any other app and for everything else: secrets, exec, logs unless it is created with `--logs`, destroy, scale, restart, stop, start, db and token management. An expired, revoked or wrong token is refused with 401.
4. A pipeline that pushes secrets, such as one exporting from Infisical, uses a secrets token instead: `shipelle tokens create hello --scope secrets --name infisical`. It may run `shipelle secrets set`, `import`, `unset`, `list` and `deploy` for that app, and nothing else; it never reads a value (see `shipelle help secrets`). `--scope deploy` is the default.
5. A pipeline that reads what its app printed, such as the output of a release command, uses a deploy token created with `--logs`: `shipelle tokens create hello --name ci --logs`. It may also run `shipelle logs hello`, for its own app only. Without `--logs` a deploy token reads no logs, because a log can hold data of customers. The choice is made when the token is created: a token that exists is not changed, so create a new one and revoke the old one.
6. A program that only stops and starts apps uses a start-stop token instead, for one or more apps: `shipelle tokens create web orders-api --scope start-stop` (see `shipelle help auth`).

Azure DevOps:

```yaml
# azure-pipelines.yml: deploy app hello to your environment on every push to main.
# SHIPELLE_API_TOKEN is a secret pipeline variable holding the token from shipelle tokens create hello.
trigger:
  branches:
    include: [main]
pool:
  vmImage: ubuntu-latest
steps:
  - script: curl -fsSL https://shipelle.example.com/download/install.sh | bash -s -- --from https://shipelle.example.com
    displayName: Install shipelle
  - script: |
      set -e
      export PATH="$HOME/.local/bin:$PATH"
      shipelle auth docker
      docker build -t exampleregistry.azurecr.io/apps/hello:$(Build.SourceVersion) .
      docker push exampleregistry.azurecr.io/apps/hello:$(Build.SourceVersion)
      shipelle deploy --image hello:$(Build.SourceVersion)
      shipelle status hello
    displayName: Deploy
    env:
      SHIPELLE_API_TOKEN: $(SHIPELLE_API_TOKEN)
```

GitHub Actions:

```yaml
# .github/workflows/deploy.yml: deploy app hello to your environment on every push to main.
# SHIPELLE_API_TOKEN is a repository secret holding the token from shipelle tokens create hello.
on:
  push:
    branches: [main]
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: curl -fsSL https://shipelle.example.com/download/install.sh | bash -s -- --from https://shipelle.example.com
      - run: |
          set -e
          export PATH="$HOME/.local/bin:$PATH"
          shipelle auth docker
          docker build -t exampleregistry.azurecr.io/apps/hello:$GITHUB_SHA .
          docker push exampleregistry.azurecr.io/apps/hello:$GITHUB_SHA
          shipelle deploy --image hello:$GITHUB_SHA
          shipelle status hello
        env:
          SHIPELLE_API_TOKEN: ${{ secrets.SHIPELLE_API_TOKEN }}
```

- Every caller of the shipelle server's `/v1` routes must send the header `X-Shipelle-Client`, a published service excepted. `shipelle` sends it with its version. A CLI of v0.6.0 or older does not, so the server refuses it (403) until it is updated: a pipeline that keeps its own copy of `shipelle` runs `shipelle update` or installs it again, as the examples above do on each run. A script that calls `/v1` without `shipelle` sends the header itself, with any value. The mark is no protection, because any client can send it: the token still decides what a call may do.
- A token lasts 90 days unless you choose otherwise with `--expiry`, from 1h up to 365d. `shipelle tokens list hello` shows each token's id, name, scope (`deploy, logs` for one created with `--logs`), creator and expiry, never the token. `shipelle tokens revoke hello <id>` ends a token within a minute. `shipelle destroy` revokes all of the app's tokens, and takes the app off a start-stop token that names others too.
- A token does no more than the one who made it. When the operator limits them to named apps (see `shipelle help auth`), their token follows the same rules for the image and the `identities` of a deploy and for `shipelle auth docker`, and is refused (403) once its app is outside the limit. Whoever holds a token that someone without a limit made is not held by a limit, so do not give one to a limited person or agent.
- The shipelle server keeps only a SHA-256 hash of each token, in its Key Vault as `shipelletoken--<id>`. It logs `token.create` and `token.revoke` with the person who ran them, and logs each call made with a token as `token:<id> (<app>)`, with every app of a start-stop token.

## Prove that a digest is healthy

Guarded environments are not finished. Make no environment a guarded one yet. So far an environment makes the proof, and a guarded one turns a deploy with a valid proof into a request, which nothing can approve yet. fly.io has nothing like it.

`shipelle prove hello prod --env staging > hello.proof` writes a signed proof that the image digest of `hello` is healthy in `staging`, for the guarded environment `prod`.

- The proof goes to stdout, and what it says to stderr. `--json` gives `proof` with `env`, `for`, `app`, `digest`, `revision`, `made` and `ends`. It ends after 24 hours and holds no secret.
- `--digest sha256:...` refuses the proof when the app runs another digest.
- A person who may deploy the app may run it, and so may the app's deploy token.
- It is refused, with the reason and exit code 1, when the app is not healthy, is stopped, divides its traffic between two releases, as during a canary, or runs as a sandbox.
- It is also refused when the app runs its image by tag, because a tag can move. `shipelle releases -a hello` shows the version that serves, and `shipelle releases rollback <version> -a hello` runs the same release by its digest.
- The first proof of an environment takes about 30 seconds, while the server makes its key. An admin sees the public key with `shipelle proof-key`, and `shipelle proof-key replace` makes another (see `shipelle help server`).

## Deploy to a guarded environment

Guarded environments are not finished. Make no environment a guarded one yet. Nothing can approve a request yet, so a guarded environment takes no deploy at all.

`shipelle deploy --image hello:v1 --env prod`, where `prod` is guarded, deploys nothing. It makes a request, prints its ID, the digest and when it ends, and exits 0. `--json` gives them as `request`, `digest` and `ends`, with `deployed` false.

- **The proof.** The server of `prod` finds the digest of the tag in its own registry. `shipelle` then gets the proof for it from the environment before, such as `staging`, with the sign-in that it keeps there. So run `shipelle env add` and `shipelle login --env staging` once. It never sends `SHIPELLE_API_TOKEN` there.
- **In a pipeline.** Get the proof in an earlier step with the token of `staging`, `shipelle prove hello prod --env staging > hello.proof`, and give it with `shipelle deploy --image hello:v1 --env prod --proof hello.proof`.
- **No valid proof, no request.** When there is none, or it has ended, was changed, or is from another environment or key or for another environment, app or digest, the command names the reason and exits 1. So it does when the image is not in the registry of `prod`: copy it there with its digest unchanged.
- **Everything in `deploy/app.toml` needs a request**, also when the image stays the same. A secret, a scale, a restart, a stop, a start, a destroy, `shipelle exec`, an attach or detach, and a domain do not. `shipelle releases rollback` puts back a release that was healthy in `prod`. `--canary` and a sandbox are refused.
- **See them.** `shipelle requests --env prod` lists the open requests, and `shipelle requests <ID> --env prod` shows one: the digest, who asked, the proof, and what changes in `deploy/app.toml`. Where the file repeats the value of a secret of the app, the name of the secret is shown in its place. A request ends with its proof, when a newer one for the app takes its place, or when the app is destroyed.

## Databases, as fly mpg

The environment has one private Postgres server, run by the platform. The shipelle server is its administrator, as fly.io holds a Managed Postgres cluster's superuser; nobody else is. You get a database and attach it to an app with shipelle commands, as `fly mpg databases create` and `fly mpg attach`:

```sh
shipelle db create notes
shipelle db list
shipelle db attach notes -a notes
shipelle db detach notes -a notes
shipelle db delete notes
```

- `shipelle db create <db>` creates the database if it is not there yet; running it again changes nothing. A name is lowercase letters, digits and underscores, 2 to 40 long.
- `shipelle db attach <db> -a <app>` gives the app's own managed identity a role on that database only, `writer` unless `--role schema_admin|writer|reader` says otherwise, and rolls a new revision with `PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER`, `PGSSLMODE=require` and `DATABASE_URL`. There is no password: the app signs in with its managed identity's Entra token (scope `https://ossrdbms-aad.database.windows.net/.default`) as the password. The app must have been deployed once, so it has its identity, and is attached to one database at a time. `shipelle deploy` keeps the variables.
- The roles are fly's: `schema_admin` reads and writes all data and changes structure (tables, schemas) in that database, and its variables add `PGOPTIONS=-c role=<db>_schema_admin` so what it creates belongs to the database's schema_admin role and the other roles can use it; `writer` reads and writes data, with no structure changes; `reader` reads only. No role can reach another app's database.
- `shipelle db detach <db> -a <app>` takes the app's role on the database away and removes the variables, with a new revision. The app's Postgres login stays on the server with no database, until `shipelle destroy` removes it with the app.
- `shipelle db delete <db>` deletes the database with all its data, as `fly mpg databases delete`.
  - It needs the level admin where the operator named the people of the environment, and the database's name typed at a prompt, or `--confirm <db>`.
  - **shipelle cannot bring the database back.** Azure can only restore the whole server to an earlier time, while its backups last: `shipelle db backup list <db>` shows these times. Look at them before you delete, because the command answers only for a database that is there.
  - While an app or a schedule is attached to it, or has a role on it, the command is refused, names each one and changes nothing. Nothing forces it: run `shipelle db detach <db> -a <app>`, or `shipelle db users remove <db> <app>`, first.
  - The prompt says who else still has a role on the database and who has open connections to it. They lose the role, and the connections are ended. Their Postgres logins stay.
  - It is refused for a database that shipelle did not create, for the cache of the dashboard and for the databases of Postgres itself.

- When your entry is limited to named apps (see `shipelle help auth`), you see and connect to only the databases that one of these apps is attached to with `shipelle db attach`, and may detach these apps: someone without a limit creates and attaches databases and gives the roles, and an admin deletes them.

### Who uses a database, as fly mpg users

The account holder decides who may use each database, people and apps, with fly's three roles. A person is named by their sign-in address, found in Entra by it, and signs in to Postgres with their own Entra identity; nobody gets a password, and nobody but the shipelle server holds server admin.

```sh
shipelle db users add notes dev@example.com --role schema_admin
shipelle db users list notes
shipelle db users set-role notes dev@example.com writer
shipelle db users remove notes dev@example.com
```

- `shipelle db users add <db> <person|app> [--role schema_admin|writer|reader]` gives a person (by their sign-in address) or an app (by name, through its managed identity) a role on that database, `writer` by default. Someone who already has a role is refused, naming `set-role`.
- `shipelle db users set-role <db> <person|app> <role>` changes the role; `shipelle db users remove <db> <person|app>` takes it away.
- `shipelle db users list <db>` shows each member, their role, whether it is a person, an app or a schedule of an app, and which app `shipelle db attach` attached. An attached app's role changes with `shipelle db attach <db> -a <app> --role <role>` and goes with `shipelle db detach`, which also handle its variables.

### The times a database can be restored to, as fly mpg backup list

```sh
shipelle db backup list notes
```

- `shipelle db backup list <db>` shows the earliest and the latest time that `<db>` can be restored to, and the backups that Azure has completed between them, the newest first. Any time from the earliest to the latest can be chosen, not only that of a backup. Times are in UTC. `--json` gives them as `earliest`, `latest` and `backups`; without a time to restore to, `earliest` and `latest` are left out.
- The latest time is five minutes ago, because Azure can take that long to save a change.
- The command only reads. It restores nothing and creates no server.
- shipelle has no command that restores. Azure restores the whole Postgres server, with every database on it, as a new server that costs money until it is removed. To put a mistake right, give the operator the database, the server and the time to go back to; they restore it in Azure.

### Connect to a database, as fly mpg connect

A person with a role on a database opens psql on it as themselves. The server stays private: the shipelle server reaches it in the environment's network and relays the session.

```sh
shipelle db connect notes
shipelle db connect notes -- -c 'select current_user'
```

- `shipelle db connect <db>` checks you have a role on `<db>` (`shipelle db users list`), then the shipelle server starts an Entra sign-in and prints its message: open the page, enter the code and sign in as yourself, the person signed in to shipelle. The shipelle server signs in to Postgres as your role with your own Entra token. The token stays on the shipelle server: the CLI never sees it, and no password is used.
- shipelle then runs your `psql` against a local port that it relays to the shipelle server, so you can do only what your role allows. A schema_admin session acts as `<db>_schema_admin`, so what you create belongs to the database's schema_admin role. Arguments after `--` go to psql, and psql's exit code is shipelle's.
- You need the PostgreSQL client (`psql`) installed. Ctrl+C's cancel is not relayed; psql says it could not send the cancel request.
- With no role you are refused, naming `shipelle db users add`.

## Redis

An environment may have one Redis, run by the platform and shared by its apps. An app gets its address and a credential of its own as secrets:

```sh
shipelle redis attach -a web
shipelle redis detach -a web
```

- `shipelle redis attach -a <app>` sets two secrets on the app and rolls a new revision:
  - `REDIS_URL`: the address with the app's own user and password, as Redis clients take it.
  - `REDIS_KEY_PREFIX`: `<app>:`.
- Every key and channel the app uses must start with `REDIS_KEY_PREFIX`. Redis refuses any other with `NOPERM`, so no app reads the keys of another.
- `SCAN`, `KEYS`, `RANDOMKEY`, `FUNCTION`, `CLIENT TRACKING`, module commands and the commands that administer Redis or empty it are refused too, because they reach beyond the app's keys. Scripts with `EVAL` work.
- The app must have been deployed once, and must have no `REDIS_URL` or `REDIS_KEY_PREFIX` of its own. `shipelle deploy` keeps the secrets, and shipelle never prints the password.
- Run it again to replace the password: the old one stops working at once and the app gets the new one in a new revision.
- `shipelle redis detach -a <app>` ends the credential and removes the two secrets, with a new revision. `shipelle destroy` ends it too. The keys stay until they expire.
- In an environment without a Redis both commands say that none is configured, and name the setting for the people who run the shipelle server.

## A private app with a database, from start to end

An app `notes` that keeps its data in Postgres and calls an outside API, from its own repo:

```sh
shipelle apps create notes
shipelle auth docker
docker build -t exampleregistry.azurecr.io/apps/notes:v1 .
docker push exampleregistry.azurecr.io/apps/notes:v1
shipelle deploy --image notes:v1
shipelle db create notes
shipelle db attach notes -a notes --role schema_admin
printf '%s' "$KEY" | shipelle secrets set notes API_KEY
shipelle status notes
```

1. `deploy/app.toml` leaves `access` unset, so the app is private: `https://notes.shipelle.example.com` answers only after sign-in to the operator's tenant.
2. The first `shipelle deploy` creates the app with its own managed identity, which `shipelle db attach` then gives a role on the database. The app creates its own tables, so it is attached as `schema_admin`.
3. `shipelle secrets set` rolls a new revision with the secret as an environment variable; `shipelle secrets list notes` names it, never its value.
