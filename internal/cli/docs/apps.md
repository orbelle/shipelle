Reading and operating apps that `shipelle deploy` created:

```sh
shipelle apps
shipelle status web
shipelle logs web --since 30m --tail 200
shipelle scale web --min 0 --max 3
shipelle restart web
shipelle exec web -- env
```

- `shipelle apps create <app>` sets an app up for its first `docker push` and `shipelle deploy --image` (see `shipelle help deploy`).
- `shipelle apps` lists every app: image, revision, health, URLs and replicas. An app's URLs are every address it answers on: its custom domains (`https://<app>.shipelle.example.com` for a public or private app, where `shipelle.example.com` is the environment's domain, listed first) and the Azure default; an internal app shows `internal`. `--json` gives them as `urls` (scripts should read that, not the table). `shipelle status <app>` shows one app's revisions.
- `shipelle apps` also lists the Azure sandboxes of the environment, in a table of their own, when the operator has named their groups: id, group, labels, CPU, memory, disk, state and age. With `--json` they follow the apps in the same list, each with `"kind": "sandbox"`; an app has no `kind`. A group that cannot be read is named with the reason, on stderr or as an entry with `"kind": "unreadSandboxGroup"`, and the exit code stays 0. shipelle changes no sandbox: a command for an app is refused for a sandbox's id.
- `shipelle logs <app>` reads the app's console logs (`--since` up to 24h, `--tail` up to 1000); `--follow` keeps polling.
- `shipelle scale <app> --min N --max M` sets replicas; `--min 0` scales to zero when idle, and the first request after that takes a few seconds. Azure applies a scale change as a new revision, so `shipelle scale` rolls one, as deploy does. `shipelle scale` and `shipelle deploy` wait up to a minute for Azure to apply the change: they say done, print Azure's error code and message when Azure fails it, or say it is still in progress. While Azure is still applying an earlier change, they answer "try again in 30s".
- `shipelle status <app>` shows the app's provisioning: a failed change, or one still in progress after 10 minutes, gets a warning line with the remedy. `shipelle restart` on a failed app first re-applies its current scale, which clears the failure.
- `shipelle restart`, `shipelle stop` and `shipelle start` act on the app; `shipelle destroy <app> --confirm <app>` deletes it, the app's own secrets (never the global ones) and its registry repository `apps/<app>` with every tag, and its volumes with their data (see the safety rules). Run on an app that is already gone, it removes the secrets and repository left behind.
- The shipelle dashboard does the same without a terminal: an app's page (`https://shipelle.example.com/apps/<app>`) has Stop or Start and Delete. Delete needs the app's name typed, as `shipelle destroy` does, and the shipelle server applies the same rules and refusals and logs who acted.
- **Protected apps.** An app is protected when it is the shipelle server itself, carries the tag `Protected=true`, or was not made by shipelle (it lacks the tag `ManagedBy=shipelle`). `shipelle apps` shows it in the `PROTECTED` column, `shipelle status` prints `protected    yes (<why>)`, `--json` carries `protected` and `protectedBy`, and the dashboard marks it. The shipelle server refuses `shipelle destroy`, `shipelle stop`, `shipelle scale --min 0`, `shipelle deploy` and every secrets roll (`shipelle secrets set|import|unset` without `--stage`, `secrets deploy`, `secrets sync`) on it, naming the protection; `shipelle secrets sync --global` skips it. Restart, start and scaling with `--min 1` or more still work. `shipelle release` is the only way the shipelle server's own app changes; no shipelle command removes the tag.
- `shipelle exec <app>` opens a shell in a running replica; `shipelle exec <app> -- <command> [args]` runs one command and exits with its exit code (`--json` gives the output and code). Arguments are quoted for you: use `-- sh -c '...'` for pipes and redirects. stdout and stderr arrive merged, as a terminal shows them. Without `--`, input piped to it runs as a script. When Azure throttles exec (429), the replica is not ready yet (just after a deploy or restart) or Azure fails to issue the exec token (409 ErrorGeneratingAuthToken, which the shipelle server itself retries a few times first), `shipelle exec` says so and retries, waiting what the server asks and at most 30 s a time: up to 6 tries (150 s) for a throttle, 3 for the rest. Azure limits exec sessions per app, not per replica: about 7 sessions back to back go through, then Azure refuses new ones for up to about 2 minutes, and a steady pace gets about one session every 40 s. Space out scripted calls rather than run them in a tight loop. "The replica closed the exec session before the command started" means the command never ran (shipelle retries it once); "the session ended while the command ran" means it may have run and its exit code is unknown (shipelle never retries that).

## The dashboard's Apps list

The dashboard, at the shipelle server's address, lists the apps under a filter: `key:value` tags, `order:<name|access|health|replicas>` and free text matched against each app's name, latest revision and image. Every part must match. It opens with `active:yes order:name`; Clear filter lists every app, and a click on a tag adds it to the filter.

- `active:yes` means at least one replica runs now, so an app scaled to zero is `active:no` until a request wakes it, as is a stopped one.
- `access:`, `health:` (`healthy`, `unhealthy`, `failed` or `unknown`) and `protected:yes` are set by shipelle; the rest are the tags the app's own file gives it (see `shipelle help deploy`).
- Sandboxes, when the environment has them, are in a table below the apps, which the filter does not change.
- An open page follows changes by itself, and shows when its data was collected.
