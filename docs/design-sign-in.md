# Design: signing in to shipelle with any OpenID Connect provider

**Nothing in this document is built.** Today people sign in with Clerk and nothing else. [SPEC.md](SPEC.md), [settings.md](settings.md) and [install.md](install.md) say how shipelle behaves.

**In short:** an environment has one provider, named by general settings. The Clerk settings of today go on working as they are. The server takes an access token that the provider made for shipelle. Where the provider does not say that an address is verified, the operator names each person by the id that the provider gave them. No token is believed for more than 15 minutes.

It was written from the code of 2027-01-02. The pages of [fly.io](https://fly.io/docs/security/sso/) and of Microsoft, which are linked where they are used, were read on the same day. Nothing was tried with a real provider other than Clerk: see [Not verified](#not-verified).

It is about people who sign in to shipelle itself. The sign-in of apps that run on shipelle, the credentials of agents and the app tokens do not change.

## How it works today

| Step | What happens | File |
|---|---|---|
| Settings | `SHIPELLE_SERVER_CLERK_ISSUER` and the two client ids come from the environment, or else from the vault. The dashboard's client secret comes only from the vault | `internal/server/config.go`, `internal/server/clerksettings.go`, `internal/server/clerksecret.go` |
| CLI sign-in | The CLI asks `GET /v1/auth/config` for the issuer and its client id, and then makes a device sign-in with the provider. `SHIPELLE_CLERK_ISSUER` and `SHIPELLE_CLERK_CLIENT_ID` override both | `internal/cli/login.go`, `internal/auth/clerk.go` |
| Dashboard sign-in | Authorization code with PKCE and a client secret. The session is a sealed cookie with the refresh token in it | `internal/server/clerk.go`, `internal/front/session.go` |
| Check of a call | The access token must be a JWT, signed with RS256, from the issuer, with `client_id` or `azp` naming one of the two clients, and without `act`. Userinfo then gives `email` and `email_verified`, and the answer is kept for at most 5 minutes | `internal/server/auth.go` |
| Who gets in | A verified address in `SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN`. `SHIPELLE_SERVER_DEPLOYERS` gives the level by address | `internal/server/auth.go`, `internal/server/people.go` |
| Sign-out | The refresh token is revoked at the provider | `internal/auth/clerk.go`, `internal/front/front.go` |
| Check of the set-up | `shipelle check login` needs the device, userinfo and revocation endpoints | `internal/server/logincheck.go` |

Discovery, device sign-in, refresh and revocation already follow the standards. What ties shipelle to Clerk is the names, and what the server expects of the access token and of userinfo.

## What a provider must offer

An operator can check this list before installing anything. The metadata is the page `<issuer>/.well-known/openid-configuration`.

| Needed | How to check it | Why |
|---|---|---|
| Metadata whose `issuer` is exactly the address that the operator configures | Open the page and compare. A template such as `https://login.microsoftonline.com/{tenantid}/v2.0` does not fit | The server believes one issuer. With a template, anyone who can make a tenant could be it |
| `authorization_endpoint`, `token_endpoint` and `jwks_uri`, all over HTTPS | In the metadata | Sign-in, refresh and the signing keys |
| Access tokens that are JWTs, signed with RS256, with `iss`, `exp`, `iat`, a `kid`, and the client in `azp` or `client_id` | Decode one from a trial sign-in | The server checks each call by itself, and knows that the token was made for shipelle's own clients |
| One of two: **(a)** userinfo that answers for that access token, or **(b)** access tokens with a fixed audience that the operator sets for shipelle | (a) `userinfo_endpoint` in the metadata. (b) The provider lets you register an API | (a) is the way of today. (b) is for a provider whose userinfo takes only tokens that nobody else may read |
| An id of the person that never changes and is never given to another | The provider's documentation. `sub` by the standard | A level belongs to a person, and an address can move to another |
| A refresh token for the scope `offline_access`, with a new access token at each refresh | A trial sign-in | Without it people sign in again every 15 minutes |
| A public client, without a secret, for the CLI, and a confidential one for the dashboard with the redirect address `https://<domain>/` and PKCE with S256 | The provider's documentation. Not every provider says PKCE in its metadata | The CLI can keep no secret |
| Impersonation that is either marked with the claim `act` or cannot happen | The provider's documentation | See [Impersonated sessions](#impersonated-sessions) |

A provider that lacks one of these cannot be used. One that gives only opaque access tokens is an example. The server says so where it can see it, and there is no weaker mode.

**The choice: an access token, never an ID token.** An ID token would be simpler, because every provider gives one and it is always a JWT. But it tells the client who signed in, and is not made for calling a server. OpenID Connect does not promise a new one at a refresh, and Microsoft says [not to use ID tokens for authorization](https://learn.microsoft.com/entra/identity-platform/id-tokens).

**Also not chosen: the server signs tokens of its own after the sign-in**, as fly.io does. It would fit more providers, but the server would need a store of sessions, a signing key and a way to revoke, and whoever has the key could be any person.

### When a part is missing that is not essential

| Missing | What shipelle does | Why |
|---|---|---|
| `device_authorization_endpoint` | The CLI opens the browser on the same machine, signs in there with authorization code and PKCE, and takes the answer on a loopback address. `shipelle login --browser` asks for the same. On a machine without a browser it says that this provider needs one, and exits 1 | It is the same provider and the same strength. Some organisations block device sign-in on purpose |
| `verification_uri_complete` | The CLI prints the address and the code, and the person types the code | The standard makes it optional. The CLI does this already |
| `revocation_endpoint` | `shipelle logout` forgets the sign-in, says that the provider cannot revoke it, and exits 0. See [A revoked sign-in](#a-revoked-sign-in) for the dashboard | The person can do nothing about it, and the sign-in is gone from the machine |
| `email_verified` | The person must be named by id. See [Who a person is](#who-a-person-is) | An address that nobody vouches for must give no level |
| `act` | Nothing, when the operator knows that impersonation cannot happen | The server cannot see what it is not told |
| `userinfo_endpoint` | Nothing, when tokens have an audience of shipelle's own | The token then holds all that is needed |
| `email` | The address comes from the list. The CLI shows the one that the server gives | With an id, the address is only a name to show |
| `sid` | Sessions of the dashboard are told apart by their refresh token, as today | It is only used to end a session |

## The names of settings and secrets

| General name | Clerk name of today | Holds |
|---|---|---|
| `SHIPELLE_SERVER_LOGIN_ISSUER` | `SHIPELLE_SERVER_CLERK_ISSUER`, or the secret `clerk-issuer` | The issuer |
| `SHIPELLE_SERVER_LOGIN_CLI_CLIENT_ID` | `SHIPELLE_SERVER_CLERK_CLI_CLIENT_ID`, or the secret `clerk-cli-client-id` | The client of the CLI |
| `SHIPELLE_SERVER_LOGIN_DASHBOARD_CLIENT_ID` | `SHIPELLE_SERVER_CLERK_DASHBOARD_CLIENT_ID`, or the secret `clerk-dashboard-client-id` | The client of the dashboard. Without it the dashboard is off |
| `SHIPELLE_SERVER_LOGIN_SECRET_NAME` | `SHIPELLE_SERVER_CLERK_SECRET_NAME` | The name of the secret with the dashboard's client secret. `login-client-secret` when unset, `clerk-client-secret` with the Clerk names |
| `SHIPELLE_SERVER_LOGIN_AUDIENCE` | None | The audience of shipelle's own access tokens. When unset, the server asks userinfo, as today |
| `SHIPELLE_SERVER_LOGIN_SCOPE` | None | The scope that the clients ask for besides the usual four, to get a token for that audience |
| `SHIPELLE_SERVER_LOGIN_ID_CLAIM` | None | The claim with the person's id. `sub` when unset |
| `SHIPELLE_LOGIN_ISSUER`, `SHIPELLE_LOGIN_CLIENT_ID`, `SHIPELLE_LOGIN_SCOPE` | `SHIPELLE_CLERK_ISSUER`, `SHIPELLE_CLERK_CLIENT_ID` | What overrides the server's answer in the CLI |

| Choice | Reason |
|---|---|
| The word is `LOGIN`, as in `shipelle login` and `shipelle check login` | `SHIPELLE_OIDC_*` is planned in [design-publish.md](design-publish.md) for the tokens of apps, as on fly.io. Secrets named `sign-in-<name>` are the credentials of agents |
| **The two groups are never mixed.** As soon as one `SHIPELLE_SERVER_LOGIN_*` variable is set, the server reads only that group, and logs that it ignores the Clerk one. The CLI does the same with its own | A mixture could send one provider's token to another, and a forgotten setting would be a hidden way back to Clerk |
| With only the Clerk names, everything is as today: where they are read from, the check with userinfo, the 5 minutes, the domain and the sessions. They do not end, and no date is named | An existing install changes nothing, stays on Clerk, and signs nobody out by updating |
| The general settings come only from the environment. Only the client secret is in the vault | None of the others is secret. The choice of provider then never depends on whether the vault can be read, and nobody changes it through shipelle, as with the list of people |
| The issuer is compared exactly as the metadata writes it, also its final slash. The Clerk name goes on losing its final slash | `internal/server/config.go` cuts the slash off today, and then refuses each token of an issuer that has one |
| `clerk`, `accounts`, `clkmail`, `clk` and `clk2` stay reserved as app names in every install. When the issuer is at `<name>.<domain>`, that name is refused too | Giving them free would let an app take a name that the way back to Clerk needs. An app at the provider's address would get people's sign-ins |
| Messages, help and logs say "the sign-in provider" and give its issuer. They never guess a product name | The issuer is what the operator can compare |

An install on Clerk may move to the general names, and need not. It copies the three values, and sets `SHIPELLE_SERVER_LOGIN_SECRET_NAME` to `clerk-client-secret`. Since the new group checks more, each person signs in once more.

## Who a person is

### How the server knows that an address belongs to the person

There are two ways, and no third.

| Way | When | What the server does |
|---|---|---|
| The provider vouches | The answer of userinfo, or the token when it has an audience of its own, has `email_verified` with the JSON value `true` | It takes the address, as today |
| The operator vouches | `email_verified` is missing or anything else | It looks for the person's id in the list. The address in that entry is the person's name from then on. The address in the token is not used |

The operator writes the id behind the address in `SHIPELLE_SERVER_DEPLOYERS`:

| Entry | Means |
|---|---|
| `ann@example.com=admin` | As today. Ann gets in only when the provider says that the address is verified |
| `ann@example.com#<id>=admin` | The person with this id, whom shipelle calls `ann@example.com`. With an id in the entry it must always match, also when the address is verified |
| `bob@example.com#<id>=deployer:web` | The same, limited to the app `web` |
| `guest:cat@example.net#<id>=reader` | A guest of the tenant: see [Guests](#guests-of-a-tenant) |

- The id is what follows the first `#` after the `@`, up to the last `=`. Its case counts, unlike in the rest of the entry. One with a comma or a space cannot be written there and is refused.
- The server does not start when two entries have the same id, or when one address has two.
- `SHIPELLE_SERVER_LOGIN_ID_CLAIM` cannot be `email`, `preferred_username`, `upn`, `unique_name` or `name`, because those can move to another person.
- Someone with a valid sign-in who is not in the list gets a 403 with their id, to pass on. **The operator reads the id from the provider's directory and not from the message**, because anyone could send a message.

| Choice | Reason |
|---|---|
| The id, and not a setting such as "trust the addresses of this provider" | Whoever may edit profiles at the provider could then give themselves the address of an admin. Microsoft warns [never to use `email`, `preferred_username` or `upn` for authorization](https://learn.microsoft.com/entra/identity-platform/claims-validation) |
| Not Microsoft's claim `xms_edov` either | It says that the owner of the domain is verified, not that this person has the address |
| The server does not remember the first id that it sees for an address | Whoever came first would have the level, and the operator would see nothing of it |

### What takes the place of the email domain rule

| Person | Rule |
|---|---|
| With a verified address and no id in the list | The one domain, as today. Without a list, everyone with such an address gets in, as today |
| Named by id | **The list takes the place of the domain.** The address in the entry may have any domain, because the operator named exactly this person |
| Without a verified address and not named by id | Refused, also when `SHIPELLE_SERVER_DEPLOYERS` is unset |

So with a provider that does not send `email_verified`, the list is necessary, and `SHIPELLE_SERVER_ADMINS` is not used. The server writes this at its start, with each entry that has no id. `SHIPELLE_SERVER_ALLOWED_EMAIL_DOMAIN` stays required: it also names people in `shipelle db users`.

**The reason:** a whole tenant is not a safe replacement. It holds guests and accounts of programs as well as people, and without a list everyone may do everything.

### Guests of a tenant

A guest has an account in one organisation and signs in with the credentials of another.

| Choice | Reason |
|---|---|
| The server takes someone for a guest when the token has `acct` with the value 1, or an `idp` that is not the `iss` | These are the two signs that Microsoft documents. A provider without tenants sends neither |
| **A guest gets in only through an entry that begins with `guest:` and has their id.** With any other entry they are refused, also with a verified address in the right domain | The operator says on purpose that an outsider may come in. Someone who becomes a guest later loses access until the operator agrees |
| A guest may be a reader or a deployer, and not an admin. The server does not start with such an entry | The other organisation decides when that sign-in ends. Microsoft says that [the refresh tokens of guests are not revoked in the tenant that they visit](https://learn.microsoft.com/entra/identity-platform/refresh-tokens) |
| A `guest:` entry also fits someone who is no longer a guest | It gives nothing more, and nobody is locked out when they join the organisation |

A provider that marks no guests cannot be asked about them. Then only the id protects, and install.md says so.

## How a sign-in ends in time

### A revoked sign-in

**The rule: the server takes an access token for 15 minutes after its `iat`, whatever its `exp` says.** The CLI refreshes a token that is older than 10 minutes before it uses it, and the dashboard does so within its session. Only the provider can refresh, and it refuses a sign-in that was revoked. So a revoked sign-in ends after at most 15 minutes, without a revocation endpoint. The 30 seconds that clocks may differ today are added to it.

| Choice | Reason |
|---|---|
| 15 minutes | Microsoft's tokens last [60 to 90 minutes](https://learn.microsoft.com/entra/identity-platform/access-tokens#token-lifetime), which is too long for someone who was dismissed. Much less would make the CLI wait for the provider at nearly every command |
| A rule of the server, and no setting | It holds for every provider, and nobody can weaken it by mistake |
| With userinfo, its answer is still kept for only 5 minutes | Where a provider refuses a revoked token there, as Clerk does, it is noticed sooner |
| The Clerk names keep the rule of today | Existing installs change nothing |
| Two commands at once refresh only once: the CLI locks its sign-in during the refresh | Some providers take a refresh token that is used twice for stolen, and refreshes become frequent |
| The live page of the dashboard ends its stream when the token is 15 minutes old, and the browser connects again | The server checks such a stream only when it opens |

What is already open, such as `shipelle exec` or `shipelle db connect`, goes on until it is closed, as today. To shut someone out at once, the operator takes them off the list, which counts as soon as Azure has started the new revision.

**Signing out without a revocation endpoint.** The server forgets today which sessions were ended when it restarts, because the provider has revoked them as well. Without that, a copied cookie would work again. So with such a provider a dashboard session ends 12 hours after the sign-in, whatever is refreshed. A copied sign-in of the CLI ends only at the provider, and `shipelle logout` says so.

### Impersonated sessions

| Provider | What happens | Reason |
|---|---|---|
| Marks them with `act` | Each call is refused from the first one, in the CLI and in the dashboard, as today. Any value of `act` counts | Shipelle records who did something, and that must be the person |
| Offers impersonation, and does not mark it | **It cannot be used until impersonation is turned off there** | The server cannot notice it, so nothing in shipelle could make it safe |
| Does not offer it | Nothing is missing | There is nothing to notice |

- `shipelle check login` says `impersonation: not stated` when the metadata does not list `act` in `claims_supported`. It is a reminder and not a failure, because the metadata need not be complete.
- At the first call with each new token the server logs the person, the id, the client and, when there is one, the `sid`. With these the operator finds the sign-in in the provider's own log.
- An administrator of the provider can always take over an account, for example with a new password. No check of shipelle's can prevent that: **whoever administers the provider is trusted**.

## One provider for each environment

| Choice | Reason |
|---|---|
| An environment has one provider. There is no list of providers, and no fallback when it does not answer | With two, the weaker one decides how safe the environment is, and the same address could be two people |
| While the provider does not answer, nobody can sign in or refresh. Apps, agents and app tokens go on working | Agents and tokens have credentials of their own in the vault |
| Each environment has its own setting, and two may use the same provider with different clients | Environments share nothing but the image. A token for one is refused by the other |

### How named people keep their levels

A level belongs to the address in the entry. That address is the person's name in the log and in the tokens that they made, whichever provider signs them in.

| What | When the operator changes the provider |
|---|---|
| Levels and limits | They stay with the same address in the list. The operator replaces the id |
| Entries without an id | They go on counting only when the new provider says that the address is verified. **Before that the operator checks that each address still belongs to the same person** |
| Entries with the id of the old provider | Nobody gets in with them, because no id of the new provider matches |
| The CLI | The old token is refused with "sign in with `shipelle login`". Each person signs in again |
| The dashboard | Every session ends. The key that seals a session also depends on the issuer and the client, so not even the same secret keeps one alive |
| App tokens | They go on while the address of the person who made them is in the list as a deployer or an admin |
| Agents | Nothing changes |
| A person's own setting for agents | It is kept under the id, so it is lost, also a `deny`, and the company's default counts until the person sets it again. Before the change, the operator tells people, or sets the company to deny |
| Someone whose address changes | They are a new person: the operator writes a new entry, and the app tokens made under the old address stop |

**The reason** to keep levels by address and not by id: pipelines would otherwise stop with the change, and the log would name one person in two ways.

### How an operator changes the provider

1. Update the server and the CLIs of all people first. An older CLI does not know the new way.
2. Register the clients at the new provider, and look up the id of each person there.
3. An admin, still signed in the old way, stores the new secret: `shipelle secrets set <server-app> login-client-secret --stage`.
4. In one change of the container app in Azure, set the `SHIPELLE_SERVER_LOGIN_*` variables and the ids in `SHIPELLE_SERVER_DEPLOYERS`.
5. Sign in, and run `shipelle check login`.
6. When all is well, remove the settings and secrets of the old provider, and its clients. Until then the way back is to undo step 4.

**Going back a version** to one from before this design needs the Clerk settings. That version does not know the general names, so without the Clerk ones nobody can sign in. An entry with an id then matches nobody: it lets in no one by mistake.

## When the provider is misconfigured

**The way back in is Azure, where the first admin is named too.** Whoever may change the container app corrects its settings there. Shipelle has no password, no emergency address and no switch that turns the check off.

| Mistake | What happens | The way out |
|---|---|---|
| A general setting is missing or cannot be read, such as the issuer without the CLI's client, an address as the id claim, or a wrong entry in the list | The server does not start, exits with code 2, and names the setting. Azure keeps the old revision serving, so **nobody is locked out** | Correct the setting in Azure |
| The provider does not answer, or its metadata names another issuer | The server starts, and logs at once what is wrong. Nobody can sign in, and everything else works | Wait, or correct the setting in Azure |
| The CLI's client is wrong | `shipelle login` fails with the provider's error. The dashboard works | Correct it in Azure |
| The dashboard's client or its secret is wrong | The dashboard fails. The CLI works, because its client has no secret | An admin sets the secret with the CLI and restarts the server |
| The ids in the list are wrong | Everyone is refused with their own id in the message and in the log | Correct the list in Azure, with the ids from the provider's directory |
| All of it is wrong | Nobody gets in | Undo the change in Azure. The old provider counts again while its settings and its clients are still there |

| Choice | Reason |
|---|---|
| No second way to sign in | It would be there every day for the one day that it is needed, and it would be the way that an attacker takes. Whoever may change the container app in Azure can already decide who is an admin, so this gives nobody a new right |
| The server stops for a setting that is wrong by itself, and not when the provider does not answer | The first is found before the old revision goes. In the second case a restart during a failure of the provider would also stop agents and pipelines |
| With only the Clerk names, the server starts with the same faults as today | Existing installs change nothing |
| The server makes the checks of `shipelle check login` at its start and writes the result in its log | That command needs someone who is signed in, and after such a mistake nobody is. The log is read with `az containerapp logs show` |
| An agent with the level `admin` that exists already goes on working. install.md does not advise making one for this | It is no weaker than before, but it would be a standing second way in |

Try a change in an environment that is not guarded first.

## What shipelle check login reports

It signs nobody in, as today. Every line says what was seen, and nothing that it could not see is called ready.

| Part | What it does | When it fails |
|---|---|---|
| `discovery` | Reads the metadata, compares the issuer, and looks for the endpoints that are needed | Exit 1 |
| `keys` | Reads the signing keys and finds one for RS256 | Exit 1 |
| `token` | Says how a call is checked: `userinfo`, which must refuse a call without a token, or `audience`, with the audience and the scope | Exit 1 when neither is possible |
| `device` | Starts a device sign-in with the CLI's client and its scopes, and leaves it unfinished. Without the endpoint it says `browser` | Exit 1 when the provider refuses the client |
| `dashboard` | Sends a made-up code. `invalid_grant` proves the secret, and `invalid_client` or `unauthorized_client` is a failure. Any other error proves nothing, and is shown as `unproved` with the provider's error code | Exit 1 only for the failure |
| `people` | Counts the entries with an id, and those that need `email_verified` | Never |
| `missing` | Names the parts that the provider lacks and that are not essential, each with what shipelle does instead: `revocation`, `device`, `impersonation: not stated` | Never |

- **With `--json`**, the fields of today stay as they are: `ok`, `issuer`, `client`, `keys`, `dashboard` and `env`. New ones are `token`, `people`, `missing` and `unproved`. `dashboard` can then also be `unproved`.
- **The text** begins `login: sign-in at <issuer> is ready for env <env>`, for Clerk too. When something is unproved, it ends by saying that only a real sign-in proves it.

| Choice | Reason |
|---|---|
| The same report for every provider, without its product name | One set of words to learn and to test. The issuer says which provider it is |
| `unproved` does not fail the command | Otherwise a provider that answers a made-up code in its own way could never pass. A script that wants certainty reads the field |
| No secret, token or device code is shown, and of an error only its code | The text of a provider's error can hold names of people |

### How install.md is arranged

Its sections keep their numbers. Section 5, "Clerk", becomes "The sign-in provider":

| Part | Holds |
|---|---|
| 5, the top | The list [What a provider must offer](#what-a-provider-must-offer), and what every operator keeps in the end: the issuer, two client ids, one secret and, where needed, the audience, the scope and the id claim |
| 5.1 Clerk | The steps of today, and its DNS records, which move here from section 6 |
| 5.2 Microsoft Entra | The steps [below](#the-steps-for-an-operator) |
| 5.3 Another provider | The table of settings with an empty column to fill in, and the trial sign-in that answers each question |
| 8, the settings | The general names. A note says that the Clerk names go on counting |
| 9 and 10 | The same for all: store `login-client-secret`, sign in, `shipelle check login` |
| 12, problems | The refusals of this document, each with its way out |
| 13, firewall | The hosts of the provider that the server must reach: those of its metadata, tokens, keys and, where used, userinfo |

**The reason:** the operator reads one part of section 5 and skips the others, and all that follows is the same for everyone. Section 4, "Entra", stays what it is: the application for private apps, which has nothing to do with signing in to shipelle.

## Microsoft Entra, worked through

Entra is the second provider because it differs most. All of this is from Microsoft's documents and from the public metadata of Entra, read on 2027-01-02.

| Needed | What Entra does | What follows |
|---|---|---|
| One issuer | With the tenant id in the address, the metadata names `https://login.microsoftonline.com/<tenant id>/v2.0`. With `organizations` it names the template `{tenantid}`, and with a domain name it names the tenant id | The issuer is configured with the tenant id. Anything else is refused by the comparison, as today |
| An access token that the server can check | For the usual four scopes, Entra gives a token for Microsoft Graph, which [may not be a JWT and must be treated as opaque](https://learn.microsoft.com/entra/identity-platform/userinfo) | The way of today cannot work. The operator registers an API for shipelle and sets `SHIPELLE_SERVER_LOGIN_AUDIENCE` and `SHIPELLE_SERVER_LOGIN_SCOPE` |
| The version of the token | A new registration gives version 1.0, with another issuer. `requestedAccessTokenVersion` 2 gives an `aud` that is the API's client id, and `azp` | The manifest of the API needs the value 2. Otherwise the server refuses the token for its issuer, and the message names this cause |
| One token for one API | A refresh that names several APIs [gives a token for the first](https://learn.microsoft.com/entra/identity-platform/v2-oauth2-auth-code-flow#refresh-the-access-token) | The clients send shipelle's scope first, also at a refresh, and ask for no other API |
| `email_verified` | It is not among the documented claims. `email` is "not guaranteed to be correct" | Every person is named by id, and the list is necessary |
| A fixed id | `sub` is different for each application. `oid` is the same in all, and never used again | `SHIPELLE_SERVER_LOGIN_ID_CLAIM` is `oid`. The operator finds it with `az ad user show --id <address> --query id` |
| Guests | `acct` is 1 for a guest, when it is asked for as an optional claim. `idp` differs from `iss` | The API asks for `acct` in its access tokens. Guests need a `guest:` entry |
| Accounts of programs | Every application in the tenant can have an `oid` too | They are refused, because only the two clients count and only ids in the list |
| Device sign-in | It is there, without `verification_uri_complete`. A refusal is `authorization_declined`, not `access_denied`. Microsoft [recommends blocking it wherever possible](https://learn.microsoft.com/entra/identity/conditional-access/concept-authentication-flows), and a tenant can do so | The CLI knows both words for a refusal. Where it is blocked, people use `shipelle login --browser` |
| The browser sign-in of the CLI | The port of `http://localhost` is ignored when the redirect address is compared | The CLI's client gets the redirect address `http://localhost/` |
| Revocation | There is no `revocation_endpoint`. "Revoke sessions" revokes a user's refresh tokens. An access token goes on until it ends, 60 to 90 minutes | The rule of 15 minutes. `shipelle logout` says what it cannot do, and a dashboard session ends after 12 hours |
| A changed password | It does not revoke the refresh tokens of a confidential client, by Microsoft's table | The dashboard session stays. To end it, the administrator uses "Revoke sessions" |
| Impersonation | No documented claim marks it, and `act` is not among them | See [Not verified](#not-verified) |
| Signing keys | RS256. Microsoft advises to read them again every 24 hours | The server reads them again after 24 hours, and not only when it meets an unknown key |
| PKCE | It is documented, but the metadata of version 2.0 does not say so | The dashboard uses it, as today. `shipelle check login` does not ask the metadata |

**Continuous access evaluation is not used.** With it Entra ends a token at once, but it makes tokens last up to 28 hours, and the service must take part in it. The rule of 15 minutes needs nothing of the kind.

### The steps for an operator

1. Register an application for the API, single tenant. Set `requestedAccessTokenVersion` to 2, add a scope such as `login`, and ask for the optional claim `acct` in the access token. Its client id is the audience, and `api://<client id>/login` the scope.
2. Register an application for the CLI, single tenant, that allows public client flows, with the redirect address `http://localhost/` for a desktop client. It gets no secret.
3. Register an application for the dashboard, single tenant, with the web redirect address `https://<domain>/` and a secret.
4. Give both clients the API's scope and the delegated permissions `openid`, `profile`, `email` and `offline_access`, and grant consent for the tenant.
5. Optional: turn on "Assignment required" for the API and assign the people to it. Entra then refuses everyone else before shipelle does.
6. Set the issuer, both client ids, the audience, the scope and `oid` on the server, and name each person with their `oid`.

**None of the three is the application of private apps** from section 4 of install.md. The server owns that one and changes its secret by itself, and all private apps sign people in with it.

## What fly.io has

On fly.io a person has an account, with a password or with Google or GitHub. An organization can [also require its members to sign in with Google Workspace or GitHub](https://fly.io/docs/security/sso/), and may turn on both. Its members are invited, and are a member or an admin. `fly auth login` opens the browser, and the CLI gets a token that fly.io made.

[SPEC.md](SPEC.md) has no row about this yet in "Fly.io is the reference". These go there, with the story that builds them:

| Fly.io | Shipelle | Why |
|---|---|---|
| A person has a fly.io account, and the organization's sign-in comes on top | There is no account of shipelle's. The provider of the environment is the only sign-in | Shipelle belongs to the organisation that runs it, which has accounts already |
| Google Workspace or GitHub | Any OpenID Connect provider that meets the list | Nobody runs a second provider for shipelle alone |
| Two providers can be on at once | One for each environment | The weaker one would decide how safe it is |
| Members are invited in the dashboard, by a command or by another admin | The operator names them in Azure, by id where the provider does not verify addresses | Nobody can give themselves a level through shipelle |
| With Google, the hosted domain decides who passes | The domain counts only for verified addresses. Otherwise the list does | Not every provider says that an address is verified |
| The CLI gets a token that fly.io made | The CLI holds the provider's own tokens, and the server checks them on each call | Shipelle has no store of sessions, and the provider can end a sign-in |
| `fly auth login` opens the browser, and `--code` completes a sign-in from another machine | `shipelle login` shows a code that works on any machine. `--browser` signs in on this one | It is the standard for devices, and needs nothing on the server |
| `fly auth login` also takes an email address and a password | It does not | Shipelle never sees a password |

## Not verified

| Point | Why it matters | Settled by |
|---|---|---|
| That `iat` in an access token of Entra is when the token was made, also after a refresh. Microsoft describes it as "when the authentication for this token occurred" | If it is the time of the first sign-in, every token is refused after 15 minutes. That is safe, but useless. The tenant would then set a token lifetime of 10 minutes for the API, which Entra allows, and the server would count from `exp` | Story 7, in a real tenant, before Entra is in install.md |
| That `acct` and `idp` are in the access token of a real guest, and what they are for a member from another tenant | It is how a guest is noticed | Story 7, with a guest |
| That no way exists in Entra for an administrator to act as another user without changing that user's credentials | The server would not notice it | Story 7, with Microsoft's documents and its support |
| What Entra answers to a made-up code: `invalid_grant`, or an error about the redirect address or the request | Whether `shipelle check login` can prove the dashboard's secret | Story 7. Until then it may say `unproved` |
| How long a refresh token of Entra is. The sealed cookie holds it, and a browser keeps at most 4096 bytes | With a longer one the dashboard sign-in fails. The server would then divide the session over several cookies | Story 7. Story 3 proves the division with a long token |
| How soon Entra refuses a refresh after "Revoke sessions" or after an account is disabled | It is added to the 15 minutes | Story 7, with a clock |
| Whether Entra limits how often a person may refresh | The CLI refreshes every 10 minutes while it is used | Story 7 |
| That the device sign-in works for a guest and with a scope of an API | Both are needed for the CLI | Story 7 |
| How providers other than Clerk and Entra behave | The list says what they need, and no name is promised | Whoever installs with one, with the trial sign-in of 5.3 |

## Decisions for the owner

| Decision | Recommendation | Otherwise |
|---|---|---|
| Must people be named by id when addresses are not verified? | Yes | A setting that trusts the provider's addresses. It is less work, and whoever edits profiles can become an admin |
| How long is a token believed? | 15 minutes | Until it ends, which is up to 90 minutes with Entra |
| May a guest be an admin? | No | Yes, when they are named by id |
| Do the Clerk names end? | Not now | A version is named after which only the general names count |

## The stories, in order

Each can be released alone, and an install with the Clerk names changes in none of them, except for the words of messages. Until story 7, install.md and the release notes say that only Clerk was tried. Each story updates [SPEC.md](SPEC.md), [settings.md](settings.md) and [install.md](install.md) for what it changes, and puts its rows on the list in SPEC.md.

The stand-in for the provider is `internal/clerkfake`, and `tests/e2e/fakeazure/clerk.go` for the whole system. Story 1 gives it a general name, and each story teaches it to behave as the provider that the story is about.

1. **The provider has general names.** The `LOGIN` settings, the secret, the CLI's variables, the rule that groups are not mixed, the exact issuer, the exit with code 2, the words without "Clerk", the reserved names, and the new order of install.md. Tokens are checked with userinfo, as today.
2. **A person is named by id.** The `#<id>` and `guest:` entries, the id claim, the refusal that shows the id, and the rule for an address that is not verified.
3. **A sign-in ends in time with any provider.** The 15 minutes for the general names, the refresh after 10 minutes with its lock, the end of the live stream, sign-out without revocation, the 12 hours, a long session over several cookies, the session key that depends on the issuer, and the signing keys read again after 24 hours.
4. **A token is made for shipelle.** The audience and the scope, in the server, in `GET /v1/auth/config` and in the CLI, and the check without userinfo.
5. **`shipelle check login` reports on any provider**, and the server writes the same report at its start.
6. **The CLI signs in with the browser.** `--browser`, and by itself when there is no device endpoint.
7. **Microsoft Entra is tried for real and comes into install.md.** In a real tenant a member, a guest, a revoked sign-in, both sign-ins of the CLI and the dashboard are tried, and the points under [Not verified](#not-verified) are settled. This document and its test are then removed, because SPEC.md holds what is true.

| Story | What a stand-in for the provider can prove |
|---|---|
| 1 | With only the Clerk names, every test of today passes unchanged. With one general name set, the Clerk ones are not read. Half a group ends with code 2. An issuer with a final slash signs in |
| 2 | The stand-in leaves out `email_verified`: an entry without an id is refused, and one with the right id gets in under the address of the entry. Another person with the same address is refused. A guest is refused without `guest:`, and a guest as admin stops the server. Without a list nobody gets in |
| 3 | The stand-in has no revocation endpoint and gives tokens of 90 minutes. After it revokes a refresh token, the next call after 15 minutes is refused, in the CLI and in the dashboard, with a clock that the test moves. Two commands at once refresh once. A cookie copied before sign-out is refused after 12 hours, also after a restart. A withdrawn signing key is refused. After a change of issuer with the same secret, no session is left |
| 4 | The stand-in gives opaque tokens for the usual scopes, and a JWT only for shipelle's scope. A token for another audience, another client or another issuer is refused, and so is an ID token. One with `act` is refused. Userinfo is never called |
| 5 | The stand-in lacks each part in turn and answers the made-up code in three ways. The report names each, exits as the table says, and shows no secret. A server that cannot reach the stand-in starts and logs it |
| 6 | The stand-in has no device endpoint: the CLI signs in over the loopback address. An answer with a wrong `state` is refused, and a machine without a browser gets the message and exit 1 |
| 7 | Nothing. It needs a real tenant |
