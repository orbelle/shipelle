# Releases

What an operator has to change for each version, and what is lost by going back from it. The newest version is first. When you update over several versions, read the section of each. [install.md](install.md#11-update-and-go-back) says how to update and how to go back.

A version is released only when it has a section here, and its release notes hold that section.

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
