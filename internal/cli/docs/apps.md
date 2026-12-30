Reading and operating apps that `shipelle deploy` created:

```sh
shipelle apps
shipelle status web
shipelle releases -a web
shipelle releases rollback v3 -a web
shipelle logs web --since 30m --tail 200
shipelle scale web --min 0 --max 3
shipelle restart web
shipelle exec web -- env
```

- `shipelle apps create <app>` sets an app up for its first `docker push` and `shipelle deploy --image` (see `shipelle help deploy`).
- `shipelle apps` lists every app by name: its type, which is `container` or `sandbox`, image, revision, health, URLs and replicas. An app's URLs are every address it answers on: its custom domains (`https://<app>.shipelle.example.com` for a public or private app, where `shipelle.example.com` is the environment's domain, listed first) and the Azure default; an internal app shows `internal`. `--json` gives them as `urls` (scripts should read that, not the table). `shipelle status <app>` shows one app's revisions.
- An app that `shipelle deploy` runs as a sandbox (`type = "sandbox"`, see `shipelle help deploy`) is in the same table. `HEALTH` then shows the state of the sandbox, and what a sandbox does not have, such as replicas and a URL, is a dash. So is an image that Azure does not tell. While a deploy replaces a sandbox, the app is there once.
- Sandboxes in the environment's groups that shipelle did not deploy are in a table of their own below it: id, group, labels, CPU, memory, disk, state and age. A group that cannot be read is named with the reason, on stderr, and the exit code stays 0.
- `shipelle apps --json` gives one list. Each app has `name` and `type`. A container app has no `kind`. After the container apps comes each sandbox, with `"kind": "sandbox"`, `id`, `group`, `region`, `labels`, `cpu`, `memory`, `disk`, `state` and `created`. One that shipelle deployed also has `name`, `"type": "sandbox"`, `image` and `revision`; one without `name` is not an app of shipelle. A group that cannot be read is an entry with `"kind": "unreadSandboxGroup"`. New after v0.6.0: `type` on every app, and `name`, `image` and `revision` on a sandbox that shipelle deployed. A command for an app is refused for a sandbox's id: shipelle changes only a sandbox that it deployed, by the name of its app. `shipelle status <app>` then shows its state, image digest, size, age and group.
- `shipelle releases -a <app>` lists what the app has run, newest first, one line for each `shipelle deploy`: its version (`v1`, `v2` and so on), image, digest, time, who deployed it and its state, and `yes` under `SERVING` for the one that serves. A deploy by an app's token shows the token's id. The state is `complete`, `pending` while a deploy is not healthy yet, or `failed` when it was rolled back or Azure says that it failed or is unhealthy. A scale or a secret makes a new revision but no new release. `--json` gives `releases`, each with `version`, `revision`, `image`, `digest`, `deployedAt`, `deployedBy`, `state` and `serving`. The digest is what the tag named when it was deployed, and a dash when the registry did not tell. The server keeps the newest releases, about a hundred. A deploy by a server without this command is not in the list, and `shipelle destroy` removes the list.
- `shipelle releases rollback <version> -a <app>` puts an earlier release back, for a deploy that was healthy but wrong. The image, by its digest, and the `deploy/app.toml` of that release run as a new release, at the top of the list.
  - The release that serves goes on serving until the other is healthy. For a container app the new revision starts beside it without traffic, and its port, access, tags and all traffic change only then. When it is not healthy within `--timeout` (default 10m), it is deactivated, the release that served goes on, and the exit code is 1. When a newer deploy took its place meanwhile, the exit code is 1 too, and the newer one keeps the traffic. A sandbox is replaced as `shipelle deploy` replaces it.
  - The app's `[[schedules]]` become those of the old file when the release takes the traffic, and stay as they are when it does not. When one cannot be set up or removed, the release serves all the same, and the command says so (`problem` with `--json`) and exits 1.
  - The app's present secrets are used, not those of that time, and the output says so (`"secrets": "present"` with `--json`). A secret that the old file declares and that is no longer set refuses it. Data, in a database, a bucket or a volume, stays as it is.
  - A version that is not in the list is refused, and so is one whose `deploy/app.toml` the server does not keep: a deploy by a server without this command, one so old that its file no longer fits, or a file too large to keep (more than about 18 KB when compressed). Nothing is changed then. An app's deploy token is refused.
