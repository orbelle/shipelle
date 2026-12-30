# Releases

What an operator has to change for each version, and what is lost by going back from it. The newest version is first. When you update over several versions, read the section of each. [install.md](install.md#11-update-and-go-back) says how to update and how to go back.

A version is released only when it has a section here, and its release notes hold that section.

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
