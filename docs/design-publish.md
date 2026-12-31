# Design: publishing a service without an Entra application of its own

**Nothing in this document is built.** It is there for the owner to decide on. [SPEC.md](SPEC.md) and [install.md](install.md) say how shipelle behaves.

**The recommendation:** the server signs short-lived tokens for apps, as fly.io does. Each environment then needs one more Entra application, once, and a published service needs none. A service that is published today goes on working unchanged, and moves over when its team wants to.

It was written from the code of 2026-12-31, from fly.io's pages [OpenID Connect](https://fly.io/docs/security/openid-connect/) and [Tokens](https://fly.io/docs/machines/api/tokens-resource/), and from Microsoft's documents, read on the same day. Nothing was tried against Azure: see [Not verified](#not-verified).

## How it works today

| Step | What happens | File |
|---|---|---|
| Publish | An app is a service when `SHIPELLE_SERVER_PUBLISHED_APPS` or `SHIPELLE_SERVER_DATA_APP` names it, or when its `deploy/app.toml` has `publish = true` with `access = "internal"`. A deploy writes that as the tag `Published` | `internal/appconfig/appconfig.go`, `internal/server/deploy.go`, `internal/server/services.go` |
| Audience | The server works the name out and looks nothing up in Entra: `api://<tenant id>/<prefix><app>`, with the prefix from `SHIPELLE_SERVER_SERVICE_AUDIENCE_PREFIX`. `SHIPELLE_SERVER_DATA_AUDIENCE` can replace it for the data service | `internal/server/services.go`, `internal/server/data.go` |
| Attach | `shipelle attach` writes the service, its address and its audience as tags on the calling app, and gives the app `<SERVICE>_URL` and `<SERVICE>_AUDIENCE`. The jobs of its schedules get the same | `internal/server/services.go`, `internal/server/data.go`, `internal/server/schedules.go` |
| Call | The app asks the identity endpoint of Container Apps for a token for that audience, as its own managed identity, and sends it to the service. Shipelle has no part in this call | `examples/data/main.go`, `examples/hello/main.go` |
| Check | The service checks the token against Entra's keys. Its `oid` is the calling app's principal id. The service then asks `GET /v1/data/attachments` which app that is and what it is attached to, with a token of its own for its own audience | `internal/server/services.go` |
| Proxy | `shipelle proxy` goes through the server, which sends its own token for the service's audience, and the app and the person in the headers `X-Shipelle-As-Principal` and `X-Shipelle-Person` | `internal/server/proxy.go` |

**The step that needs a person with rights in Entra** is one that no command does: for each service, someone registers a single-tenant application with the identifier `api://<tenant id>/<prefix><app>`. Until then Entra gives no token for that audience, so `shipelle attach` succeeds and every call fails. By default every user of a tenant may register an application. Where the tenant has turned that off, it takes the Entra role Application Developer or a higher one.

install.md does not mention two things about that application:

- **A service principal.** Entra needs one in the tenant to give a token for the application. The portal makes it with the application. Graph and Terraform need a second step.
- **The version of its tokens.** In a token of version 2.0 the audience is always the client id of the application, by Microsoft's documents. The server compares the audience with the identifier, so it refuses such a service at `GET /v1/data/attachments`.

## The ways compared

- **A. The server signs, as fly.io does.** An app asks the server for a token for the service, and the service checks it against keys that the server publishes.
- **B. One Entra application for all services.** Every service has the same audience.
- **C. The server makes the Entra application.** All stays as today, but the server registers the application of a service when it is published.

| Question | A. The server signs | B. One shared application | C. The server makes each application |
|---|---|---|---|
| What can a service tell about its caller? | The environment, the app, whether a schedule or `shipelle proxy` calls, and for a proxy the person. That the token was meant for this service | The principal id of the app, as today. **Not that the token was meant for this service** | As today: the principal id of the app, and that the token was meant for this service |
| What could a service that is taken over do with the tokens that it gets? | Nothing elsewhere: each is for that service alone, and ends after 10 minutes | **Call every other service as each app that has called it.** With the server's token, which it gets from `shipelle proxy`, it can put any app and any person in the two headers and be believed by every service | Nothing elsewhere: each is for that service alone. But they live longer: Azure caches them for around 24 hours |
| Which rights are needed? | None new in Azure for the server. A person registers one application for each environment, once | None for the server. A person registers one application, once | The Graph permission `Application.ReadWrite.OwnedBy` for the server, which an Entra administrator grants once. An environment with private apps already has it |
| What does a published service have to change? | It checks a second issuer and its keys, and asks about attachments with a token of the server instead of Entra's. Its audience stays, and so does the answer | Its audience, and so must every app that calls it | Nothing |
| What does the environment depend on? | The server, whenever an app needs a new token, and its signing key. Whoever has that key can be any app | Entra | Entra. Each service leaves an object in the tenant, and a policy of the tenant can refuse it |
| Does it work outside Entra? | Yes, as on fly.io: whoever trusts the issuer can check a token, such as another cloud | No | No |

**B is not safe** with the way that services trust the proxy today. It could be repaired with an app role for each service, but then someone has to assign each caller to each role in Entra, which is more work than the application that it saves.

**C is the least work**, and is the second choice. It ends the step for a person, and no service changes. It is not how fly.io does it, it lets the server make objects in the whole tenant, and it keeps tokens that Azure caches for around 24 hours and nobody can take back.

## The recommendation

**A, the way of fly.io.** Nothing in Azure speaks against it. Azure lacks one thing: on fly.io the platform itself answers inside the Machine, at the socket `/.fly/api`, and knows who asks. Container Apps has no such place for shipelle, so an app must prove to the server who it is. It does that with its managed identity, which is why one Entra application for each environment stays.

### How it works

1. **The server is an issuer.** Its address `https://<domain>` is the issuer. It publishes `/.well-known/openid-configuration` and `/.well-known/jwks`, as `https://oidc.fly.io/<org>` does. Both hold only public keys and need no sign-in.
2. **An app asks for a token** with `POST /v1/tokens/oidc` and the body `{"aud": "<audience>"}`. The path, the body and the answer, which is the bare token, are those of fly.io. It may name any audience, as there. The app needs no `X-Shipelle-Client`, as fly.io asks for no such header. Today `internal/server/clientmark.go` answers 403 to every call to `/v1` without that header, except `GET /v1/data/attachments`. This route becomes the second exception, for the same reason: the caller is an app with its own identity, not the CLI. The header gives no right, so nothing is lost. The two pages of the issuer are outside `/v1` and never needed it.
3. **It proves who it is** with a token of its own managed identity, for the audience `api://<tenant id>/<prefix><server-app>`. That is the one application. The server finds the app by the principal id, as it does for attachments today, and only among the apps and schedules that shipelle made. It takes no other proof: not a token that it signed itself, not an app token, and not a person's sign-in.
4. **The token** is signed with RS256, is valid for 10 minutes, and has the claims of fly.io where the server knows them.
5. **Each app is told where to ask.** A deploy gives every container app and its schedules `SHIPELLE_OIDC_URL`, the address of the server, which is also the issuer, and `SHIPELLE_OIDC_AUDIENCE`, the audience of the proof.
6. **Each app is told which service takes these tokens.** Beside `<SERVICE>_URL` and `<SERVICE>_AUDIENCE`, an attached app gets `<SERVICE>_ISSUER` (`DATA_ISSUER` for the data service), with the address of the server, when the service has `publish = "oidc"`. For any other service it is not set. `shipelle attach` and each deploy of the calling app look up what the service takes now, and set the variable or take it away, also for the schedules. The app decides for each service: with `<SERVICE>_ISSUER` it asks the server, without it Azure's identity endpoint. On a developer's machine there is no identity endpoint, and the app sends no token, as today.
7. **The audience of a service stays** `api://<tenant id>/<prefix><app>`, also when no application of that name exists. In a token that the server signs it is only a text, so the address and the audience that an app has stay right.

| Claim | Holds |
|---|---|
| `iss`, `aud`, `iat`, `nbf`, `exp`, `jti` | As on fly.io |
| `sub` | `<environment>:<app>:<part>`. The part is the name of the container app or of the job of a schedule, or `proxy` |
| `org_name`, `app_name`, `region` | The environment, the app and the Azure region |
| `app_id` | The principal id of the app, also when a schedule or the proxy calls. An app that is made again gets another. It is what `GET /v1/data/attachments` takes as `principal`, so the service asks about the same id as today |
| `person` | Only with `shipelle proxy`: who runs it |

**The one application must not be the one of private apps.** Whether a private app would accept a token for that application is not verified, and the server receives such a token from every app.

**The signing key** is made by the server and kept in its Key Vault, as SPEC.md plans for the key of health proofs. No shipelle command reads or sets it, not even for an admin. The server replaces it by itself. It publishes a new key before it signs with it, and an old one until its last token has ended.

**What gets worse.** The server becomes part of every call: when it is down for longer than a token lasts, apps cannot call services. Services already ask it about attachments, so this is not wholly new. Whoever takes the key can be any app until the key is replaced. Whoever takes over the server can already call every service as any app today, through the proxy's headers, but could then also reach what is outside the environment and trusts the issuer.

### The differences that are left from fly.io

These go on the list in SPEC.md, "Fly.io is the reference", with the story that builds them:

| Fly.io | Shipelle | Why |
|---|---|---|
| A Machine asks at the socket `/.fly/api` and needs no proof | An app asks its server over HTTPS, with a token of its managed identity. The operator registers one Entra application for each environment | Container Apps has no endpoint of shipelle's inside a replica |
| `sub` ends with the Machine, and the claims name the Machine, its version and the image | `sub` ends with the container app, the schedule or `proxy`. No claim names a replica, a revision or an image | The identity belongs to the app. Azure does not say which replica asks |
| The issuer is `https://oidc.fly.io/<org>`, and `org_id` and `org_name` name the organization | The issuer is the address of the server, `org_name` is the environment, and there is no `org_id` | Each environment has its own server and shares nothing with others |
| `fly proxy` goes through WireGuard, and the service gets no token from it | `shipelle proxy` sends a token with the app and, in the claim `person`, who runs it | The server is the only way in, and it records who came |
| Every Machine can ask | An app with `type = "sandbox"` cannot | A sandbox has the identities of its group, and none that names the app |

Publishing, attaching and the register are not on fly.io. SPEC.md already says so.

## How the services of today go on, and how each moves

**Nothing has to move.** `publish = true` keeps its meaning: Entra gives the tokens, and the service has an application of its own. The server answers such a service as before, and the proxy calls it as before.

A service says that it takes the tokens of the server with `publish = "oidc"` in its `deploy/app.toml`. The register shows which kind each service takes. Each service moves alone, in this order:

1. **The operator** registers the one application, once for the environment, and updates the server.
2. **The service** is deployed with a version that knows both ways, still with `publish = true`:
   - It accepts both issuers for its one audience: Entra's, and the server's with the server's keys. It takes the keys from the address that it is configured with, never from the token.
   - It accepts both kinds of call from `shipelle proxy`: Entra's token of the server with the two headers, and a token of the server with `person`.
   - It asks `GET /v1/data/attachments` with a token that the server signed for the service's own audience, which it gets from `POST /v1/tokens/oidc` like any app. Until now that token came from Entra, for the application that step 6 deletes.
3. **The service** is deployed again with `publish = "oidc"` and nothing else changed. From then on the proxy sends it a token that the server signed, without the two headers. This is a deploy of its own because a deploy that fails goes back to the revision before it, but the app keeps the new tags. That revision must therefore know both ways already.
4. **Each app that calls it** gets a version that looks at `<SERVICE>_ISSUER`. The deploy sets the variable, and the app then asks the server instead of Azure's identity endpoint. The address and audience of the service stay the same, so nobody attaches again. An app that is not deployed goes on with Entra's tokens.
5. **The service** logs which issuer its callers use. When none used Entra's for a time that covers its rarest schedule, a new version stops accepting Entra's tokens and the two headers.
6. **Someone with rights in Entra** deletes the application of the service, when the service no longer asks Entra for a token, also not for its question about attachments. From then on only the server's tokens work.

**The way back**, until step 6, is the same way in the other direction. The old version of the service alone is not enough: with `publish = "oidc"` the proxy would go on sending it tokens that it refuses.

1. If step 5 is done, the service first gets the version of step 3 again, which accepts both.
2. The service is deployed with that version and `publish = true`. From then on the proxy sends Entra's token and the two headers again.
3. Each app that calls it is deployed again. That takes `<SERVICE>_ISSUER` away, and the app asks Azure's identity endpoint again.
4. When its log shows no caller with a token of the server, the service gets its old version, with `publish = true`. That version asks about attachments with Entra's token again.

After step 6 someone must first register the application again.

A new service starts with `publish = "oidc"` and never has an application. The data service moves in the same way. It says `publish = "oidc"` too, although a setting of the server names it, and like every app with `publish` it then needs `access = "internal"`.

## What it means for the access limit

The limit is described in [design-app-limits.md](design-app-limits.md).

| Point | What changes |
|---|---|
| Publishing an app inside | Someone who is limited can do it from start to end. Today it also needs the Entra application |
| Attaching | Nothing. The app and the service must both be inside |
| Asking for a token without being attached | **Stays open**, as today. Any app can get a token for any service, and the service must ask what the app is attached to. The server could now refuse the token: see [Decisions for the owner](#decisions-for-the-owner) |
| The new route `POST /v1/tokens/oidc` | No entry of the list may call it, limited or not. Only the identity of an app may, and it sends no `X-Shipelle-Client`. It needs a row in the table of routes of that design |
| Running code as an app inside | Whoever may deploy or exec can get tokens as that app, as today. The proof itself, which Azure gives, can be copied out and used until it ends, which may be a day, also after a limit is narrowed. Destroying the app ends it at once, because the server no longer finds the app |
| Trust outside shipelle | When an operator lets another cloud or an Entra application trust the issuer, that gives an app rights which no limit shows. The trust must name the app in `sub`. One that checks only the issuer and the audience lets in every app of the environment |

## What it means for shipelle proxy

- **The command does not change**, and neither do its checks: the person may deploy the app, and a limited one calls only a service that is inside or that the app is attached to.
- **For a service with `publish = "oidc"`** the server signs a token for that service, with the app in `sub` and `app_id` and the person in `person`. Once it has moved, the service has one check for all its callers, and need not trust headers.
- **For any other service** the server sends its own Entra token and the two headers, as today. What decides is `publish` as last deployed, not the version of the service, so a service that goes back must also go back to `publish = true`. So the server needs no Entra token for a service that has moved, and the service no application.
- **For a limited caller** the server still follows no redirect.
- **The service still sees the address of the person**, now in the token. It must not log the token.

## Not verified

| Point | Why it matters | Settled by |
|---|---|---|
| That Azure's identity endpoint gives a container app and a job a token for the server's audience with nothing assigned. Microsoft documents that Entra gives such tokens unless the application requires assignment, and the services of today depend on it | It is the proof that an app gives | Story 2, in a real environment, with an app and with a schedule |
| How long such a token is valid. Microsoft says that Azure caches the tokens of managed identities for around 24 hours and that they cannot be renewed earlier, but not how long each is valid | It is how long a copied proof works | Story 2: read `exp` in a real token |
| Whether a private app accepts a token for the application that private apps share | If it does not, that application could serve for the proof too | The last story of the access limit, which asks the same. This design does not depend on it |
| Whether an app reaches `https://<domain>` from inside the environment in every layout, also behind the firewall of [install.md](install.md#13-behind-a-firewall) | Without it an app gets no token. A service that asks about attachments already needs the same way | Story 2, in both layouts |
| How many tokens the server can give before Azure limits its reading. Finding an app means listing the apps and jobs, and Azure limits reads for each identity | Many apps that ask at once could be refused | Story 2: measure it, and keep the list for a short time if needed |
| Which libraries that services use accept two issuers for one audience | A service may need code of its own for step 2 of its move | Story 5, with an example, and then each team |
| That Entra accepts the server as issuer of a federated credential, and that other clouds do. They need to read the two pages from the internet | It is the use that fly.io describes, but publishing does not need it | Whoever wants it first, by trying it. Not promised until then |
| For way C: whether `Application.ReadWrite.OwnedBy` is enough to make the service principal as well, which limits of Entra count for a managed identity, and whether an identifier is free again as soon as its application is deleted | Only if the owner chooses C | A trial in a test tenant before C is planned |

## Decisions for the owner

| Decision | Recommendation | Otherwise |
|---|---|---|
| Which way is built? | A, the way of fly.io | C, which is less work and changes no service, but is not as fly.io does it |
| May an app get a token for a service that it is not attached to? | Yes, as on fly.io, where an app may name any audience. The service checks | The server refuses it. That closes a way out of the access limit, and is one more difference for the list |
| Where is the signing key? | As a secret in the server's Key Vault, like the key of health proofs. It needs no new right | As a key that never leaves Key Vault. That is safer, but it needs a new right for the server and a call to Key Vault for each token |
| Who registers the one application? | The operator, once, with the steps in install.md | The server, where it has the Graph permission. That is one more thing that it makes in the tenant |
| Does the old way end? | Not now. Decide it when every service of the known environments has moved | A version is named after which `publish = true` means the server's tokens |

## The stories, in order

Each can be released alone. Until story 6 the documents say that `publish = "oidc"` is new, and that a service which must not fail stays as it is. Each story updates [SPEC.md](SPEC.md), [settings.md](settings.md) and [install.md](install.md) for what it changes.

1. **The server is an issuer.** It makes the signing key, keeps it where no command reads it, replaces it by itself, and publishes the two pages. Nothing uses them yet.
2. **An app gets a token.** `POST /v1/tokens/oidc`, the proof with the managed identity, the claims, and the two variables `SHIPELLE_OIDC_URL` and `SHIPELLE_OIDC_AUDIENCE` for apps and schedules. `internal/server/clientmark.go` lets the route through without `X-Shipelle-Client`, and settings.md and `shipelle help deploy` name it beside the exception of today. install.md gets the one application, with its service principal and the version of its tokens. The first three differences and the one about sandboxes go on the list in SPEC.md. Without the application only this route is off, and the server says so at its start.
3. **A service asks about its callers with a token of the server.** `GET /v1/data/attachments` also takes a token that the server signed, when the app in it is the service itself and the audience is its own. Entra's token goes on working there.
4. **A service is published without an application.** `publish = "oidc"`, which is refused while the server gives no tokens, the kind of token in the register, `<SERVICE>_ISSUER` from `shipelle attach` and from each deploy of a calling app, and `shipelle proxy` with a signed token. The difference about the proxy goes on the list.
5. **The examples and the help show it.** `examples/data` and `examples/hello` ask the server when `DATA_ISSUER` is set, and Azure's identity endpoint when it is not. A new small example is a service that knows both ways and asks about attachments with a token of the server. `shipelle help services` says how to move and how to go back.
6. **It is proved, and becomes the usual way.** In a real environment one new service, one that moves with its callers and goes back, a schedule and `shipelle proxy` are tried, and what is still open under [Not verified](#not-verified) is settled, except for way C. Only then does install.md no longer ask for an application for each new service. This document and its test are then removed, because SPEC.md holds what is true.