- `shipelle logs <app>` reads the app's console logs (`--since` up to 24h, `--tail` up to 1000); `--follow` keeps polling.
- `shipelle runs <app>` shows the last runs of the commands that the app runs on a schedule (`[[schedules]]`, see `shipelle help deploy`), newest first: the schedule, when the run started and ended, its result and the last 200 lines it printed. `--limit` is 10 by default and up to 50. Azure keeps the last 100 runs of a schedule, and its output can take a few minutes to arrive.
- `shipelle scale <app> --min N --max M` sets replicas; `--min 0` scales to zero when idle, and the first request after that takes a few seconds. Azure applies a scale change as a new revision, so `shipelle scale` rolls one, as deploy does. `shipelle scale` and `shipelle deploy` wait up to a minute for Azure to apply the change: they say done, print Azure's error code and message when Azure fails it, or say it is still in progress. While Azure is still applying an earlier change, they answer "try again in 30s".
- `shipelle status <app>` shows the app's provisioning: a failed change, or one still in progress after 10 minutes, gets a warning line with the remedy. `shipelle restart` on a failed app first re-applies its current scale, which clears the failure.
- `shipelle restart`, `shipelle stop` and `shipelle start` act on the app; `shipelle destroy <app> --confirm <app>` deletes it (its sandbox with its snapshots and the disk images made for it, when it has type sandbox), the app's own secrets (never the global ones) and its registry repository `apps/<app>` with every tag, its schedules, its Redis credential, and its volumes with their data (see the safety rules). Run on an app that is already gone, it removes the secrets and repository left behind.
- The shipelle dashboard does the same without a terminal: an app's page (`https://shipelle.example.com/apps/<app>`) has Stop or Start and Delete, and shows the app's load of the last hour; the page of an app that runs as a sandbox has Stop and Start. Delete needs the app's name typed, as `shipelle destroy` does, and the shipelle server applies the same rules and refusals and logs who acted.
- **Protected apps.** An app is protected when it is the shipelle server itself, carries the tag `Protected=true`, or was not made by shipelle (it lacks the tag `ManagedBy=shipelle`). `shipelle apps` shows it in the `PROTECTED` column, `shipelle status` prints `protected    yes (<why>)`, `--json` carries `protected` and `protectedBy`, and the dashboard marks it. The shipelle server refuses `shipelle destroy`, `shipelle stop`, `shipelle scale --min 0`, `shipelle deploy` and every secrets roll (`shipelle secrets set|import|unset` without `--stage`, `secrets deploy`, `secrets sync`) on it, naming the protection; `shipelle secrets sync --global` skips it. Restart, start and scaling with `--min 1` or more still work. `shipelle release` is the only way the shipelle server's own app changes; no shipelle command removes the tag.
- `shipelle exec <app>` opens a shell in a running replica; `shipelle exec <app> -- <command> [args]` runs one command and exits with its exit code (`--json` gives the output and code). Arguments are quoted for you: use `-- sh -c '...'` for pipes and redirects. stdout and stderr arrive merged, as a terminal shows them. Without `--`, input piped to it runs as a script. When Azure throttles exec (429), the replica is not ready yet (just after a deploy or restart) or Azure fails to issue the exec token (409 ErrorGeneratingAuthToken, which the shipelle server itself retries a few times first), `shipelle exec` says so and retries, waiting what the server asks and at most 30 s a time: up to 6 tries (150 s) for a throttle, 3 for the rest. Azure limits exec sessions per app, not per replica: about 7 sessions back to back go through, then Azure refuses new ones for up to about 2 minutes, and a steady pace gets about one session every 40 s. Space out scripted calls rather than run them in a tight loop. "The replica closed the exec session before the command started" means the command never ran (shipelle retries it once); "the session ended while the command ran" means it may have run and its exit code is unknown (shipelle never retries that).

## A domain of its own

```sh
shipelle certs add www.example.com -a web
shipelle certs remove www.example.com -a web
```

- `shipelle certs add <domain> -a <app>` makes a public or private app answer at `https://<domain>`, with a certificate that Azure makes and renews. An internal app is refused.
- **Records first.** While the domain's DNS records are missing, the command prints the exact ones to make (type, name and value), changes nothing in Azure and exits 1. Make them with the domain's DNS provider, and run it again: shipelle makes no DNS record. A subdomain has a CNAME straight to the app's Azure address, with no proxy in between, and the root of a domain has an A record. Where a subdomain cannot have a CNAME, an A record to the environment's address works too. Both have a TXT record at `asuid.<domain>`. Keep them, because Azure needs them to renew the certificate.
- **It can take several minutes.** The command waits up to 20 minutes. When it stops before the end, run it again and it goes on from there. When Azure makes no certificate, the command says why and takes the domain off the app again. Keep the app started meanwhile, and let a CAA record, if the domain has one, allow `digicert.com`.
- The domain stays through `shipelle deploy` and `shipelle domains sync`. On a private app, sign-in works at the domain too.
- `shipelle certs remove <domain> -a <app>` removes the domain from the app, the certificate that shipelle made and the sign-in callback, and nothing else. A domain that was bound without shipelle is refused. The DNS records are yours to remove, and `shipelle destroy` removes the certificates of the app's domains.
- With `--json`, `state` is `bound`, `removed`, `records` (they are missing, and are in `records`) or `pending` (not finished in time). Both commands need a person or agent who may deploy; an app's deploy token is refused.

