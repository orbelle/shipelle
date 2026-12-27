# Releases

What an operator has to change for each version, and what is lost by going back from it. The newest version is first. When you update over several versions, read the section of each. [install.md](install.md#11-update-and-go-back) says how to update and how to go back.

A version is released only when it has a section here, and its release notes hold that section.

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
