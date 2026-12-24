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
- An environment may be guarded. A guarded environment takes a deploy only of an image digest already healthy in the environment before it, approved by a person other than the one who asked. Production is guarded.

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
| Tigris object storage | Azure Blob storage | The platform |

In Shipelle and not in fly.io: the register of internal APIs, attach, data sets, tokens that may only write secrets, and marking a secret as operator only.

## Apps

- shipelle deploy creates or updates the app, waits for the new revision to be healthy, and otherwise puts the last healthy revision back and says so.
- An app has secrets, databases, volumes, object storage, extra internal ports, a release command and scaling, each through the CLI, with no infrastructure change.
- An app may run as an identity the operator has allowed by name.
- An app may have its own domain, a list of its releases, a return to an earlier one, scheduled jobs, and scaling by requests. These are in fly.io and not yet in Shipelle.

## Access

- People sign in with the environment's sign-in instance, and only with a verified address in the operator's domain.
- An operator may name the people of an environment in Azure, each as a reader, a deployer or an admin. A reader changes nothing and reads no secret value, a deployer runs the apps, and an admin also releases the server. Everyone else is refused. While no one is named, everyone who signs in may do all of it.
- Only an admin reads or changes the server's own secrets. The first admin is named in Azure, not through shipelle.
- A pipeline uses a token for one app, which can do only what its scope names, and only while the person who made it may deploy.
- The server records every change with who asked. It never records a value of a secret.
- Every command runs without a prompt and takes --json, so agents and pipelines use it as people do.

## Release and update

- A release is one version tag on main and one image, published once and installed by digest.
- An environment moves to a new version by changing its digest, or by shipelle release within the repository it already runs. A version that does not become healthy does not take over.
- The CLI updates itself from the server it uses. A CLI older or newer than its server by one minor version works with it.

## Names

- Everything Shipelle makes or reads carries its own name: commands, variables, headers, tags, tokens, registry scope maps and vault entries. It answers to no other name.
- It installs beside any other tool on the same machine and in the same subscription, and changes nothing it did not make.