## Remove old images

`shipelle images prune <app> --keep N` removes old images from the app's registry repository, `apps/<app>`. Look first with `--dry-run`, which shows the same list and removes nothing:

```sh
shipelle images prune web --keep 10 --dry-run
shipelle images prune web --keep 10 --keep-image v1.4.0,v1.5.2
```

- **What stays.** The newest N images, by the time each was first pushed. Every image that an app or job of the environment uses, whichever app that is: in an active revision, in the revision that a failed deploy would go back to, or in a sandbox that shipelle deployed. Every image that `--keep-image` names by tag or `sha256:` digest. Every image that is locked against deletion in the registry. These stay in addition to the newest N.
- **What shipelle cannot see.** An image that runs elsewhere, such as in another environment or in a sandbox that shipelle did not deploy, is not known to be in use. Name it with `--keep-image`. The app need not be deployed, so this works on a repository that only others run.
- **Multi-platform images.** An image with several platforms counts as one. It is removed with its parts, except a part that an image that stays also has. An image without a tag counts as an image too; a signature attached to an image does not, and goes with its image.
- **When it refuses.** Nothing is removed when `--keep-image` names an image that is not in the repository, when shipelle cannot read what is in use, or when the app is protected.
- Do not push to the repository or deploy an old image from it while images are removed. A removed image cannot be brought back. When the command stops halfway, run it again.
- `--json` gives `kept`, each with its `reason`, `removed` and `wouldRemove`, each with its `parts`. The shipelle server removes the images; the sign-in of `shipelle auth docker` still cannot delete. It needs a person or agent who may deploy, and an app's deploy token is refused. New after v0.6.0.

## An app that runs as a sandbox

- **Stop and start.** `shipelle stop` ends the compute and keeps the sandbox: Azure takes a snapshot of it, and `shipelle apps` still lists it, as Stopped. `shipelle start` runs it again from there. Each waits up to 90 seconds and says when Azure has not finished by then.
- **Exec.** `shipelle exec <app> -- <command> [args]` runs one command and exits with its exit code. stdout and stderr arrive apart (`output` and `stderr` with `--json`), when the command has ended. Shipelle waits at most 200 seconds for it; after that the command may still run. No shell is added, so use `-- sh -c '...'` for pipes, and `--replica`, `--container` and `--shell` are refused. A stopped sandbox must be started first.
- **No shell and no logs.** `shipelle exec <app>` without a command and `shipelle logs <app>` are refused: Azure gives a session and the output of the main process only over connections whose messages it does not document. Let the program write to a file as well, and read it with `shipelle exec <app> -- cat <file>`.
- **Refused, with the reason:** `shipelle scale`, `shipelle restart`, `shipelle secrets deploy`, volumes, attaching a database, Redis, bucket or service, and giving it a database role with `shipelle db users`. `shipelle storage destroy` and `shipelle db users remove` still work, to clear what an earlier container app left. A sandbox has no replicas, revisions, volumes or identity of its own.

## The dashboard's Apps list

The dashboard, at the shipelle server's address, lists the apps under a filter: `key:value` tags, `order:<name|access|health|replicas>` and free text matched against each app's name, latest revision and image. Every part must match. It opens with `active:yes order:name`; Clear filter lists every app, and a click on a tag adds it to the filter.

- `active:yes` means at least one replica runs now, so an app scaled to zero is `active:no` until a request wakes it, as is a stopped one. A sandbox is `active:yes` while its state is Running.
- `type:container` and `type:sandbox` say what an app runs as. A sandbox has no `access:`, `health:` or `protected:` tag, and shows its state in place of the URL and replicas.
- `access:`, `health:` (`healthy`, `unhealthy`, `failed` or `unknown`) and `protected:yes` are set by shipelle; the rest are the tags the app's own file gives it (see `shipelle help deploy`).
- Sandboxes that shipelle did not deploy, when the environment has them, are in a table below the apps, which the filter does not change.
- An open page follows changes by itself, and shows when its data was collected.
