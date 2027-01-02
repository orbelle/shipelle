# Shipelle

Shipelle gives a team the fly.io experience on its own Azure subscriptions. A developer pushes an image and runs shipelle deploy; nobody needs to know Azure.

It is an independent product. It is not tied to one organisation, and this repository holds no organisation's name, domain, subscription or resource, in code, tests, examples or documents. Such values belong to whoever installs it.

This document is the only statement of how Shipelle behaves. Where the code, help or another document disagrees with it, one of them is a fault to be settled, not a choice.

## Parts

| Part | Does | Does not |
|---|---|---|
| CLI, shipelle | Everything a developer or agent does | Hold an Azure credential, or call Azure |
| Server, shipelle-server | Acts on Azure for one environment, as its own managed identity; serves the dashboard and the CLI | Create environments, networks or its own rights |
| Install guide, docs/install.md | Names every resource, right, record and setting an environment needs, and how to check them | Assume a tool, or an organisation |

- The image is the release. One image holds the server, the dashboard and the CLI for every platform.
- An operator, or their agent, installs an environment from the install guide and an image digest. Nothing outside this repository is needed. The infrastructure code is the operator's own.
- What an environment leaves out, such as databases or storage, turns off only the commands that need it.

## Environments

- An environment is one subscription, one Container Apps environment and one server. Environments share nothing but the image.
- The CLI knows any number of environments by name, each as a server address. --env picks one; one is the default. No environment name is built in.
- The server says which environment it is. The CLI refuses a server whose answer differs from the name it was asked for.
- Each environment has its own sign-in instance, and the CLI keeps one sign-in for each.
- An app is the same in every environment: one deploy/app.toml, with [env.NAME] for what differs. The same image digest moves from one environment to the next.
- An environment may be guarded. Except in an emergency, a guarded environment takes a deploy only of an image digest already healthy in the environment before it, approved by a person other than the one who asked. Production is guarded. [Guarded environments](#guarded-environments) says how.

## Guarded environments

Guarded environments are not finished. Make no environment a guarded one yet. This section says how they will behave.

So far the server of an environment makes proofs, and a guarded server checks them and turns a deploy into a request. Nothing can approve a request yet, and there is no emergency deploy, so a guarded environment now takes no deploy at all. It fails closed.

- shipelle prove gives the proof of an app, for a guarded environment that it names. It refuses an app that is not healthy, that is stopped, that runs another digest than the one asked for, whose traffic is divided between two releases, or that runs as a sandbox, and says why.
- An app that runs its image by tag gets no proof yet, because the tag may have moved. An environment that is not guarded deploys the tag, so the refusal names the way: shipelle releases rollback, with the version that serves, runs the same release by its digest.
- shipelle proof-key shows an admin the public key, and shipelle proof-key replace has the server make another.

- An operator makes an environment guarded in Azure, not through shipelle, by giving its server the name and the public key of the environment before it, in the settings SHIPELLE_SERVER_ENV_BEFORE and SHIPELLE_SERVER_ENV_BEFORE_KEY. No shipelle command changes either. One of the two is enough to guard it.
- A guarded server takes no deploy of an app, except in an emergency, while the environment before it, its public key or the people of the guarded environment (SHIPELLE_SERVER_DEPLOYERS) are not named. It says what is missing. A setting that it cannot read stops its start.
- The servers never call each other. The CLI carries what one says to the other.
- The guard is on each deploy of an app: its image digest and its deploy/app.toml, also when the image stays the same. A change that keeps the image and does not come with deploy/app.toml, such as a secret or a scale, needs no approval. Nor does putting back a release that was healthy in the guarded environment itself. [What needs a request](#what-needs-a-request) lists both.
- shipelle release is not guarded. It changes the server, which keeps the guard, and only an admin may run it.

### What needs a request

| Change | Needs a request | Routes |
|---|---|---|
| shipelle deploy of a container app: its first deploy, another image, or the same image with another deploy/app.toml. Everything in that file comes with it, such as access from private to public, the identities that the app names, its vars, ports, size, volumes and schedules | Yes | `POST /v1/apps/{app}/deploy` |
| A part of the traffic for a new release: shipelle deploy --canary | Refused. A guarded environment takes no canary | `POST /v1/apps/{app}/canary` |
| A release that is put back: shipelle releases rollback, and the roll back of a deploy that is not healthy | No, when it was healthy in this environment. Otherwise refused | `POST /v1/apps/{app}/releases/{version}/rollback`, `POST /v1/apps/{app}/rollback` |
| A secret, and who may read it | No | `PUT /v1/apps/{app}/secrets/{name}`, `DELETE /v1/apps/{app}/secrets/{name}`, `POST /v1/apps/{app}/secrets/sync`, `POST /v1/apps/{app}/secrets/deploy`, `PUT /v1/apps/{app}/secrets-access`, `PUT /v1/secrets/{name}`, `DELETE /v1/secrets/{name}`, `POST /v1/secrets/deploy`, `PUT /v1/secrets-access`, `POST /apps/{app}/secrets-access`, `POST /settings/global-access` |
| A scale, a restart, a stop, a start and a destroy, also in the dashboard, and a stop and a start with a start-stop token | No | `POST /v1/apps/{app}/scale`, `POST /v1/apps/{app}/restart`, `POST /v1/apps/{app}/stop`, `POST /v1/apps/{app}/start`, `DELETE /v1/apps/{app}`, `POST /apps/{app}/{action}` |
| exec | No | `GET /v1/apps/{app}/exec`, `POST /v1/apps/{app}/exec` |
| A database: to create, delete, attach and detach one, and its users | No | `POST /v1/databases/{db}`, `DELETE /v1/databases/{db}`, `POST /v1/databases/{db}/attach`, `POST /v1/databases/{db}/detach`, `POST /v1/databases/{db}/users`, `PUT /v1/databases/{db}/users/{who}`, `DELETE /v1/databases/{db}/users/{who}` |
| A service or a data set: to attach, detach and call one | No | `POST /v1/services/{service}/attach`, `POST /v1/services/{service}/detach`, `POST /v1/data/{dataset}/attach`, `POST /v1/data/{dataset}/detach`, `/v1/proxy/{service}/{app}/{path...}` |
| A bucket, a volume and Redis | No | `POST /v1/storage/{bucket}`, `DELETE /v1/storage/{bucket}`, `POST /v1/apps/{app}/volumes`, `DELETE /v1/apps/{app}/volumes/{volume}`, `POST /v1/apps/{app}/redis`, `DELETE /v1/apps/{app}/redis` |
| A domain | No | `POST /v1/apps/{app}/certs/{domain}`, `DELETE /v1/apps/{app}/certs/{domain}`, `POST /v1/domains/sync` |
| Images in the registry, app tokens and proofs: none of them changes what an app runs | No | `POST /v1/apps/{app}/create`, `POST /v1/registry/token`, `POST /v1/apps/{app}/images/prune`, `POST /v1/apps/{app}/tokens`, `DELETE /v1/apps/{app}/tokens/{id}`, `POST /v1/apps/{app}/proof`, `POST /v1/proof-key/replace` |
| The server itself: shipelle release, the tests and the check of the sign-in, and the sign-in and settings of the dashboard | No | `POST /v1/release`, `POST /v1/tests/{test}/start`, `POST /v1/checks/login`, `POST /logout`, `POST /refresh`, `POST /settings/user`, `POST /settings/company` |

- A guarded environment takes no deploy with the type sandbox. Azure does not say whether the program in a sandbox is healthy, so there is no proof for one. A sandbox that is there already stays, and a release of it that came up can be put back.
- A release was healthy here when Azure says so of its revision. A release whose revision Azure no longer keeps needs a new deploy. The release that is put back runs the digest that the server recorded for it, and without one it is refused.
- An app that was deployed before its environment was guarded may still run its image by tag. When the tag moves, Azure runs the other image once it starts a replica, and shipelle does not see that. So before an environment is guarded, each such app is pinned: shipelle releases rollback, with the version that serves, runs the same release by its digest.

### The proof that a digest was healthy

| Question | Answer |
|---|---|
| What is the evidence? | A health proof: a signed statement that names the environment that made it, the guarded environment it is for, the app, the image digest, the revision, when it was made and when it ends. It holds no secret |
| Who makes it? | The server of the environment before the guarded one, when a person who may deploy there, or the app's deploy token, asks. It makes one only while the app's serving revision runs that digest and is healthy, and it records who asked |
| What signs it? | A private key that this server makes and keeps in its own Key Vault. No shipelle command reads or sets the key, not even for an admin. An admin may have the server replace it. Commands show only the public key |
| How is it verified? | The guarded server checks the signature with the public key the operator gave it, and that the proof names the environment before it, itself, the app and the digest, and has not ended. It checks when the deploy is requested and again when it is approved |
| When does it end? | 24 hours after it was made, or at once when the operator takes its public key from the guarded server. While the digest is still healthy, a new proof can be made |

- A server that is guarded finds the digest of a tag first, and the app runs that digest. A tag that moves later changes nothing.
- The image is copied to the guarded environment's registry with its digest unchanged. The guarded server refuses a digest that its own registry does not hold.
- A proof says what was true when it was made. If the digest fails in the earlier environment afterwards, the guarded server does not learn of it, which is why a proof is short-lived.
- Whoever administers the earlier environment in Azure can reach its key. The guard trusts them for the proof, and still needs the approval.

### The approval

- **Request.** shipelle deploy to a guarded environment makes a request instead of a deploy. The CLI gets the proof from the environment before it with the sign-in it keeps there and never with the token of a pipeline, or reads it from the file --proof names, so a pipeline with a token for each environment can fetch it in an earlier step with shipelle prove. The command asks nothing and does not wait: it prints the request's ID, digest and end, with --json too, says that nothing is deployed yet, and exits 0. Without a valid proof it exits 1 and makes no request.
- **Who may ask.** A person who may deploy in the guarded environment, or the app's deploy token. A token's request counts as asked by the person who made the token.
- **Who may approve.** Any other person named as a deployer or an admin of the guarded environment. The server refuses the person who asked, whatever their level, and refuses a token and an agent.
- **How.** shipelle requests lists the open requests, and shows for one the digest, who asked, the proof and what changes in deploy/app.toml from that of the release that serves. A reader may run it. Where the file repeats the value of a secret of the app, the name of the secret is shown in its place. shipelle approve ID, or shipelle refuse ID, answers it without a prompt. The person who asked may only refuse.
- **What follows.** Approving deploys exactly the digest and the deploy/app.toml of the request, then waits for health and puts the last healthy revision back as any deploy does. An approval is used once: a deploy that fails needs a new request.
- **When a request ends.** When it is answered, when its proof ends, when a newer request or an emergency deploy for the same app takes its place, or when the app is destroyed. It outlives a restart of the server.
- **What is recorded.** For a request: who asked, the token if there was one, when, the app, the digest, the SHA-256 of deploy/app.toml, and the proof's environment, revision and times. A request that is refused is recorded in the same way, with the reason. For an answer: the request's ID, who answered, when, whether they approved or refused, and for an approval the new and the previous revision. A refused attempt to approve is recorded with its reason.

### An emergency

- The guard can be passed, for one deploy of one app at a time. It is never switched off through shipelle.
- Only a person named as an admin of the guarded environment may pass it, alone, without a proof or an approval. The server refuses everyone else, a token and an agent.
- The admin runs shipelle deploy with --emergency and --reason TEXT. There is no prompt, and without a reason the command is refused. The image is still named by a digest or tag in the environment's own registry, and the deploy still waits for health and puts the last healthy revision back.
- The server records who did it, when, the app, the digest, the SHA-256 of deploy/app.toml, the reason as it was written, that there was no proof and no approval, and the new and the previous revision. It records the attempt before it changes anything, and deploys nothing if it cannot.
- shipelle status and the dashboard show that the app runs an emergency deploy, by whom and why, until an approved deploy takes its place.

## Fly.io is the reference

Shipelle does what fly.io does, under the same names, unless this list says otherwise. A difference not on this list is a fault.

| Fly.io | Shipelle | Why |
|---|---|---|
| Machines, and the Machines API | Container Apps revisions and replicas | The platform |
| Many regions, anycast | One region for each environment | One Container Apps environment is in one region |
| Public by default when a service is declared | Private, behind the organisation's sign-in, unless the app says public or internal | The apps are a company's own |
| WireGuard to the private network | Through the server: exec, proxy, db connect | The server is the only way in, and it records who came |
| Volumes belong to one machine | Volumes are shared by an app's replicas | Azure Files |
| Secrets are write-only | A person who may deploy may read them, except the server's own, and each read is recorded; agents see them masked | Teams hand secrets between stores and people |
| Remote builders | The developer or pipeline builds and pushes | Not decided against; later |
| A Managed Postgres backup is restored by command into a new cluster | shipelle db backup list shows the times a database can be restored to; the operator restores it in Azure | Azure restores the whole server, as a new one that costs money, and the server has no right to create one |
| An app that is destroyed leaves its user in the Postgres cluster | shipelle destroy removes the Postgres role of the app, and shipelle db attach replaces one that an old app left. Databases and tables stay | In Azure the role belongs to the identity of the app, which goes with it, so nobody can sign in with it again |
| fly mpg databases delete asks to confirm | shipelle db delete asks for the name of the database, or takes it with --confirm | All commands of shipelle that remove something ask alike |
| Tigris object storage | Azure Blob storage | The platform |
| The keys that fly storage create sets have no end | The key of a bucket is valid for a year, and the server replaces it by itself in a new revision of the app | A key in Azure that can be ended for one bucket is a signature with an end. Nobody has to think of it here either |
| Scheduled Machines, that start hourly, daily, weekly or monthly | [[schedules]] in deploy/app.toml, with a cron schedule, that shipelle deploy sets up as Azure jobs | The platform, and the file says all of the app |
| Upstash Redis, one for each fly redis create | One Redis for each environment, which the operator runs. shipelle redis attach gives an app a credential of its own, for keys that start with its name | Shipelle makes no Redis |
| fly tokens create deploy makes a token that reads the logs of its app by default, and fly tokens attenuate narrows it | A deploy token reads the logs of its own app only when that is chosen as it is created, with shipelle tokens create --logs. Any other deploy token is refused them | A log can hold data of customers |
| No fly tokens create command makes a token that only starts and stops several named apps. fly tokens create org makes one for every app of an organization, and fly tokens attenuate narrows it with a file of caveats, which can name apps and the actions allowed on each, control (to start and stop) among them | shipelle tokens create APP [APP...] --scope start-stop makes one in a single command. The server keeps its apps, so shipelle tokens list shows them, and shipelle destroy takes one off | A token of shipelle is a random value whose rights the server keeps, not one that its holder can narrow, and no token of shipelle reaches every app |
| The platform limits the Machines of an organization, and refuses one more | The operator may limit the container apps of an environment, and the cpu, memory and replicas of one, each with a setting of the server. Without the settings nothing is limited | The operator runs the platform and pays for it, and Azure scales the replicas of an app by itself |
| fly image show --json gives the tag and the digest of an app's image as fields, and fly status is about its health | shipelle status --json and shipelle apps --json give them, as tag and digest, beside image | Callers already read the running image from these two commands, and image holds the digest only while an entry is limited to named apps, so they need fields that stay the same |
| Managed Postgres, Upstash Redis and Tigris buckets each have pages of their own in the dashboard, where they are also made, sized and removed | One read-only page, Data sources, lists the Postgres databases, the Redis, the buckets and the data sets together, with the apps attached to each and whether it answers. The page of an app names its own | An app only sees its data sources through shipelle. The operator makes and sizes the servers, and the commands attach an app and detach it |

In Shipelle and not in fly.io: the register of internal APIs, attach, data sets, tokens that may only write secrets, tokens that may only start and stop named apps, marking a secret as operator only, removing old images, agents that sign in under their own name with a level, limiting an entry to named apps, shared images, and guarded environments with their proofs, requests, approvals and emergency deploys.

## Apps

- shipelle deploy creates or updates the app, waits for the new revision to be healthy, and otherwise puts the last healthy revision back and says so.
- shipelle deploy --canary gives a new release a share of the traffic once it is healthy, and the earlier release the rest, as the canary strategy of fly deploy does. When it has stayed healthy for the time given, it gets all traffic. When it becomes unhealthy, the earlier release gets all traffic again and the command exits 1. Health is the only measure, not the errors that the release answers with. The port, access, tags and schedules of the app change only when the new release gets all traffic, so a deploy that changes the port takes no canary. A sandbox has no traffic to share and is refused.
- An app has secrets, databases, Redis, volumes, object storage, extra internal ports, a release command and scaling, also by the requests that one replica takes at once, each through the CLI, with no infrastructure change.
- A deploy gives an app every secret that is stored for it, or fails with the name of the one that it cannot read. A secret that deploy/app.toml declares is read by its name, also when the Key Vault does not list it yet, and the deploy is refused with its name when it is not set. A secret that the Key Vault lists but does not give is read again for a short time first. One that was removed is left out, also while the Key Vault still lists it. The answer names the secrets that the app was given, and no value.
- shipelle secrets set reports success only when a deploy that starts after it gives the app the secret. When the server cannot be sure of that in time, the command says so and what to do, and exits 1.
- The key of a bucket is renewed by itself, 30 days before it ends, in a new revision of its app. The old key ends only after that revision serves. When the revision does not become healthy, the old one and its key stay, and it is tried again a day later. An app that is stopped, protected or being deployed is not disturbed: its key is kept working, and it gets a new one after its next start or deploy. shipelle storage list shows until when each key is valid and what a renewal waits for. shipelle storage create, run again, ends every old key at once.
- shipelle images prune removes old images of an app from the registry. It keeps the newest, as many as asked, every image that an app of the environment runs and every image named to be kept, and with --dry-run it only shows what it would remove. The server removes them; the sign-in that pushes images cannot delete.
- The page of an app that runs as a container app shows its load of the last hour to everyone who may read: requests, errors, response time, CPU, memory and replicas, as Azure measures them. When Azure does not give them, the rest of the page is shown and says that the metrics are missing.
- The dashboard has a page Data sources beside Apps. It lists each Postgres database, the Redis, each bucket and each data set of the environment, with its kind, whether it answers and the apps that are attached to it. It says so when the environment has none of a kind, and when a kind cannot be read. The page of an app names the data sources that it is attached to. Neither page changes a data source or shows a password, a key or an address of one.
- The operator can limit the cpu and memory of one replica, the most replicas of one app, and the number of container apps that shipelle makes. A deploy, scale, rollback or release that is put back that would go above a limit is refused before anything changes, and the answer names the setting, its value and how much is used. An app that is above a limit set later keeps running, and can always be stopped, destroyed and made smaller. Two deploys at once do not get past the number. shipelle env shows the limits that are set.
- An app may run as an identity the operator has allowed by name.
- An app may run commands on a schedule, which its deploy/app.toml names with a cron schedule in UTC. shipelle deploy makes an Azure job for each, which runs the command in the app's image with its variables, secrets, volumes and size. A schedule that cannot be read is refused with the reason, and nothing is changed.
- Azure gives no job the identity of an app, so each schedule has an identity of its own beside the named ones of the app. Shipelle gives it the access that the app has through shipelle, to databases, data sets and services, and never more. What is attached later reaches it, and what is detached is taken from it. An app that is made again under its name is another app: its schedules get no right of the old one. An Azure role that someone gave by hand to the app's own identity does not reach it: for that the app names an identity that the operator allows.
- A schedule that is taken out of deploy/app.toml goes with the next deploy, and every schedule of an app goes with its destroy: its access, its identity and its job. When shipelle cannot set up or remove a schedule, or give or take its access, the command says so and fails.
- shipelle runs shows the runs of an app's schedules: when each ran, its result and its output. A run is not tried again, and one of more than an hour is ended. Stop does not stop the schedules.
- When the operator names the environment's Azure sandbox groups, shipelle apps and the dashboard show their sandboxes. One list has every app, with its type, container or sandbox. Sandboxes that shipelle did not deploy are in a table of their own. A group that cannot be read is named with the reason. Shipelle changes no sandbox that it did not deploy.
- An app is a container app, or an Azure sandbox when its deploy/app.toml has the type sandbox. One image and one file serve both.
- A sandbox takes from the file its image, size, vars, secrets and tags. A setting that only a container app has is refused by name, and nothing is changed.
- shipelle deploy runs a sandbox from the image's digest in the first sandbox group that the operator names, and ends well only when Azure says that the sandbox is running. The old sandbox is removed after that. A new one that does not come up is removed, and the old one stays.
- A deploy of a sandbox goes on only with a revision of its own app. The revision of any other app is refused, and the answer does not say whether it exists or whose it is.
- The operator can limit the number of sandboxes in that group, and the cpu and memory of one. shipelle deploy refuses a sandbox above a limit and names the setting. An app that already runs as a sandbox can be deployed again when the number is reached.
- Running is Azure's word for the sandbox, not for the program in it: a program that has ended leaves the sandbox running.
- Azure gives the kernel of a sandbox, and shipelle cannot change it. Landlock was not there when it was tried in a sandbox in australiaeast on 2026-12-30. Processes that run as the same user in one sandbox are taken as able to read each other's environment. shipelle help deploy says so.
- A sandbox is never suspended or deleted by Azure's idle rules, unless the file asks for a suspend after a time. Its memory is then kept, and its program goes on from there when it is started again.
- When Azure refuses a request for a sandbox, the error has the status, the error code and the names of the refused fields, and no text beside them. A code or name that contains the value of a secret of the app is left out, and so is one of more than 128 characters or with a character other than a letter, a digit or one of _ . $ ' [ ] -. shipelle deploy also leaves out one that contains the value of a variable.
- shipelle status, exec, stop, start and destroy work on an app that runs as a sandbox as on any other app, with the same levels and the same record of who did it. The dashboard shows its state, and stops and starts it.
- Stop keeps the sandbox, and it stays listed as stopped. Destroy leaves nothing of it: the sandbox, its snapshots and the disk images made for it are removed.
- exec runs one command in a sandbox. It opens no shell there, and shipelle logs does not show what the program printed: Azure gives both only over connections whose messages it does not document. The commands say so.
- scale, restart and every other command for something that a sandbox does not have are refused with the reason, and nothing is changed.
- shipelle certs add gives an app a domain of its own, as fly certs does. The environment makes and renews its certificate, and the domain stays when the app is deployed again. While the DNS records are missing, the command prints them and changes nothing: shipelle makes no DNS record. On a private app, sign-in works at that domain.
- shipelle certs remove takes the domain off again, with the certificate that shipelle made and the sign-in address, and nothing else. shipelle destroy does the same for the domains of the app.
- shipelle releases lists the releases of an app, newest first, as fly releases does: the version, the image and its digest, when, who deployed it and the state, and which one serves. A deploy that was rolled back is shown as failed. The server records each deploy as it makes it, for a container app and a sandbox alike, with its deploy/app.toml, and keeps the newest.
- shipelle releases rollback puts an earlier release back by its version, as a new release: the same image and deploy/app.toml, with the present secrets, which the output says. The release that serves is not touched until the other is healthy, and goes on serving when it does not become healthy. The schedules of the app follow when the traffic does. A version that is not in the list, or whose configuration the server does not keep, is refused and nothing is changed. Data is not put back.
- shipelle db delete deletes a database that shipelle created and that no app and no schedule uses, as fly mpg databases delete does. One in use is refused with the name of each app and schedule, and nothing forces it. The prompt says who else has a role on it or an open connection, that shipelle cannot bring it back, and that Azure can only restore the whole server. Only an admin may do it.

## Access

- People sign in with the environment's sign-in instance, and only with a verified address in the operator's domain.
- An operator may name the people of an environment in Azure, each as a reader, a deployer or an admin. A reader changes nothing and reads no secret value, a deployer runs the apps, and an admin also releases the server and deletes databases. Everyone else is refused. While no one is named, everyone who signs in may do all of it.
- An operator may limit a reader or a deployer, a person or an agent, to named apps, in the same list. So far a limited one may run `shipelle env`, `shipelle check login` and `shipelle settings`, see every app in the list and the names of the global secrets, and read of the named apps what its level allows: the status and logs, the runs of schedules, the releases, the secrets, the volumes and the buckets. A limited deployer also creates, scales, restarts, stops, starts and destroys the named apps, removes their old images, and changes their secrets, the access of these, their domains, volumes, buckets and Redis. It deploys the named apps, as a container app or a sandbox and also with `--canary`, creates one that does not exist yet, puts an earlier release or revision of them back, and runs commands in them with `shipelle exec`. Such a deploy, and a release that is put back, may only run an image of the app's own registry repository or one that the operator shares, and may only name identities that the app already has: someone without a limit deploys a new identity once, and the app keeps it. Anything else is refused, the refusal names the setting, and nothing changes. `shipelle exec` in a container app is refused while the code of the app can still use the identity that Azure pulls images with, and the answer says what to do. With `shipelle auth docker` it gets one sign-in that pushes and pulls the images of the named apps, or of one of them with --app, pulls the images that the operator shares, and reaches nothing else. A named app whose code can still use the identity that Azure pulls images with is left out of it, and the answer names the app and says what to do. A limited one sees the databases that a named app is attached to, with their backups and users, and a limited deployer opens `shipelle db connect` to them, with a role of its own. It creates or attaches no database and gives or takes no role. It attaches a service or a data set only when the app and the service are both named, reads the register of services and data sets, and detaches a named app from a database, a service or a data set. `shipelle proxy` calls only as a named app, and only a service that is named too or that the app is attached to. For a limited one the server follows no redirect of a service. It also makes, lists and revokes the app tokens of the named apps, and gets health proofs of them with `shipelle prove`. In a guarded environment it sees the open requests of the named apps with `shipelle requests`. Such a token carries the limit of the one who made it, as the list has it now: the rules for a deploy and for the registry sign-in hold for it, and it is refused once its app is outside the limit. A token that someone without a limit made is not held by a limit, whoever holds it. Of an app that is not named, the list shows only the name, the type, the size, the state and the tags. In the dashboard a limited person sees the same list, with no link to an app that is not named, the data sources by the same rules, with no attached app that is not named, the page, load and logs of the named apps, and the settings, and a deployer has there the same actions on the named apps as everyone, and their own setting for agents. Everything else is refused and the refusal names the limit: every app that is not named, with its buckets, domains and databases, and every change of the whole environment. The answer never says which app has a bucket, a domain or a database, and it is the same for a database or a service that does not exist. When a limited one destroys an app and something else runs an image of its registry repository, the repository stays and the answer says so. So does one that the operator shares, and a limited one removes no images from it. When the server cannot read which images are in use, nothing is removed. While any entry is limited, a deploy by anyone runs the image by digest and keeps the identity that Azure pulls images with from the code of the app and of its schedules, and the server does the second also at its start for the apps inside a limit that shipelle made. An admin cannot be limited, and the server's own app cannot be named. Limits are not finished. Do not use them to separate teams.
- The operator may name shared images: repositories of the registry that a limited entry and an app token may read besides their own. Being shared gives neither of them the right to write one. When the repository of an app is shared, whoever may push that app still pushes it.
- Only an admin reads or changes the server's own secrets, except the key that signs health proofs, which no one reads or sets through shipelle. An admin sees its public key and may have the server replace it. The first admin is named in Azure, not through shipelle.
- An agent signs in without a browser, as itself. An operator names it in the same list, with a level of its own, and gives it a credential of its own, which the server keeps in its Key Vault. It may do what its level allows, and the rules for agents and secret values hold for it. It is refused when it is taken off the list, and while no one is named.
- A pipeline uses a token for one app, which can do only what its scope names, and only while the person who made it may deploy that app.
- A program that only starts and stops apps uses a token with the scope start-stop, the only scope that takes more than one app. For the apps that it names, `shipelle apps` lists them and no other, and `shipelle status`, `shipelle stop` and `shipelle start` work, for a container app and a sandbox alike. `shipelle env` works too. Everything else is refused with 403 and what the token may do: every other app and every other route, also the names of secrets. Stop and start keep their own refusals, and each is recorded with the id of the token.
- A person or agent who may deploy each of the named apps makes a start-stop token, and never another token. The server's own app and a protected app cannot be named, and there are at most 100. It is shown once, ends after 1 hour to 365 days, 90 days by default, and the server keeps only its hash. It needs no entry in the operator's list. It stops working for an app that the one who made it may no longer deploy.
- `shipelle tokens list` shows a start-stop token at each of its apps, with its scope and all of its apps. `shipelle tokens revoke` at any of them ends it for all, and the output names them. A limited one sees there the names of the apps inside its limit and the number of the others. `shipelle destroy` takes the app off the token and leaves the others. An app that is made again under the name is not on it. A token that has no app left is deleted.
- The server records every change with who asked. It never records a value of a secret.
- Every command runs without a prompt and takes --json, so agents and pipelines use it as people do.

## Release and update

- A release is one version tag on the branch main, which releases are published from, and one image, published once and installed by digest.
- The image is built on a machine, from the released commit alone. GitHub builds nothing: it takes the archive, checks it and pushes it, and the release is made public only after that.
- Each version has a section in [releases.md](releases.md) that names the settings, rights and resources that changed, and what going back to the version before it loses. A version without one is not published. The release notes hold the image line and then that section.
- An environment moves to a new version by changing its digest, or by shipelle release within the repository it already runs, which sets the tag and its digest. A version that does not become healthy does not take over.
- Going back one version is supported, unless the section of the newer version in releases.md says otherwise. Going back further is not promised.
- The CLI updates itself from the server it uses. A CLI older or newer than its server by one minor version works with it.

## Names

- Everything Shipelle makes or reads carries its own name: commands, variables, headers, tags, tokens, registry scope maps and vault entries. It answers to no other name.
- It installs beside any other tool on the same machine and in the same subscription, and changes nothing it did not make.
