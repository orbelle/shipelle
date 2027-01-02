# Releases

What an operator has to change for each version, and what is lost by going back from it. The newest version is first. When you update over several versions, read the section of each. [install.md](install.md#11-update-and-go-back) says how to update and how to go back.

A version is released only when it has a section here, and its release notes hold that section.

## v0.13.0

The server now renews the key of a bucket before it ends, and an app that is made again no longer gets the database rights of the old one. An operator can limit the size, replicas and number of container apps. New are also `shipelle db delete`, a token that only starts and stops apps, a deploy token that reads logs, and the page Data sources.

Two things are in this version and not finished:

- **Guarded environments are not finished. Set neither `SHIPELLE_SERVER_ENV_BEFORE` nor `SHIPELLE_SERVER_ENV_BEFORE_KEY` yet.** With either of them an environment takes no deploy at all. Nothing changes for an environment that sets neither.
- **The limit of an entry of `SHIPELLE_SERVER_DEPLOYERS` that names apps is not finished. Do not use it to separate teams.**

**Read this before you update if `SHIPELLE_SERVER_DEPLOYERS` is unset.** Everyone who signs in can then also delete a database with `shipelle db delete`, and shipelle cannot bring it back. When you do not want that, name the people first: only an `admin` may then delete one.

Before you go back to v0.12.0, see Going back to v0.12.0 below. Start-stop tokens, keys of buckets, old Postgres roles and limits each need a look first.

### Settings

- New: `SHIPELLE_SERVER_APP_MAX_COUNT`, optional. The highest number of container apps that shipelle makes, as a whole number of at least 1. When it is unset, the number has no limit.
- New: `SHIPELLE_SERVER_APP_MAX_CPU`, optional. The most cores of one replica, such as `2`. When it is unset, only Azure's limit holds.
- New: `SHIPELLE_SERVER_APP_MAX_MEMORY`, optional. The most memory of one replica, in Gi, such as `4Gi`. When it is unset, only Azure's limit holds.
- New: `SHIPELLE_SERVER_APP_MAX_REPLICAS`, optional. The highest maximum of replicas of one app, as a whole number of at least 1. When it is unset, only Azure's limit holds.
- New: `SHIPELLE_SERVER_ENV_BEFORE` and `SHIPELLE_SERVER_ENV_BEFORE_KEY`, for guarded environments. **Set neither yet**: see Guarded environments below. When both are unset, the environment is not guarded and deploys as before.
- Changed: no setting is written in another way. In `SHIPELLE_SERVER_DEPLOYERS`, an `admin` may also delete databases and see and replace the key of the health proofs, and a `deployer` may also get health proofs.
- Removed: no setting.

The server does not start, and ends with code 2, with a value of a new setting that it cannot read.

Limits on container apps:

- A deploy, `shipelle scale`, a scale in the dashboard, a rollback or a release that is put back that would go above a limit is refused with 409, and nothing is changed. The answer names the setting, its value and how much is used.
- The number counts the container apps that shipelle made, also stopped ones. It does not count the server, sandboxes, the jobs of schedules and apps that shipelle did not make.
- An app that is above a limit when you set it keeps running. It can be stopped, started, restarted, destroyed and made smaller, and its secrets can change. **Another deploy of it at the same size is refused**, so look at the sizes of your apps before you set a limit.
- An app that leaves out `cpu` and `memory` in `deploy/app.toml` counts with 0.5 cores, and with 2Gi for each core.
- `shipelle env` shows the limits that are set, as `app limits`, or `appLimits` with `--json`.
- They are no limit on money, and an app has the replicas of two revisions for a short time in each deploy. [settings.md](settings.md#limits-on-container-apps) has every rule.

Delete a database, with `shipelle db delete <database>`:

- It deletes the database with all its data, as `fly mpg databases delete` does. **Shipelle cannot bring it back.** Azure can only restore the whole Postgres server, while its backups last. `shipelle db backup list <database>` shows the times, so look before you delete.
- It asks for the name of the database, or takes it with `--confirm <database>`.
- It needs the level `admin`. While `SHIPELLE_SERVER_DEPLOYERS` is unset, everyone who signs in may do it.
- While an app or a schedule uses the database, it is refused with the name of each, and nothing forces it. It is also refused for a database that shipelle did not create and for the cache of the dashboard.
- It ends open connections and takes the role of each person on the database. Their Postgres logins stay.
- With `--json` it gives `deleted`, `users`, `connections` and, when Postgres kept a role of the database, `rolesLeft`. It then ends with exit code 1, although the database is gone. An Entra administrator of the Postgres server removes those roles with `DROP ROLE` before a database of that name is created again.
- When nobody runs it, no database is deleted: `shipelle destroy` leaves databases and tables, as before.

An app that is made again under its name, and its database:

- In v0.12.0, `shipelle destroy` left the Postgres role of the app, and the schedules of a new app of that name got its rights.
- Now `shipelle destroy` removes the role and its rights on every database. A schedule gets rights only from a role that belongs to the present identity of its app.
- `shipelle db attach` replaces a role that an old app left, also one from before this version. The new app can then sign in, and you no longer remove the role by hand.
- Schedules that have rights of an old app now lose them with the next deploy of their app. When a schedule needs the database, attach the app with `shipelle db attach`.
- When the role cannot be removed, `shipelle destroy` says so and ends with exit code 1, although the app is destroyed. A new app gets no right from that role. Shipelle removes no table, so a role that owns one stays. [A database and an app that is made again](install.md#a-database-and-an-app-that-is-made-again) in install.md says what to do for each message.

The key of a bucket is renewed by itself:

- A key is valid for a year. Before this version it then ended, and the app lost its bucket until someone ran `shipelle storage create` again.
- Now the server looks every 5 minutes. When a key has 30 days or less left, it makes a new one and gives it to the app in a new revision. This needs no setting, and holds for buckets of earlier versions too. So **an app whose key ends soon gets a new revision within minutes after the update.**
- The old key ends 70 minutes after the new revision serves. When that revision does not become healthy, the old key goes on working and the server tries again a day later.
- An app that is stopped, protected, being deployed, or with its traffic on an earlier revision gets no new key until that is over. An app that runs as a sandbox gets none at all. In each of these cases, and after a renewal that failed, the server keeps the present key working past its end, a week at a time.
- A program that got the key in another way than from the variables of the app has to take the new one.
- `shipelle storage list` has the new columns `KEY VALID UNTIL` and `RENEWAL`, and `keysValidUntil` and `renewal` with `--json`. The log has lines `storage.renew`, never with a key.
- `shipelle storage create`, run again for the same bucket and app, ends every old key at once. Use it when a key has leaked.

A token that only starts and stops several named apps, with `shipelle tokens create <app> [<app>...] --scope start-stop`:

- It is for a program such as a scheduler. It may run `shipelle env`, `shipelle apps`, which lists only its apps, and `shipelle status`, `shipelle stop` and `shipelle start` for them. Everything else is refused with 403.
- It needs no setting, no role and no entry in `SHIPELLE_SERVER_DEPLOYERS`. Whoever may deploy each of the named apps makes it, for at most 100 apps. It stops working for an app that this person may no longer deploy.
- `shipelle tokens list` has a new column `APPS`, and `apps` with `--json`. For someone whose entry names apps, the apps outside it are only counted, in `appsOutside`. `shipelle tokens revoke` at any of its apps ends the whole token.
- `shipelle destroy` takes the app off it, and its JSON has the new field `tokensNarrowed`.
- When nobody makes one, nothing changes.

A deploy token that reads the logs of its app, with `shipelle tokens create <app> --logs`:

- It may also run `shipelle logs` for its own app. A log can hold data of customers, so give it only to a pipeline that needs it.
- Without `--logs`, a deploy token is refused the logs, as before. So is every token that exists: it is not changed. Make a new one and revoke the old one.
- `shipelle tokens list` shows its scope as `deploy, logs`, and the JSON has the new field `logs`.

The tag and the digest of an image as fields of their own:

- `shipelle status <app> --json` and `shipelle apps --json` now give `tag` and `digest` beside `image`, which stays as it was.
- What `image` does not name is left out. An app that runs by tag has no `digest`, and a sandbox has no `tag`. Both are left out for an app that your entry does not name.
- Scripts should read the tag from `tag` and not from the end of `image`, which also holds the digest while an entry names apps.

The page Data sources in the dashboard:

- It lists the Postgres databases, the Redis, the buckets and the data sets, with the apps that are attached to each and whether it answers. The page of an app names its own. Neither page changes anything or shows a password, a key or an address.
- Everyone who may open the dashboard sees it, also with the agent key. Someone whose entry names apps sees the databases and buckets of these apps, every data set and the Redis, and of the attached apps only their own.
- For it the server now signs in to Postgres, sends the Redis a `PING`, and asks the storage account and the page of each data set, each time it collects for the dashboard. That is every 30 seconds unless `SHIPELLE_SERVER_COLLECT_EVERY` says otherwise. It needs no setting, and a kind that the environment does not have is shown as absent.

The request of `shipelle exec`:

- The CLI no longer names the default shell, `/bin/sh`, in its request. A web application firewall that refused a request with that path in it has nothing to refuse there now.
- Another shell, such as with `--shell /bin/bash`, is still in the request. What runs in the app is the same as before.

Guarded environments:

- **They are not finished. Make no environment a guarded one yet, and set neither `SHIPELLE_SERVER_ENV_BEFORE` nor `SHIPELLE_SERVER_ENV_BEFORE_KEY`.** Such an environment is to take a deploy only with a proof from the environment before it and the approval of a second person.
- Nothing can approve a deploy yet, and there is no emergency deploy. So a server with either setting deploys no app: `shipelle deploy` only makes a request or is refused, and a canary and a sandbox are refused. It only puts back a release that was healthy there.
- **Nothing changes for an environment that sets neither.** It deploys as before.
- What is there without a setting: `shipelle prove <app> <guarded environment>` gives a signed proof that the image digest of an app is healthy, valid for 24 hours. A deployer may run it, and so may every deploy token for its own app, also one that exists. An app that runs by tag gets no proof.
- `shipelle proof-key` shows an admin the public key of these proofs, and `shipelle proof-key replace` has the server make another key. The server makes the key when someone first asks for a proof or for the public key, and keeps it in the Key Vault as `shipellesetting--proof-key`. No command shows the private key. When nobody asks, there is no key.
- `shipelle requests` and `shipelle deploy --proof <file>` are only of use with a guarded environment. In any other, `shipelle requests` says that the environment is not guarded, and the proof is not used.

An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:

- **The limit is not finished. Do not use it to separate teams, and count on nothing beyond what this version does.** What the section v0.12.0 says about such an entry still holds, except for the points here.
- One way past it is closed: the schedules of an app that is made again no longer get the database rights of the old app.
- The other ways stay open: the dashboard's agent key, which now also reads the page Data sources, the global secrets, the network between the apps, a database that several apps share, an app token that someone without a limit made, and a Docker sign-in from before the limit.
- A limited `deployer` can now also get health proofs, make start-stop tokens and make deploy tokens that read logs, only for the apps that the entry names. `shipelle db delete` and `shipelle proof-key` are refused to every limited entry.
- The repository has a script, `tests/limits`, that tries the limit in a real environment and says what holds. It is not in the server or the CLI, and it makes and removes apps and databases of its own. It has run only against stand-ins so far, so it proves nothing about Azure yet. [Trying it in a real environment](design-app-limits.md#trying-it-in-a-real-environment) says how to run it and what it costs.
- When no entry names apps, nothing of this matters to you.

What to update for each change:

- Limits on container apps: the server alone. Only the CLI of v0.13.0 shows them in `shipelle env`. An older one says that no healthy revision is left when a limit refuses the rollback after a failed deploy.
- `shipelle db delete`: both.
- An app that is made again under its name: the server alone.
- The key of a bucket: the server alone. The new columns of `shipelle storage list` need both.
- A start-stop token: both, to make and to list it. An older server refuses to make one.
- A deploy token that reads logs: both, to make it. **An older server makes a token without that right and does not say so.**
- `tag` and `digest`: both.
- The page Data sources: the server alone.
- The request of `shipelle exec`: the CLI alone. It works with the server of v0.12.0 too.
- `shipelle prove`, `shipelle proof-key` and `shipelle requests`: both.
- An entry that names apps: the server alone closes the way past it.

A CLI of v0.7.0 or later works with the server of v0.13.0 for everything else. Update the server first.

What was not tried on a real Azure:

- Limits on container apps: tested only against a stand-in for Azure.
- `shipelle db delete`: tested only against a Postgres with a stand-in for the Entra sign-in. That Azure's Postgres lets the server end the connections of others and remove the roles was not tried.
- An app that is made again under its name: tested only against a Postgres with a stand-in for the Entra sign-in. That Azure lets the server list who owns a role, and remove one, comes from Azure's documents. If it refuses the list, `shipelle db attach` and a deploy of an app with schedules fail with the reason, and give no right.
- The key of a bucket: tested only against a stand-in for the storage account. No key of a real one was renewed yet.
- A start-stop token and a deploy token that reads logs: tested only against stand-ins for Azure.
- `tag` and `digest`: tested only against a stand-in for Azure.
- The page Data sources: tested only against stand-ins for Azure, Postgres, the Redis and the data service.
- The request of `shipelle exec`: tested only against a stand-in for the server, and not behind a real firewall.
- Health proofs, requests and guarded environments: tested only against stand-ins for Azure.
- The limit of an entry that names apps, and the script that tries it: tested only against stand-ins.

Try a deploy, and an attach of a database, first with an app that nobody depends on.

### Rights and resources

No role or resource to add or change. The roles that the server needs for v0.12.0 cover all of it. Three things to look at:

- Key Vault Secrets Officer, which the server has, now also covers the key of the health proofs.
- The server must be the Entra administrator of the Postgres server, as before. With that it now also removes the roles of apps that are destroyed, and the databases that an admin deletes.
- If the user that the server has in your Redis may run only some commands, allow `PING` too. Otherwise the page Data sources says that the Redis does not answer. Nothing else depends on it.

### Going back to v0.12.0

Before you go back, while the server still runs v0.13.0, have an admin do this in order:

1. Start the apps that a start-stop token stopped and that are to run, and then revoke each of these tokens with `shipelle tokens revoke <app> <id>`. `shipelle tokens list <app>` shows them with the scope `start-stop`.
2. Run `shipelle storage list`. Where `RENEWAL` says that a key waits or was not taken, start or deploy the app, and wait until it says that the app has its new key. Or run `shipelle storage create <bucket> -a <app>`, which makes a new key and ends every old one at once. It is refused for a protected app and for a sandbox. A sandbox gets a new key in neither version: with v0.12.0 it loses its bucket when the key ends, at the time under `KEY VALID UNTIL`. To keep the bucket in use, the app has to become a container app. Run `shipelle destroy <app>`, which leaves the bucket but also removes the secrets, the images and the app tokens of the app, so have them at hand. Then set the secrets, push the image and deploy it as a container app, and run `shipelle storage create <bucket> -a <app>`.
3. Run `shipelle db users list <database>` for each database. Where it lists an app that is destroyed, or that was made again and not attached since, run `shipelle db users remove <database> <app>`. Otherwise v0.12.0 gives the rights of that role to the schedules of an app of that name.
4. If `shipelle db delete` said that Postgres kept roles of a database, have an Entra administrator of the Postgres server remove them with `DROP ROLE`. v0.12.0 uses such a role again for a new database of that name.
5. If the key of the health proofs may be known to someone, run `shipelle proof-key replace`. v0.12.0 cannot do that.
6. If you have limits on container apps that must hold in the meantime, or the environment has `SHIPELLE_SERVER_ENV_BEFORE` or `SHIPELLE_SERVER_ENV_BEFORE_KEY` set, leave only people who may deploy without them:
   - When `SHIPELLE_SERVER_DEPLOYERS` is set, change each `deployer` in it to `reader`, agents too, with the same app names.
   - When it is unset, everyone who signs in may deploy. Set it, with the level `admin` for the one who goes back and `reader` for everyone else. Whoever is not in it is refused, and `SHIPELLE_SERVER_ADMINS` is not used while it is set.
   - **An `admin` can still deploy, and so can the deploy tokens that an admin made.** Leave that level only to people you trust to keep to the limits, and revoke those tokens. The tokens of everyone else stop working by themselves.

Start-stop tokens:

- Before you go back to v0.12.0, revoke each start-stop token, as in step 1. v0.12.0 refuses to run anything with one, so a scheduler can then start nothing.
- v0.12.0 knows only the first app of such a token. It lists and revokes the token there alone, and `shipelle destroy` of another of its apps does not take that app off. After an update again, the token would then work for an app that was made again under that name.

Deploy tokens that read logs:

- v0.12.0 refuses them the logs, and they go on deploying their app. Nobody gets more access by it, so there is nothing to do first.
- `shipelle tokens list` there does not show which ones they are. After an update again they read the logs again, so revoke the ones that must not.

Limits on container apps:

- v0.12.0 ignores the four settings and starts with them set. **Nothing is limited there**: everyone who may deploy can make more and larger apps. Step 6 leaves that only to an `admin`. No setting of v0.12.0 holds an `admin` to the limits.
- The apps that are there stay as they are. After an update again the limits hold again, and an app that went above one keeps running.

Keys of buckets:

- A key that v0.13.0 made works with v0.12.0, until its own end. An old key that was already given its end ends then, also with v0.12.0.
- v0.12.0 renews no key. A key that v0.13.0 kept working past its end, a week at a time, can end within a week, because nobody moves its end on any more. That can be the key of an app that is stopped, protected, a sandbox, being deployed or with its traffic on an earlier revision, and of one whose renewal failed. Any other key ends a year after it was made. `KEY VALID UNTIL` in step 2 shows the end of each, so note it: v0.12.0 does not show it. To give an app a new key, run `shipelle storage create <bucket> -a <app>`, which is refused for a protected app and a sandbox, as in step 2.
- When you go back in the middle of a renewal, two keys work until the end of each. `shipelle storage create` ends both and makes one new key.

The key of the health proofs:

- It stays in the Key Vault as `shipellesetting--proof-key`. v0.12.0 does not use it, and its commands for secrets refuse the name, so nobody gets to it through shipelle. There is nothing to do first, unless it may be known to someone: see step 5.
- Proofs that were given stay valid until their 24 hours are over. v0.12.0 makes none and checks none. After an update again the server signs with the same key.

Guarded environments:

- v0.12.0 ignores `SHIPELLE_SERVER_ENV_BEFORE` and `SHIPELLE_SERVER_ENV_BEFORE_KEY`, and starts with them set. **An environment that was guarded then takes every deploy at once, without a proof or a request.** If you set one although it is not finished, do step 6 first. Then only an `admin` can deploy there.
- Open requests stay in the Key Vault, and v0.12.0 does nothing with them.

Databases:

- A database that was deleted does not come back, and v0.12.0 has no command that deletes one.
- An app that was attached with v0.13.0 keeps its role and its rights.
- `shipelle destroy` leaves the Postgres role of an app again, and the schedules of an app that is made again get its rights. [A database and an app that is made again](install.md#a-database-and-an-app-that-is-made-again) says what to do by hand with v0.12.0, whose own install.md says it too.

The rest:

- `tag` and `digest` are gone from the JSON, also with a CLI of v0.13.0. Change scripts that read them first.
- The dashboard has no page Data sources.
- A limited entry keeps its limit, and everything that the section v0.12.0 says about it holds.
- `shipelle exec` of a CLI of v0.13.0 works with the server of v0.12.0. Its new commands say that the server is too old or are refused.

Nothing else changes, and no app, sandbox, secret or other data is lost by going back.

## v0.12.0

A deploy no longer leaves out a stored secret without saying so, and an entry of `SHIPELLE_SERVER_DEPLOYERS` that names apps can do much more. The limit of such an entry is still not finished. **Do not use it to separate teams.** The tags in the dashboard also look different.

**Read this before you update if an entry names apps.** The entry gets its new rights as soon as the server runs v0.12.0, without a change of the list. A `deployer:web` that could only read in v0.11.0 can then deploy and destroy `web`, read its secrets and use the databases and services that it is attached to, and the app tokens that this person or agent made for `web` work again. When you do not want that, change the level of the entry to `reader` first, such as `bob@example.com=reader:web`.

Before you go back to v0.11.0, see Going back to v0.11.0 below, when an entry names apps or `SHIPELLE_SERVER_SHARED_IMAGES` is set.

### Settings

- New: `SHIPELLE_SERVER_SHARED_IMAGES`, optional. Comma-separated repositories of the registry that an entry that names apps, and every app token, may read besides their own, such as `apps/base,tools/build`. It takes at most 100 whole names, without the registry, a tag or a pattern. The server does not start, and ends with code 2, with a name that it cannot read. When it is unset, they read only the images of their own apps.
- Changed: `SHIPELLE_SERVER_DEPLOYERS`. It is written as before, but an entry that names apps can do more: see below.
- Removed: no setting.

A stored secret that is missing or cannot be read, in a deploy:

- v0.11.0 and earlier asked the Key Vault for the list of secrets and gave the app what was in it. A secret that the list did not have yet, such as one that was set a moment ago, was left out, also when `deploy/app.toml` declares it. So was one that it does not declare, that was in the list and that the Key Vault then said was not there. The deploy succeeded and nothing said so. A deploy that failed because the Key Vault refused to give a secret, such as a disabled one, did not name it.
- Now a secret that `deploy/app.toml` declares is read by its name, also when the Key Vault does not list it yet. When it is not set, the deploy is refused with its name, as before.
- A secret that the Key Vault lists but does not give is read again for up to 20 seconds. After that the deploy is refused with its name, and `shipelle deploy` ends with exit code 1.
- A secret that was removed is left out, also while the Key Vault still lists it. That does not stop the deploy. The server logs it as `secrets.removed`.
- For a container app, the server also reads by name each secret that the app has now. The release that serves goes on when the deploy is refused. The same holds for `shipelle deploy --canary`, `shipelle releases rollback`, `shipelle secrets deploy`, `shipelle secrets sync`, and the commands for buckets and Redis that give an app its secrets.
- For a sandbox, the server reads by name only what `deploy/app.toml` declares. The secrets are read again while the disk image is built, so a deploy can also be refused later. What it began is then removed, and the sandbox that ran before stays.
- `shipelle deploy` now names the secrets that the app was given, its own and the global ones, and never a value: `<app> has the secrets: ...`, or `secrets` with `--json`. Before, the server answered with the declared ones only, whether the app got them or not. When the server was restarted during the deploy of a sandbox, no names are shown.
- One case is left: a secret that `deploy/app.toml` does not declare, that the Key Vault does not list yet and that a container app does not have now is still left out without an error. Declare each secret that an app cannot do without, and look at the names that the deploy shows.
- `shipelle secrets set` and `shipelle secrets import`, also with `--stage` or `--global`, now wait up to 60 seconds for each secret until the Key Vault lists it. When it does not, the command says that the secret is stored but that a deploy could still leave it out, makes no new revision and exits with code 1. An import stops at that secret, and the ones after it are not stored. The server's own secrets are not waited for.

When a deploy is refused for a secret:

- `declares secrets not set in env <env>`: run `shipelle secrets set <app> <name>`, or take the name out of `deploy/app.toml`. Then deploy again.
- `secret <name> of <app> is stored in env <env>, but the Key Vault does not give it`: deploy again. When it stays so, the secret is probably disabled in the Key Vault, or was purged a moment ago. Set it again with `shipelle secrets set`, or remove it with `shipelle secrets unset`, and deploy again. When the message names `global` in place of the app, do it with `--global`: such a secret stops the deploys of all apps.
- `is stored, but the Key Vault did not list it`, from `shipelle secrets set`: run the same command again before you deploy.

An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:

- **The limit is not finished. Do not use it to separate teams, and count on nothing beyond what is written here.** Some ways past it stay open: see What the limit does not reach below. None of it has been tried on a real Azure.
- Default: no entry names apps. An install without such an entry deploys container apps as before, by tag.

What such a person or agent can do now and could not in v0.11.0, only for the apps that the entry names:

- With the level `reader` or `deployer`: read the runs of schedules, the releases, the names of the secrets and which are operator only, the volumes, the buckets and the list of app tokens. They also see the names of the global secrets, with a short digest of each value.
- Also with both levels: see the databases that a named app is attached to with `shipelle db attach`, with their backups and users (`shipelle db list`, `shipelle db backup list`, `shipelle db users list`), and the whole register of services and data sets (`shipelle services`, `shipelle data`), also those of other teams. The users of such a database can be apps that the entry does not name.
- All that follows needs the level `deployer`. A `reader` changes nothing and reads no secret value.
- Create, scale, restart, stop, start and destroy the app, and remove its old images with `shipelle images prune`.
- Read, set and remove its secrets, mark them operator only, and change its domains, volumes, buckets and Redis.
- Deploy it as a container app or a sandbox, also with `--canary` and also one that does not exist yet, and put an earlier release back with `shipelle releases rollback`.
- Run commands in it with `shipelle exec`.
- Open `shipelle db connect` to a database that it is attached to. This is for a person, not an agent, and only for one who has a role of their own there. Someone whose entry names no apps gives that role with `shipelle db users add`.
- Attach it to a service or a data set, when the entry names both the app and the service. For a data set, the service is the data service.
- Detach it from a database, a service or a data set that it is attached to, also when the entry does not name the service.
- Run `shipelle proxy` as the app, to a service that the entry names too or that the app is attached to.
- Sign Docker in with `shipelle auth docker`. The sign-in pushes and pulls the images of the named apps, or of one with `--app`, pulls the shared images, and reaches nothing else.
- Make, list and revoke its app tokens, also those that someone else made. A token has the limit of the one who made it, also a limit that you add or narrow later. In v0.11.0 every token of such a person was refused.
- In the dashboard: scale, restart, stop, start and delete the named apps, and mark their secrets operator only.

What is still refused, also for the named apps:

- `shipelle db create` and `shipelle db attach`, and to add, change or remove a user of a database.
- Every database that no named app is attached to with `shipelle db attach`. A role that `shipelle db users add` gave to a named app does not count as attached.
- To attach a named app to a service or a data set of a service that the entry does not name. Someone whose entry names no apps does that once, and the app keeps it.
- `shipelle proxy` as an app that the entry does not name, or to a service that is neither named nor attached to the app.
- A redirect of a service. The server does not follow it for such a person or agent, so a service that answers with one cannot be described or attached by them, and `shipelle proxy` passes on the status without the address.
- The values of the global secrets and every change of them, `shipelle test`, `shipelle domains sync` and `shipelle release`.
- Every app that the entry does not name, with its buckets, domains and databases. Of such an app they see only its row in the list, as in v0.11.0.
- A deploy, or a release that is put back, with an image that is neither of `apps/<app>` of that app nor a shared one, or with an identity in `identities` that the app does not have yet. Someone whose entry names no apps deploys it with that identity once, and the app keeps it. The same holds for an app token that a limited person made.
- `shipelle exec` in a container app, and its part of `shipelle auth docker`, while the code of the app or of one of its schedules can still use the identity that Azure pulls images with. The answer says what to do: someone whose entry names no apps deploys the app, or you restart the server. An app that shipelle did not make stays refused.
- `shipelle images prune` in a shared repository.
- The refusal is a 403 that names the limit, and the log has a line `denied`. For a database or a service it is the same when there is none of that name.

When such a person destroys an app and something else runs an image of its repository, or the repository is shared, the repository stays and the answer says so. Someone whose entry names no apps removes it with `shipelle destroy` for the same name. When the server cannot read which images are in use, the destroy is refused and nothing is removed.

What changes for every container app while any entry names apps, whoever deploys it:

- The app runs its image by digest. An image that is pushed again under the same tag does not reach it before the next deploy. A deploy is refused when the registry does not give the digest.
- The code of the app and of its schedules can no longer use the identity that Azure pulls images with. An app whose code uses it on purpose stops working: give it an identity of its own with `identities`. The other identities of the app stay as they are.
- At its start the server also sets this for the named apps that already run and that shipelle made, and for their schedules. Look in its log for `pull identity kept from the code`, and for errors `pull identity`. An app keeps this after the last such entry is gone.

What the limit does not reach:

- The dashboard's agent key is on no list. Whoever holds it reads the page, the load and the logs of every app.
- Each app gets every global secret. Whoever may deploy an app or run commands in it can read their values there.
- The apps reach each other over the network of the environment, and an app keeps the databases, services and identities that it was given.
- A database is shared by all its users. Whoever deploys an app that is attached to one, or runs commands in it, reaches the data there with the role of the app, also what other apps wrote.
- An app that is destroyed leaves its Postgres role and the rights of it. When an app is made again under the same name, it cannot sign in with the old role, but its schedules get the old rights. Someone who is limited to that name can so reach the old data. Before you give the name of an app that had a database to someone else, take these rights away with `shipelle db users remove <database> <app>`. [A database and an app that is made again](install.md#a-database-and-an-app-that-is-made-again) in install.md tells all steps, also for when the new app is to have a database.
- An app token that someone whose entry names no apps made has no limit, whoever holds it. Do not give one to a person or agent whose entry names apps.
- A Docker sign-in from before the limit, or from before it was narrowed, works with its old rights for up to an hour. [install.md](install.md#the-registry-sign-in-and-a-limit) says how to end it at once.

The tags in the dashboard:

- The type of an app, container or sandbox, has a colour of its own, and tags have no border any more, except the ones that you filter by. Only the look is new.

What to update for each change:

- A stored secret that is missing or cannot be read: the server alone. Only the names that a deploy shows need the CLI. The CLI also gives a long `shipelle secrets import` more time; an older one stops after 5 minutes in all.
- An entry that names apps: the server alone. Only the CLI of v0.12.0 shows the shared images and the apps that `shipelle auth docker` left out, and that a destroy kept the repository.
- The tags in the dashboard: the server alone.

A CLI of v0.7.0 or later works with the server of v0.12.0 for everything else. Update the server first.

What was not tried on a real Azure:

- A stored secret that is missing or cannot be read: tested only against a stand-in for the Key Vault, for a container app and for a sandbox. How long a real Key Vault takes to list a secret was not measured.
- An entry that names apps, with its deploys, `shipelle exec` and app tokens: tested only against a stand-in for Azure, by command and in the dashboard.
- The databases, services, data sets and `shipelle proxy` of such an entry: tested only against stand-ins for Azure, for Postgres and its Entra sign-in, and for the services.
- An app that is made again under its name: that it cannot sign in with the old Postgres role was tested against a Postgres with a stand-in for the Entra sign-in. That Azure compares the id of the identity comes from Azure's documents.
- The registry sign-in of such an entry, and `SHIPELLE_SERVER_SHARED_IMAGES`: tested only against a stand-in for the registry, and not with a real `docker push`.
- The identity that is kept from the code: tested only against a stand-in for Azure. That Azure then really refuses it to the code comes from Azure's documents, and so does that the change restarts no app. Whether a replica that already runs loses it at once is not known.
- The newer version of Azure's interface for Container Apps, which every install now uses: tested only against a stand-in for Azure.
- The tags in the dashboard need nothing of Azure.

Try a deploy first with an app that nobody depends on.

### Rights and resources

No role or resource to add or change. The roles that the server needs for v0.11.0 cover all of it. Two things to look at:

- The server now changes Container Apps and their jobs with the version `2025-01-01` of Azure's interface `Microsoft.App`. It still reads the list and the status of apps with `2024-03-01`. When a policy or a proxy of yours allows only some versions, allow both before you update.
- While an entry names apps, `shipelle auth docker` makes more scope maps in the registry, one for each different set of apps. A registry of the tier Basic holds 100 scope maps and 100 tokens. [install.md](install.md#the-registry-sign-in-and-a-limit) says how many the server uses.

### Going back to v0.11.0

An entry that names apps:

- v0.11.0 starts with it and keeps the limit. The person or agent can then only read the list and the status and logs of the named apps, and the app tokens that they made are refused. Everything about databases, services, data sets and `shipelle proxy` is refused to them again, also only to read it. So keep the entry on the list, with its app names.
- Do not take off only the app names: `bob@example.com=deployer` reaches every app, and the app tokens that this person made work for their apps without a limit.
- Do not unset `SHIPELLE_SERVER_DEPLOYERS`: everyone who signs in may then do nearly everything.
- What they made stays: apps, secrets, domains, buckets and volumes. An app that they attached to a service or a data set stays attached and goes on reading it, and one that they detached stays detached. To take an attachment away, someone whose entry names no apps runs `shipelle detach` or `shipelle data detach`, on either version.
- The code that they deployed stays too, and goes on running.

Before you go back, while the server still runs v0.12.0, do this in order when an entry names apps or `SHIPELLE_SERVER_SHARED_IMAGES` is set:

1. Change each `deployer` that names apps to `reader`, with the same app names, and unset `SHIPELLE_SERVER_SHARED_IMAGES`. Wait until the server runs with both. Nobody with such an entry can then deploy or sign Docker in.
2. Delete the registry's tokens whose names begin with `shipellepush-`, as [install.md](install.md#the-registry-sign-in-and-a-limit) says. A Docker sign-in otherwise works for up to an hour more, and v0.11.0 runs images by tag again, so a push could reach an app. Everyone then runs `shipelle auth docker` again.
3. If `SHIPELLE_SERVER_SHARED_IMAGES` was set, delete the registry's scope maps with names `shipelle-app-<app>-push`. v0.11.0 uses one that is there without looking at its rights, so app tokens would go on reading the shared images. The server makes a missing one again, for the app's own images only.
4. Have someone whose entry names no apps deploy an image that they trust to each app that a limited person deployed. The next point says why.

The identity that Azure pulls images with, which can read every image in the registry:

- v0.11.0 does not know that it is kept from the code. An app that v0.11.0 creates, and a schedule that it sets up, get no such protection.
- For an app that has the protection, it is not known whether it stays when v0.11.0 changes the app, such as with a deploy, a scale or a changed secret. By Azure's documents a change leaves what it does not name, but v0.11.0 makes it with the older version of Azure's interface.
- So take the code of every app as able to read every image again. That is why no code that you do not trust should be left in an app.

A stored secret:

- v0.11.0 leaves out a secret again without saying so, when the Key Vault does not list it yet or does not find it. `shipelle secrets set` there does not wait for the list.
- Wait a few minutes between setting a secret and a deploy there, and then look at the app, such as with `shipelle status <app>` and `shipelle logs <app>`.
- A CLI of v0.12.0 still prints `<app> has the secrets: ...` with a server of v0.11.0, but the names are then only the ones that `deploy/app.toml` declares. They do not prove that the app got them.

The rest:

- v0.11.0 ignores `SHIPELLE_SERVER_SHARED_IMAGES`, and starts with it set.
- The schedules of an app that is made again under its name get the old rights on databases there too. The steps in install.md, under A database and an app that is made again, work the same with v0.11.0, whose own install.md does not have them.
- An app that runs by digest keeps running. The next deploy there runs its image by tag.
- Scope maps with names that begin with `shipelle-limit-` stay in the registry. v0.11.0 neither uses nor removes them, and they count towards what the tier holds. The server of v0.12.0 removes the ones it does not need after an update again.
- A repository that a destroy kept stays. `shipelle destroy` for the same name removes it there too, also while something else runs an image of it.
- The tags in the dashboard look as before.
- After an update to v0.12.0 again, change the entries back to `deployer`, set `SHIPELLE_SERVER_SHARED_IMAGES` again, and look in the server's log for `pull identity`.

Nothing else changes, and no app, sandbox, secret or other data is lost by going back.

## v0.11.0

There are three new features: an earlier release of an app is put back, a deploy gives a new release part of the traffic first, and an entry of `SHIPELLE_SERVER_DEPLOYERS` can name apps. The last one is not finished. **Do not use it to separate teams.** An install that uses none of them has nothing to set, assign or change.

Before you go back to v0.10.0, take each entry that names apps off the list: see Going back to v0.10.0 below.

### Settings

- New: no setting.
- Changed: `SHIPELLE_SERVER_DEPLOYERS`. An entry can now name apps after its level, such as `bob@example.com=deployer:web+orders-api`. An entry that names none means what it meant before.
- Removed: no setting.

An earlier release that is put back, with `shipelle releases rollback <version> -a <app>`:

- It runs the image, by its digest, and the `deploy/app.toml` of that release as a new release, at the top of `shipelle releases -a <app>`. The version is the one in that list, such as `v3`. `--timeout` is how long the release may take to become healthy, 10 minutes by default. It needs no setting.
- It needs the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set. Where it is unset, everyone who signs in may run it, but no agent. An app's deploy token and its secrets token are refused, and so is an entry that names apps.
- The release that serves goes on until the other is healthy. When that does not happen in time, or a newer deploy takes its place meanwhile, the other gets no traffic and the exit code is 1. A sandbox is replaced as `shipelle deploy` replaces it.
- The app gets its present secrets, not those of that time. When the old file declares a secret that is no longer set, the command is refused and nothing is changed. Data in a database, a bucket or a volume stays as it is. The schedules of the old file come with the traffic. When one cannot be set up, the release serves all the same, and the exit code is 1.
- It works for a container app and for a sandbox. It is refused for the server's own app, for an app with the tag `Protected=true`, for one that Terraform manages and for one that shipelle did not make. A release from when the app was of the other type is refused too.
- Only a release that v0.11.0 deployed can be put back. For one that v0.10.0 deployed, the answer is `the server does not keep the configuration of release v<n> of <app>, so it cannot put it back`. The same holds for a file of more than about 18 KB when compressed, and for old releases whose file no longer fits beside the newer ones.
- The image must still be in the registry. `shipelle images prune` does not keep an image because a release in the list has it.
- An app that does not use it notices nothing. The server does keep the `deploy/app.toml` of each deploy, with its `vars`, in the Key Vault as `shipellesetting--release-configs-<app>`. That cannot be turned off. When it fails, the deploy goes on, and the log line `app.releases` has the reason. `shipelle destroy` removes it.

Part of the traffic first, with `shipelle deploy --canary <percent>`:

- An example is `shipelle deploy --tag <image tag> --canary 10 --canary-for 15m`. `--canary` is a whole number from 1 to 99. The new release starts without traffic, gets that percentage once it is healthy, and the earlier release keeps the rest. `--canary-for` is how long it must then stay healthy before it gets all traffic, 5 minutes by default. It needs no setting.
- It needs the same level as `shipelle deploy`: `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set. Where it is unset, everyone who signs in may run it, but no agent. An app's deploy token may run it for its own app. A secrets token is refused, and so is an entry that names apps.
- When the new release becomes unhealthy, or a secret or a scale changes the app meanwhile, the earlier release gets all traffic again and the exit code is 1. Only health counts, not the errors that the release answers with. A newer `shipelle deploy` keeps the traffic that it has, and the command names it.
- The access, tags and schedules of the app change when the new release gets all traffic. When a schedule cannot be set up, the release serves all the same, and the exit code is 1.
- The command watches the time, not the server. When it is stopped, the traffic stays shared until the next `shipelle deploy` without `--canary`.
- It is only for a container app. A sandbox is refused, because it has no traffic to share. The server's own app, an app with the tag `Protected=true`, one that Terraform manages and one that shipelle did not make are refused, as for every deploy. A deploy that changes `port` is refused with `--canary`, and so is `--no-wait`.
- When no earlier release serves, such as for a new app, the new one gets all traffic at once, and the command says so.
- Default: no share. An app that is deployed without `--canary` notices nothing.

One thing changes for every container app: when a deploy does not become healthy and a newer change of the app was made meanwhile, `shipelle deploy` now leaves the traffic as it is and names the newer one. Before, it gave all traffic to an older release. The exit code is 1 in both cases. A CLI of v0.10.0 still says `rolled back` then.

An entry that names apps, in `SHIPELLE_SERVER_DEPLOYERS`:

- **It is not finished. Do not use it to separate teams, and count on nothing beyond what is written here.**
- An entry with the level `reader` or `deployer` can name apps, for a person or an agent. Write them after the level, behind a colon and joined with `+`: `bob@example.com=deployer:web+orders-api`, or `agent:deploy-bot=deployer:web` for an agent. A name is one whole app name, without patterns, and an entry has at most 100. The app need not exist yet.
- Default: no entry names apps. An install without such an entry behaves as before, also when `SHIPELLE_SERVER_DEPLOYERS` is unset.
- The list counts from the next start of the server, which Azure does when the setting changes. An open `shipelle exec` or `shipelle db connect` goes on until Azure stops the old revision of the server.
- The server does not start, and ends with code 2, when an `admin` is limited, when an entry names more than 100 apps, or when a name is empty, given twice, not an app name or that of the server's own app. Azure then keeps the old revision with the old list, so look at the server's log after a change.

What such a person or agent can do in this version, whatever the level:

- Run `shipelle env`, which shows the limit, `shipelle check login` and `shipelle settings`. `shipelle login`, `logout`, `update`, `help` and `version` work as for everyone.
- See every app and sandbox in `shipelle apps`. Of a container app that the entry does not name, the list has only the name, the type, the state and health, the number of replicas, whether it is protected, and the tags. Of such a sandbox, it has only the name, the type, the size, the state, when it was made, and the labels. A sandbox that shipelle did not deploy has its id and group in place of a name, and with `--json` its region. The table leaves out some of this, such as the tags of an app and the size of a sandbox that has a name. `--json` has all of it.
- Read the status and the logs of the named apps, with `shipelle status` and `shipelle logs`.
- In the dashboard, a person sees every app and sandbox in the list too, and no more than that of those that the entry does not name. They also see the page, load and logs of the named apps with the names of their secrets, the settings with the names of the global secrets, and the install page. A `deployer` can also change their own setting for agents, and nothing else.

Everything else is still refused, also for the named apps:

- Every change, such as `shipelle deploy`, `scale`, `restart`, `stop` and `destroy`, by command and in the dashboard. A limited `deployer` cannot deploy.
- `shipelle exec`, `shipelle runs`, `shipelle releases`, `shipelle tokens`, `shipelle test`, and secrets, databases, buckets, volumes, data sets, services and the registry sign-in by command, also only to read them.
- The app tokens that the person or agent made, also those from before the limit. A pipeline that uses one stops.
- The refusal is a 403 that names the limit, and the log has a line `denied`.

What the limit does not reach:

- The dashboard's agent key is on no list. Whoever holds it reads the page, the load and the logs of every app. Do not give it to someone whose entry names apps.
- What was given before stays, such as a user in a database that `shipelle db users add` made.
- The apps themselves: they reach each other in the environment as before, and each gets every global secret.

The note on landlock in a sandbox:

- `shipelle help deploy` now says that landlock, with which a program limits what its child processes can reach, was not there in a sandbox. Azure gives the kernel, and shipelle cannot change it. Take processes that run as the same user in one sandbox as able to read each other's environment, with the secrets in it.
- Only the text is new. No sandbox behaves differently.

What to update for each change:

- `shipelle releases rollback` and `shipelle deploy --canary`: the server and the CLI. An older CLI does not have them. The server keeps the `deploy/app.toml` also when an older CLI deploys.
- An entry that names apps: the server alone. Only the line `limited to` of `shipelle env` needs the CLI.
- The traffic that a failed deploy leaves as it is for a newer change: the server alone. The message that names the newer change needs the CLI.
- The note on landlock: the CLI alone.

A CLI of v0.7.0 or later works with the server of v0.11.0 for everything else. Update the server first.

What was not tried on a real Azure:

- `shipelle releases rollback`: tested only against a stand-in for Azure, for a container app and for a sandbox.
- `shipelle deploy --canary`: tested only against a stand-in for Azure. How exactly Azure keeps to the percentage was not measured.
- An entry that names apps: tested only against a stand-in for Azure, by command and in the dashboard.
- The traffic that a failed deploy leaves as it is for a newer change: tested only against a stand-in for Azure.
- The note on landlock is the exception. It comes from one try in a real sandbox, in `australiaeast` on 2026-12-30. Other regions were not tried.

Try each new feature first with an app that nobody depends on.

### Rights and resources

Nothing to add or change. The roles that the server needs for v0.10.0 cover all of it: the traffic and the releases of an app are changed with the rights that `shipelle deploy` already needs, the kept files are in the same Key Vault, and a limit is checked in the server and not in Azure.

### Going back to v0.10.0

An entry that names apps:

- v0.10.0 does not start with one. It ends with code 2 and `"deployer:web" is not a level for bob@example.com: use reader, deployer or admin`. Azure then keeps the server of v0.11.0, so nobody gets more access by it, but you have not gone back.
- Before you go back, take the whole entry off the list, while the server still runs v0.11.0. The person or agent is then refused everything, and so are the app tokens that they made.
- Do not take off only the app names: `bob@example.com=deployer` reaches every app, and the app tokens that this person made work again.
- Do not unset `SHIPELLE_SERVER_DEPLOYERS` when such entries were the only ones: everyone who signs in may then do nearly everything. Leave at least one entry without app names, such as that of an admin.
- Put the entry back after an update to v0.11.0 again, and not before.

An app whose traffic is shared between two releases:

- It keeps running, and the traffic stays shared as it is. v0.10.0 neither ends the share nor gives the new release all traffic, and has no `--canary`.
- A `shipelle deploy --canary` that is still under way when v0.10.0 takes over ends with exit code 1. v0.10.0 then gives all traffic to the newest healthy release from before the new one, which need not be the one that had the rest.
- The next `shipelle deploy` there gives its release all traffic, which ends the share. When that release does not become healthy, v0.10.0 gives all traffic to the newest healthy release before it. That can be the one that had only a part.
- A changed secret or scale there makes a revision that gets no traffic, so the change does not count before the next deploy.
- `shipelle status` there shows the share of each. `shipelle releases` there shows only one of the two as the one that serves.
- To leave nothing shared, wait until each `shipelle deploy --canary` has ended, or run `shipelle deploy` without `--canary`, before you go back.

An app with an earlier release that was put back:

- It keeps running, and stays in the list of releases. `shipelle releases rollback` does not work there. Deploy the image of the earlier release again instead.
- One that is still under way when v0.10.0 takes over is not put back, and the command ends with exit code 1.

The rest:

- v0.10.0 does not keep the `deploy/app.toml` of a deploy. After an update to v0.11.0 again, the releases that v0.10.0 deployed are in the list and cannot be put back.
- `shipelle destroy` there leaves `shipellesetting--release-configs-<app>` in the Key Vault, with the `vars` of the app and no secret of it. After an update to v0.11.0 again, `shipelle destroy <app> --confirm <app>` removes it, also when the app is gone and the command says that it is not found.
- When a deploy does not become healthy there, an older release gets all traffic, also when a newer change was made meanwhile.
- A CLI of v0.11.0 keeps working. For `shipelle deploy --canary` and `shipelle releases rollback` it says that they need a newer server.

Nothing else changes, and no app, sandbox, secret or other data is lost by going back.

## v0.10.0

This version closes a fault. Update if anyone deploys sandboxes. With v0.8.1 and v0.9.0, whoever may deploy a sandbox could name the build of another app that is under way, and so run or remove it. Updating the server closes it, and the CLI has no part in it.

- An app's deploy token was enough for it, also one that is only for another app. The caller had to know the name of the build, which is its revision, such as `<app>--<suffix>`.
- The build of the other app then ran as a sandbox of the app that the caller deployed, with the secrets of that app and not those of the other one. When that deploy failed, the server removed the build.
- A build could be named from its start until 30 minutes after Azure had made it. An install without sandboxes is not concerned.
- v0.8.0 and older do not have the fault: they look for the build only among the disk images of the app itself.
- To see whether a deploy used it and ended, look in the server's log for a line `app.deploy` whose `revision` does not begin with its `app` and `--`.
- Now such a deploy is refused with `revision must begin with <app>--`, before the server looks for the build. The answer does not say whether the build exists.

There are also six new features: scaling by requests, commands on a schedule, Redis, the load of an app on its page, the releases of an app, and the restore times of a database. An install that uses none of them has nothing to set or assign, except for the load, which may need a resource provider: see Rights and resources below.

### Settings

- New: `SHIPELLE_SERVER_REDIS_URL`, optional. The address of a Redis that you run, such as `rediss://<host>:6380`, without a password. When it is unset, `shipelle redis` is refused and names this setting. The server does not start with an address that it cannot read or that has a password in it.
- New: `SHIPELLE_SERVER_REDIS_PASSWORD_NAME`, optional. The name of the server's own secret that holds the password of that Redis. When it is unset, the name is `redis-password`.
- Changed: no setting. Each new feature is described below.
- Removed: no setting.

Scaling by requests, with `concurrency` in `[scale]` of `deploy/app.toml`:

- It is the number of requests that one replica takes at once before Azure adds another, up to `max`. It is a whole number of at least 1, and no request is refused for it. It needs no setting of the server.
- `shipelle deploy` writes it to the scale rule `shipelle-requests` of the app and leaves other rules as they are. `shipelle config` and `shipelle status` show it as `requests`.
- Default: none. An app without it notices nothing: shipelle writes no rule for it, and Azure's own limit holds.

Commands on a schedule, with `[[schedules]]` in `deploy/app.toml`:

- Each has a `name`, a `schedule` in the five fields of cron, in UTC, and a `command`. All three are required, and an app has at most 10. It needs no setting of the server, but the new role Scheduled jobs: see Rights and resources below.
- `shipelle deploy` makes an Azure job for each, which runs the command in the app's image. Shipelle gives the job the access that the app has through shipelle. A run is ended after 1 hour and is not tried again. These two cannot be set.
- `shipelle runs <app>` shows the last runs with their result and output: 10 by default, and up to 50 with `--limit`.
- A schedule that is taken out of the file goes with the next deploy, and all of them go with `shipelle destroy`. `shipelle stop` does not stop them.
- Default: none. An app without it notices nothing, and no job is made or changed for it. The server does read the list of jobs whenever it deploys, changes or destroys an app. The role Reader, which it already has, covers that. Without that role every deploy now fails with `no access to`, and the path in the error ends in `/jobs`.

Redis, with `shipelle redis attach -a <app>` and `shipelle redis detach -a <app>`:

- Attach gives the app the secrets `REDIS_URL` and `REDIS_KEY_PREFIX`, with a user of its own in the Redis, `shipelle-app-<app>`. That user reaches only the keys and channels that start with `<app>:`. Shipelle does not make the Redis: [install.md](install.md#redis) says what it must have, and that Azure Managed Redis does not fit.
- Set `SHIPELLE_SERVER_REDIS_URL`, and right after that let an admin store the password with `shipelle secrets set <server-app> redis-password --stage < <file>`. No restart is needed for the password.
- Both commands need the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set. An app's deploy token is refused.
- Default: no app is attached. An app that is not attached notices nothing, and a `REDIS_URL` that it set by itself stays. While the setting is set, `shipelle destroy` of every app asks the Redis to remove the app's user. When the Redis does not answer or its password is missing, the app is destroyed, but the command fails and says `its Redis credential may still work`. Run it again later.

The load of an app, on its page in the dashboard:

- It shows the requests, errors, response time, CPU, memory and replicas of the last hour, as Azure measures them, to everyone who may read. It has no command, no key and no setting of its own.
- When Azure does not give the numbers within 5 seconds, the page says `The metrics are missing` and shows the rest as before. The log line `app.load` has the reason.
- It is on the page of each container app, and on no page of a sandbox. The app itself notices nothing: the server asks Azure Monitor and not the app.

The releases of an app, with `shipelle releases -a <app>`:

- It lists each deploy, newest first: version, image, digest, time, who deployed it, state, and which one serves. It needs no setting.
- The list begins with the first deploy by v0.10.0, and what an app ran before is not in it. The server keeps about the last hundred of each app in the Key Vault, as `shipellesetting--releases-<app>`. `shipelle destroy` removes the list.
- It is recorded for every app and cannot be turned off. The app notices nothing. When the server cannot record a release, the deploy goes on, and the log line `app.releases` has the reason. A deploy of a container app now asks the registry for the digest, and waits at most 15 seconds for it.

The restore times of a database, with `shipelle db backup list <db>`:

- It shows the earliest and the latest time that the database can be restored to, and the backups that Azure has made between them. It needs no setting.
- It only reads. Shipelle has no command that restores: you restore the server in Azure, as a new one that costs money.
- An app or a database for which nobody runs it notices nothing.

What to update for each change:

- The fault in the deploy of a sandbox: the server alone.
- The load of an app: the server alone.
- `concurrency`: the server and the CLI. An older CLI refuses a file that has it, with `additional properties 'concurrency' not allowed`.
- `[[schedules]]` and `shipelle runs`: the server and the CLI. An older CLI refuses a file that has it, with `additional properties 'schedules' not allowed`.
- `shipelle redis`, `shipelle releases` and `shipelle db backup list`: the server and the CLI. An older CLI does not have the commands. The server records releases also when an older CLI deploys.
- `shipelle destroy`, which now also removes the schedules, the Redis user and the list of releases: the server alone.

A CLI of v0.7.0 or later works with the server of v0.10.0 for everything else. Update the server first.

All of this has been tested only against a stand-in for Azure, and not yet on the real one. There is one exception: the users that `shipelle redis` makes were also tested on a real Redis 7, Redis 8 and Valkey 8, which ran beside the test without TLS and not in Azure. Try each new feature first with an app that nobody depends on.

### Rights and resources

Only for those who use `[[schedules]]`, Redis or the load; otherwise there is nothing to add or change.

- New: the custom role Scheduled jobs, with four actions and no data actions. Assign it to the server's identity on the resource group:
  - `Microsoft.App/jobs/read`
  - `Microsoft.App/jobs/write`
  - `Microsoft.App/jobs/delete`
  - `Microsoft.App/jobs/executions/read`
- The role is needed only for `[[schedules]]`: to make, change and remove the jobs. Its scope is the resource group because the jobs do not exist before the first deploy.
- Where the role is missing, the deploy of an app with `[[schedules]]` fails after the app itself was deployed. The refusal says `app <app> is deployed as revision <revision>, but its schedules are not in line with deploy/app.toml`, then `schedule <name> is not set up: no access to` with the path of the job, and `run shipelle deploy again once fixed`. Assign the role and deploy again. A changed secret, an attach or a rollback of such an app says `app <app> is changed, but its schedules are not`.
- For the load of an app, the resource provider `Microsoft.Insights` must be registered on the subscription. It is new in the list of [install.md](install.md#2-azure-resources). Its right is in the role Reader on the resource group, which the server already has. Where one of the two is missing, the page of the app says `The metrics are missing: Azure did not give them.` Nothing else fails.
- For Redis there is no right in Azure. The user whose password you give the server must be allowed `ACL SETUSER`, `ACL DELUSER` and `ACL SAVE`, and the Redis must have an `aclfile`. Without the file, attach is refused with `the Redis of this environment has no ACL file`. Without the password, it is refused with `the vault holds no password for the Redis`.
- `concurrency`, `shipelle releases`, `shipelle runs` and `shipelle db backup list` need no new right. The roles that the server already has cover them.

### Going back to v0.9.0

The fault in the deploy of a sandbox is open again there. Go back only for as long as you must when people who do not trust each other deploy sandboxes.

An app that has a schedule:

- Its jobs stay in Azure and keep running their commands at their times. v0.9.0 does not know them, and neither changes nor removes them. They keep the image, variables and secrets that they had, also when v0.9.0 deploys the app or a secret changes.
- Its next deploy is refused there with 400 while `deploy/app.toml` has `[[schedules]]`, with `additional properties 'schedules' not allowed`. The app that runs stays. Without `[[schedules]]` the deploy works, and the jobs still stay.
- `shipelle db detach` there takes the database from the app, and not from its scheduled commands. When a scheduled command calls a published service, and the service asks v0.9.0 who that is, the answer is that no app has its identity.
- `shipelle destroy` there leaves the jobs, their identities and their roles on databases, and removes the images in `apps/<app>`, which they run. `shipelle images prune` there keeps those images.
- To leave nothing behind, take `[[schedules]]` out of the file and deploy the app before you go back, while the server still runs v0.10.0. Otherwise remove the jobs by hand in Azure: their users then stay in the databases.
- After an update to v0.10.0 again, the next deploy of the app brings its jobs and their access in line with the file. `shipelle destroy <app> --confirm <app>` removes them, also when the app is gone.

An app that has a request limit:

- The app keeps running, and the rule `shipelle-requests` stays on it in Azure.
- Its next deploy is refused there with 400 while `deploy/app.toml` has `concurrency`, with `additional properties 'concurrency' not allowed`. The app that runs stays.
- Without `concurrency` the deploy works. v0.9.0 then sends no scale rule, and neither does its `shipelle scale`. Whether Azure keeps the rule is not known: the stand-in for Azure keeps it. `shipelle status` there does not show it.
- To be sure that it is gone, take `concurrency` out of the file and deploy the app before you go back.

An app that has an attached Redis:

- It keeps working. Its user stays in the Redis, and `REDIS_URL` and `REDIS_KEY_PREFIX` stay secrets of the app, also when v0.9.0 deploys it.
- `shipelle redis` does not work there, so a password cannot be replaced or ended. v0.9.0 ignores `SHIPELLE_SERVER_REDIS_URL` and `SHIPELLE_SERVER_REDIS_PASSWORD_NAME`, and starts with them set.
- `shipelle destroy` there removes the two secrets, but not the user `shipelle-app-<app>`: whoever kept the password can still use it. After an update to v0.10.0 again, `shipelle destroy <app> --confirm <app>` removes the user, also when the app is gone. The keys stay in the Redis in each case.

The rest:

- v0.9.0 records no releases, and the list of an app stays in the Key Vault. After an update to v0.10.0 again, the deploys in between are missing from it, and until the next deploy it can show an earlier release as the one that serves. When v0.9.0 destroyed the app, a new app with its name goes on with the old list.
- The page of an app shows no load there. A CLI of v0.10.0 keeps working, and says for each new command that it needs a newer server.
- v0.9.0 does not use the role Scheduled jobs. It can stay for the next update.

What is not known, because the code does not show it: whether Azure keeps the rule `shipelle-requests` when a deploy does not name it, whether a scheduled command still starts after its image is removed, and what a service does when it is told that no app has the identity of a scheduled command.

Nothing else changes, and no app, sandbox, secret or other data is lost by going back.

## v0.9.0

The deploy of a sandbox with `suspend_after` now works. It always failed before. An app can also have a domain of its own, with `shipelle certs`, which needs a new role. Update if you want one of these; an install that uses neither has nothing to set or assign.

### Settings

- New: no setting. There is a new command:
  - `shipelle certs add <domain> -a <app>` makes a public or private app answer at `https://<domain>`, with a certificate that Azure makes and renews. An internal app is refused.
  - While the DNS records of the domain are missing, it prints the ones to make, changes nothing in Azure and ends with exit code 1. Make them, and run it again. Shipelle makes no DNS record.
  - It waits up to 20 minutes for Azure. When it stops before the end, run it again and it goes on from there.
  - The domain stays when the app is deployed again. On a private app, sign-in works there too.
  - `shipelle certs remove <domain> -a <app>` takes off the domain, the certificate that shipelle made and the sign-in address, and nothing else. A domain that was bound without shipelle is refused.
  - Both need the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set. An app's deploy token is refused. `shipelle help apps` says more.
- Changed: no setting. Three things behave differently:
  - The deploy of a sandbox with `suspend_after` failed before, because the request to Azure left out the mode of the suspend, which Azure requires. The error had `creating it:` and `400 Bad Request`, and did not say what was wrong. The mode is now sent, and it is `Memory`. `suspend_after` itself is written as before.
  - When Azure refuses a request for a sandbox, the error of `shipelle deploy`, `status`, `exec`, `stop`, `start` and `destroy` now shows the status, Azure's error code and the names of the refused fields, such as `400 Bad Request, refused fields AutoSuspendPolicy.Mode`. Before, most of these errors showed only the status.
  - `shipelle destroy` of an app also removes the certificates that shipelle made for its domains, and their sign-in addresses.
- Removed: no setting.

What a suspended sandbox does:

- Azure suspends it after the time in `suspend_after` without incoming traffic, a command, a shell or a file operation. A program that works or waits inside it does not count.
- Its memory is kept, and its program goes on from there when it is started again, with `shipelle start <app>`.
- Whether Azure also starts it by itself, such as for a request or for `shipelle exec`, is not known: shipelle's code does not show it.

What the error of a refused request leaves out:

- The text that Azure gives beside the code and the names, because it may repeat the value of a secret.
- A code or name that contains the value of a secret of the app, and in `shipelle deploy` also one that contains the value of a variable.
- A code or name of more than 128 characters, or with a character other than a letter, a digit or one of `_ . $ ' [ ] -`.
- Every code and name, when the server cannot read the app's secrets to compare them.
- An answer about a disk image or a snapshot that has no code and no names still shows its text, as before, unless that contains such a value.

What to update for each change:

- `suspend_after`: the server alone. A CLI of v0.7.0 or later works with it as it is. In the CLI of v0.9.0 only the text of `shipelle help deploy` is new for it.
- The errors of a sandbox, and `shipelle destroy`: the server alone.
- `shipelle certs`: the server and the CLI. An older CLI does not have the command.

All of this has been tested only against a stand-in for Azure, and not yet on the real one. Try `suspend_after` with one sandbox first, and `shipelle certs` with an app that nobody depends on.

[install.md](install.md#13-behind-a-firewall) now also says how to put an environment behind a web application firewall. That is optional, and an install without one has nothing to change.

### Rights and resources

Only for those who use `shipelle certs`; otherwise there is nothing to add or change.

- New: the custom role App certificates, with four actions and no data actions. Assign it to the server's identity on the Container Apps environment:
  - `Microsoft.App/managedEnvironments/read`
  - `Microsoft.App/managedEnvironments/managedCertificates/read`
  - `Microsoft.App/managedEnvironments/managedCertificates/write`
  - `Microsoft.App/managedEnvironments/managedCertificates/delete`
- The role is needed only for `shipelle certs`, and for `shipelle destroy` of an app that got a domain with it, which removes the certificate. The deploy of a sandbox does not need it.
- The environment has to be reachable from the internet for `shipelle certs`. There is no resource to create.

### Going back to v0.8.1

A sandbox that was deployed with `suspend_after`:

- It stays, and Azure still suspends it, because the time and the mode are kept in Azure. `shipelle status`, `exec`, `stop`, `start` and `destroy` of v0.8.1 send the same requests for it as v0.9.0.
- Its next deploy fails there while `deploy/app.toml` has `suspend_after`, with `400 Bad Request` and no name of a field. The sandbox that is there stays. Without `suspend_after` the deploy works, and the new sandbox is never suspended.

An app that has a domain of its own:

- The domain and its certificate stay on the app, also when v0.8.1 deploys it. Azure renews the certificate, and v0.8.1 has no part in that.
- Sign-in at the domain keeps working on an app that was private before. When v0.8.1 makes a public app private, sign-in at the domain does not work until v0.9.0 deploys the app again.
- When v0.8.1 makes a private app public, the sign-in address of the domain stays in the Entra application.
- `shipelle certs` does not work there, so a domain cannot be added or removed. If you do not want to keep a domain, run `shipelle certs remove` before you go back. One that was not finished stays as it is, until `shipelle certs add` runs with v0.9.0 again.
- `shipelle destroy` of v0.8.1 leaves the certificate in the environment and, for a private app, the sign-in address in the Entra application. After an update to v0.9.0 again, `shipelle certs remove <domain> -a <app>` removes both, also when the app is gone.
- v0.8.1 does not use the role App certificates. It can stay for the next update.

What is not known, because the code does not show it: whether Azure changes anything by itself in a sandbox that stays suspended for long, or in a certificate whose app is gone.

Errors of a refused sandbox request mostly show only the status again. Nothing else changes, and no app, sandbox, secret or other data is lost by going back.

## v0.8.1

The deploy of a sandbox with a large image now works when Azure takes longer than 30 seconds to answer the request for its disk image. It failed before. Update if you deploy sandboxes; for every other install nothing changes.

### Settings

- New: no setting.
- Changed: no setting. The deploy of a sandbox changed:
  - Before, `shipelle deploy` of a sandbox failed when Azure held the request that builds the disk image open for more than 30 seconds, as it can for a large image. The error was `building its disk image: Post "<address>": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`, and a longer `--timeout` did not help. The request that creates the sandbox had the same limit, and its error began with `creating it:`.
  - Now the deploy waits for both up to `--timeout`, which is 10 minutes unless you give another. For a large image give a longer one, such as `--timeout 30m`. When the build takes longer than that, the deploy fails and the error says to give a longer `--timeout`.
  - When Azure still makes the disk image or the sandbox after the deploy failed, the server now removes it. The new log line `app.deploy.late` says so. With an error, it names what may be left until the next deploy of the app that succeeds, or its destroy. The server also logs it when it stops while Azure works on such a request.
- Removed: no setting.

The server alone has to be updated for this. A CLI of v0.7.0 or v0.8.0 works with it as it is. In the CLI of v0.8.1 only the text of `shipelle help deploy` is new.

This has been tested only against a stand-in for Azure, and not yet against a real sandbox group.

### Rights and resources

Nothing to add or change.

### Going back to v0.8.0

- The deploy of a sandbox with a large image fails there again, when Azure takes longer than 30 seconds to answer. A longer `--timeout` does not help.
- What Azure still makes after a deploy failed is not removed at once there, and no log line `app.deploy.late` names it. The next deploy of the app that succeeds, or its destroy, removes it.
- Nothing else changes. Sandboxes that v0.8.1 deployed keep running, and v0.8.0 works on them as before. No app, sandbox, secret or other data is lost by going back.

## v0.8.0

You can now limit the number and the size of the sandboxes that shipelle deploys, so set the limits you want. Nothing is limited until you do. For every install, `shipelle destroy` of an app that is gone can now answer that the app is not found where it said before that it was destroyed, so check the scripts that read that answer.

### Settings

- New: `SHIPELLE_SERVER_SANDBOX_MAX_COUNT`, optional. It limits the number of sandboxes in the first group of `SHIPELLE_SERVER_SANDBOX_GROUPS`, as a whole number of at least 1. When it is unset, the number has no limit. The server does not start with a value that is not valid.
- New: `SHIPELLE_SERVER_SANDBOX_MAX_CPU`, optional. It limits the cpu of one sandbox, in cores, such as `4`. When it is unset, only Azure's own limit holds. The server does not start with a value that is not valid.
- New: `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY`, optional. It limits the memory of one sandbox, in Gi and with the unit, such as `8Gi`. When it is unset, only Azure's own limit holds. The server does not start with a value that is not valid.
- Changed: `shipelle destroy <app>` says `app <app> not found in env <env>` for an app that is gone and left nothing to remove, also when Azure answers the delete with 204. It then ends with exit code 1 and prints nothing on standard output, also with `--json`, and `DELETE /v1/apps/<app>` answers 404.
  - Before, that was so only when Azure answered 404. With 204, `shipelle destroy` ended with exit code 0, and its JSON had `"destroyed": true` and `"state": "done"`. A script that destroys an app twice, or one that may be gone, has to accept the new answer.
  - When something of the gone app was left, such as a secret, a volume or its registry repository, the destroy removes it and says `destroyed` with exit code 0, as before.
  - When the push scope map of a gone app cannot be removed, the answer is now always an error that says so, with 502. Before, it was `not found` when Azure answered 404 for the app.
  - The server gives this answer, so it is the same with a CLI of v0.7.0. Delete on the dashboard changed in the same way.
- Removed: nothing.

What to know before you set a limit:

- A deploy above a limit is refused with 409 and names the setting. Each limit works without the others.
- The limits hold only for what shipelle deploys. A sandbox that is made in Azure directly is not refused.
- Every sandbox in the first group counts towards the number, also one that is stopped or suspended, and one that shipelle did not make. The other groups are not counted.
- The deploy of an app that already runs as a sandbox is not refused for the number. Its old and its new sandbox both run for a short time, so for that time the group may have more sandboxes than the number.
- The limits on cpu and memory also hold when an app is deployed again. An app without `cpu` and `memory` in `deploy/app.toml` has 0.5 cores, and 2Gi for each core.
- The limits stop and remove nothing that is already there.
- They are not a limit on money: shipelle reads no price and no budget.
- They have been tested only against a stand-in for Azure, and not yet against a real sandbox group.

[settings.md](settings.md#limits-on-sandboxes) says more about the limits.

### Rights and resources

Nothing to add or change. The server counts the sandboxes with the role Sandbox reader, which it already has on each group.

### Going back to v0.7.0

- v0.7.0 ignores `SHIPELLE_SERVER_SANDBOX_MAX_COUNT`, `SHIPELLE_SERVER_SANDBOX_MAX_CPU` and `SHIPELLE_SERVER_SANDBOX_MAX_MEMORY`, and starts with them set. No limit holds there, so the number and the size of sandboxes have to be watched in another way. The settings can stay for the next update.
- Sandboxes that are deployed above a limit while v0.7.0 runs stay when you update to v0.8.0 again, and count towards the number.
- `shipelle destroy` of an app that is gone says again that it is destroyed, with exit code 0, when Azure answers 204. When Azure answers 404 and the push scope map cannot be removed, it says again that the app is not found.
- Nothing else changes. No app, sandbox, secret or other data is lost by going back.

## v0.7.0

After the server runs v0.7.0, it refuses each shipelle CLI of v0.6.0 or older with 403, until `shipelle update` or the install command was run on that machine. So every CLI has to be updated with the server:

- This also holds for pipelines and scripts with an installed CLI. A pipeline that installs shipelle from the server on each run has nothing to change. One that keeps its own copy, or installs an older version from `/download/v<version>/`, has to take the new one.
- It also holds for programs that call `/v1` themselves, also when an agent does so with its own credential. They have to send the header `X-Shipelle-Client`, with any value that is not empty. v0.6.0 ignores the header, so add it before the update.
- A published service that asks for its attachments, with `GET /v1/data/attachments`, is not concerned.

`shipelle update` works from an older CLI, without signing in. The install command is `curl -fsSL <server>/download/install.sh | bash -s -- --from <server>`, and the refusal gives it too. `shipelle release v0.7.0` of a v0.6.0 CLI still runs to its end; update that CLI after it. The dashboard, `/healthz` and `/download/` work as before.

The header is no protection, because any client can send it, and it gives no right. The sign-in and the levels decide as before what a call may do.

### Settings

- New: no setting of the server.
- New: `shipelle images prune <app> --keep N` removes old images of an app from its registry repository `apps/<app>`. Nothing is removed until someone runs it. With `--dry-run` it shows what it would remove, and removes nothing. It keeps:
  - the newest N images;
  - every image that an app or job of the environment uses: in an active revision, in the revision that a failed deploy would go back to, or in a sandbox that shipelle deployed;
  - every image that `--keep-image` names, by tag or digest;
  - every image that is locked against deletion in the registry.
- Shipelle does not know which images run elsewhere, such as in another environment or in a sandbox that it did not deploy. Name those with `--keep-image`. A removed image cannot be brought back, so look with `--dry-run` first. `shipelle help apps` says more.
- `shipelle images prune` has been tested only against stand-ins for Azure and the registry, and not yet against a real registry. Try it first on an app that nobody depends on.
- Changed: `shipelle apps` and the Apps page of the dashboard show the apps that run as a sandbox in one list with the others, each with its type, `container` or `sandbox`. Only the sandboxes that shipelle did not deploy are in a table of their own.
- Changed: the table of `shipelle apps` has the new column `TYPE` after `NAME`. In `shipelle apps --json` each app has `type`, and a sandbox that shipelle deployed also has `name`, `image` and `revision`. A script that takes every entry with a `name` for a container app has to look at `type`.
- Removed: nothing.

### Rights and resources

Nothing to add or change. `shipelle images prune` needs no new right or setting:

- The server removes the images with the role Registry token issuer on the registry, which `shipelle destroy` already uses, in the registry that `SHIPELLE_SERVER_REGISTRY` names, a setting that the server already requires.
- Where apps run as sandboxes, it reads which images they use with the role Sandbox deployer, which they already need.
- Whoever runs it needs the level `deployer` or `admin` where `SHIPELLE_SERVER_DEPLOYERS` is set. An app's deploy token is refused, and the sign-in of `shipelle auth docker` still cannot delete an image.

### Going back to v0.6.0

- v0.6.0 takes calls without the header again, so a CLI of v0.6.0 or older and a program that does not send it work again. It ignores the header of those that do.
- A CLI of v0.7.0 keeps working with v0.6.0, with two differences. `shipelle images prune` says that it needs a newer server, and removes nothing. `shipelle apps` lists every sandbox as one that shipelle did not deploy, also those that it did; the label `shipelle-app=<app>` still tells them apart.
- `shipelle update` puts the CLI of v0.6.0 back. When the server is updated to v0.7.0 again, that CLI is refused again until it is updated.
- Images that `shipelle images prune` removed do not come back. An app cannot be deployed from one of them, unless you push it again.
- v0.6.0 starts with the same settings and rights.
- No app, secret or other data is lost by going back.

## v0.6.0

An app can now run as an Azure sandbox, and `shipelle status`, `exec`, `stop`, `start` and `destroy` work on it. `shipelle help deploy` and `shipelle help apps` say how, and what is refused.

### Settings

- New: no setting of the server.
- New: `deploy/app.toml` takes `type`, which is `container` or `sandbox`, and the table `[sandbox]` with `suspend_after`. A file without them is a container app, as before.
- Changed: `SHIPELLE_SERVER_SANDBOX_GROUPS` now also gives the group that sandboxes are deployed to, which is the first one. The other groups are only shown. Without the setting, the deploy of a sandbox is refused and names it. Shipelle looks for its sandboxes only in the first group, so destroy them before you put another group first.
- Changed: `SHIPELLE_SERVER_SANDBOX_URL`, when set, is now also the address at which the server deploys and changes sandboxes.
- Changed: `SHIPELLE_SERVER_REGISTRY_URL` is now also used to find the digest of an image in `SHIPELLE_SERVER_REGISTRY`, for the deploy of a sandbox and for `shipelle release`. Before, `shipelle release` always asked the registry's own address. When it is unset, nothing changes.
- An install without sandbox groups behaves as before, except for `shipelle release` when `SHIPELLE_SERVER_REGISTRY_URL` is set. `shipelle destroy --json` also has a new list `sandboxRemoved`, which is empty there.
- Removed: nothing.

Shipelle takes a sandbox in the first group as its own when it carries the labels `shipelle-env`, with the name of the environment, `shipelle-app` and `shipelle-revision`, and may replace or remove it. Do not set these labels yourself. It changes no other sandbox.

Azure offers the interface that shipelle uses for sandboxes as a preview, so it may change. Deploying and operating a sandbox has been tested only against a stand-in for Azure, and not yet against a real sandbox group. Try it first in an environment that nobody depends on.

`Running` is Azure's word for the sandbox. It does not prove that the program in the sandbox works: a program that has ended leaves the sandbox running, and shipelle cannot see the difference.

### Rights and resources

Only for those who deploy sandboxes; otherwise there is nothing to add or change.

- New: the custom role Sandbox deployer, with no actions and ten data actions. Assign it to the server's identity on the first group of `SHIPELLE_SERVER_SANDBOX_GROUPS` only, beside Sandbox reader, which stays on each group:
  - `Microsoft.App/sandboxGroups/sandboxes/write`
  - `Microsoft.App/sandboxGroups/sandboxes/delete`
  - `Microsoft.App/sandboxGroups/diskimages/read`
  - `Microsoft.App/sandboxGroups/diskimages/write`
  - `Microsoft.App/sandboxGroups/diskimages/delete`
  - `Microsoft.App/sandboxGroups/sandboxes/stop/action`
  - `Microsoft.App/sandboxGroups/sandboxes/resume/action`
  - `Microsoft.App/sandboxGroups/sandboxes/executeCommand/action`
  - `Microsoft.App/sandboxGroups/snapshots/read`
  - `Microsoft.App/sandboxGroups/snapshots/delete`
- New: the first group must carry the pull identity as a user-assigned identity, because Azure builds the disk images with it. Shipelle keeps that identity out of the sandboxes it makes. Any other identity of the group is available in them.
- The secrets of an app are environment variables of its sandbox. Whoever may run commands in the group's sandboxes can read the secrets of the apps in them, so check who has a role on the first group.

### Going back to v0.5.0

Before you go back, while the server still runs v0.6.0:

- Run `shipelle destroy <app> --confirm <app>` for each app that runs as a sandbox. `shipelle apps` shows them with the label `shipelle-app=<app>`. This also removes the app's own secrets and its registry repository `apps/<app>`, so keep what you need of them elsewhere.
- Take `type` and `[sandbox]` out of each `deploy/app.toml`, also under `[env.<name>]`. An app that was a sandbox then needs `port` and `health`.

What v0.5.0 does with what is left:

- An app that still runs as a sandbox keeps running, with the secrets it has. v0.5.0 shows the sandbox in `shipelle apps` and on the dashboard, but does not know it as an app: `shipelle status`, `stop`, `start` and `exec` say that the app is not found.
- Do not run `shipelle destroy` of v0.5.0 on such an app. It removes the app's secrets and registry repository, says that the app is destroyed, and leaves the sandbox running.
- v0.5.0 refuses a file that has `type` or `[sandbox]`, for every environment, also when only one `[env.<name>]` has them. Nothing is deployed.
- When such an app is deployed from a file without `type`, v0.5.0 makes a container app beside the sandbox, and both run.
- The sandboxes that shipelle made, their snapshots and their disk images stay in the group, and v0.5.0 removes none of them. Remove them in Azure, or update to v0.6.0 again, which finds them by their labels.
- v0.5.0 starts with the same settings. It asks the registry's own address for the digest in `shipelle release`, whatever `SHIPELLE_SERVER_REGISTRY_URL` says.
- v0.5.0 does not use the role Sandbox deployer or the pull identity on the group. You can remove both once none of shipelle's sandboxes is left. Keep Sandbox reader.
- No container app and none of its data is lost.

## v0.5.0

### Settings

- New: `SHIPELLE_SERVER_SANDBOX_GROUPS`, optional. It names the Azure sandbox groups of the environment, comma-separated, each as `<region>/<sandbox group>`. `shipelle apps` and the Apps page of the dashboard then show their sandboxes beside the apps. The server does not start with an entry it cannot read.
- New: `SHIPELLE_SERVER_SANDBOX_URL`, optional. It replaces the address at which the server reads the sandboxes of every group. Without it, the server uses Azure's address for the region of each group. It does nothing while `SHIPELLE_SERVER_SANDBOX_GROUPS` is unset.
- An install that sets neither behaves as before. [settings.md](settings.md#sandboxes) says more about both.
- Changed: with groups set, the list of `shipelle apps --json` also holds an entry with `"kind": "sandbox"` for each sandbox, and one with `"kind": "unreadSandboxGroup"` for each group that could not be read. An app has no `kind`. A script that reads the list has to skip those entries.
- Removed: nothing.

This version only shows sandboxes: it creates, stops and removes none, and refuses a command that changes an app when it is given a sandbox's id. Azure offers the interface that shipelle reads them from as a preview, so it may change. Shipelle has been tested against a stand-in for Azure, and not yet against a real sandbox group.

### Rights and resources

Only when you set `SHIPELLE_SERVER_SANDBOX_GROUPS`; otherwise there is nothing to add or change.

- New: the custom role Sandbox reader, with no actions and the one data action `Microsoft.App/sandboxGroups/sandboxes/read`. Assign it to the server's identity on each group that the setting names. [install.md](install.md#3-the-servers-rights) lists it with the other rights.
- The built-in role Container Apps SandboxGroup Data Owner works in its place, but it permits more than is needed: also creating, deleting and running commands in sandboxes.
- The groups are your own, in the resource group of the environment. Shipelle makes none.

### Going back to v0.4.0

- v0.4.0 ignores `SHIPELLE_SERVER_SANDBOX_GROUPS` and `SHIPELLE_SERVER_SANDBOX_URL`, and starts with them set. They can stay for the next update.
- `shipelle apps` and the dashboard no longer show sandboxes. The sandboxes themselves are not touched.
- v0.4.0 does not know a sandbox's id, and treats it as the name of an app.
- v0.4.0 does not use the role Sandbox reader. You can remove it from the groups.
- No app, secret or other data is lost.

## v0.4.0

### Settings

- New: the server's own secret `sign-in-<name>`, optional. It holds the credential of the agent `agent:<name>`, which then signs in without a browser. The server reads it on each call, so a new or changed credential counts without a restart.
- Changed: `SHIPELLE_SERVER_DEPLOYERS` also takes `agent:<name>=<level>`, with the same levels as for a person. Add such an entry only when the server runs v0.4.0, because v0.3.0 does not start with one. An install without agents has nothing to change. [settings.md](settings.md#agents-that-sign-in) says how to add an agent.
- Changed: `shipelle release` now sets the server's image to the tag and the digest that the registry gives for it; before, it set the tag alone. When the registry gives no valid digest, nothing is released. The release that brings you from v0.3.0 is still done by v0.3.0, so it sets the tag alone; run `shipelle release v0.4.0` once more to add the digest.
- Removed: nothing.

### Rights and resources

Nothing to add or change.

### Going back to v0.3.0

- First take every `agent:` entry off `SHIPELLE_SERVER_DEPLOYERS`: v0.3.0 does not start with one. If the list names only agents, give a person a level there before you do, because without a list everyone who signs in may deploy and run `shipelle release`.
- Agents can no longer sign in. Their `sign-in-<name>` secrets stay in the vault, and v0.3.0 does not use them.
- While `SHIPELLE_SERVER_DEPLOYERS` is set, the app tokens that an agent made are refused.
- While `SHIPELLE_SERVER_DEPLOYERS` is unset, the app tokens that an agent made work, also those that v0.4.0 refused, until they expire or are revoked. `shipelle tokens list <app>` shows who made each one, and `shipelle tokens revoke <app> <id>` ends it.
- `shipelle release` of v0.3.0 sets the tag without the digest.
- No app, secret or other data is lost.

## v0.3.0

### Settings

- New: `SHIPELLE_SERVER_DEPLOYERS`, optional. It names the people of the environment, each as a `reader`, a `deployer` or an `admin`, and everyone else is refused. While it is unset, everyone who signs in may still deploy and run `shipelle release`. The server does not start with an entry it cannot read.
- Changed: `SHIPELLE_SERVER_ADMINS`, and the server's own secret `admins` that is read when it is unset. Only an admin now reads or changes the secrets of the server itself; before, everyone who signed in could. While the environment has no admin, no one can. Neither is used while `SHIPELLE_SERVER_DEPLOYERS` is set: the admins are then its people with the level `admin`.
- Removed: nothing.

### Rights and resources

Nothing to add or change.

### Going back to v0.2.0

- v0.2.0 ignores `SHIPELLE_SERVER_DEPLOYERS`. After going back, everyone of the email domain who signs in may deploy, whatever level the list gave them and also when they are not on it. They may run `shipelle release` too.
- Everyone who signs in may again read and change the secrets of the server itself.
- An app token that stopped because its maker may no longer deploy works again, until it expires or is revoked.
- Where apps have a name under your own domain, v0.3.0 removes a private app's sign-in on Azure's default address when the app is deployed or `shipelle domains sync` runs. After going back, sign-in on that address works again only when the app is next deployed. Sign-in on your own domain is not affected.
- No app, secret or other data is lost.

## v0.2.0

The first version published from this repository.

### Settings

- New: every setting is new. `docs/settings.md` at the tag v0.2.0 lists them.
- Changed: nothing.
- Removed: nothing.

### Rights and resources

Everything is new. `docs/install.md` at the tag v0.2.0 lists it.

### Going back

Nothing: there is no version before it to go back to.
