`shipelle login` signs you in through Clerk with a verified address in the one email domain the shipelle server admits: a device sign-in, so it works on a headless machine (open the URL on any device, enter or check the code). The shipelle server tells `shipelle` which Clerk instance and client to use (`GET /v1/auth/config`); `SHIPELLE_CLERK_ISSUER` and `SHIPELLE_CLERK_CLIENT_ID` override it. The tokens are kept in `credentials.json` in shipelle's folder of your user config directory, readable by you only, and refreshed when they expire; `shipelle logout` revokes the sign-in at Clerk and forgets it; when Clerk or the shipelle server cannot be reached it says so and still forgets it. `shipelle env` shows the environment's scope and who is signed in.

## Environments and sign-ins

An environment is one shipelle server, known by the name the server gives itself. The CLI has none built in.

- `shipelle env add <url>` asks the server for its name and records both. The first environment added becomes the default. Adding needs no sign-in.
- `shipelle env list` lists the environments, `shipelle env use <name>` changes the default, and `shipelle env remove <name>` signs out of one and forgets it. Removing the default leaves no default until `shipelle env use` sets one. An environment whose server is gone can be removed by its URL.
- `--env <name>` picks the environment of one command. `SHIPELLE_ENV` does the same for every command in a shell, and the flag wins. An unknown name fails and lists the known ones.
- Each environment has its own sign-in: `shipelle login --env <name>` and `shipelle logout --env <name>` touch that one only, and a token is never sent to another environment's server.
- Before it sends a sign-in or a secret, the CLI asks the server for its name. If that is not the name you chose, the command stops, says which name the server gave, and sends nothing.

## Registry and pipelines

`shipelle auth docker` logs Docker in to the environment's registry for pushing your own images (see `shipelle help deploy`). The token lasts 1h and reaches `apps/*` only; the shipelle server logs who asked for it.

Every admitted user may read and operate every app. The shipelle server checks the token on each call (Clerk's signing keys, then Clerk's userinfo for the verified email; an impersonated session is refused) and acts in Azure with its own identity, so nobody needs Azure access. A pipeline signs nobody in: `shipelle tokens create <app>` makes an app's deploy token, and with it in `SHIPELLE_API_TOKEN` the pipeline may run `shipelle auth docker`, `shipelle deploy` and `shipelle status` for that app only (see `shipelle help deploy`); `shipelle tokens create <app> --scope secrets` makes one that may only push the app's secrets (see `shipelle help secrets`). `SHIPELLE_SERVER_URL` names the server directly, for pipelines and scripts: with it the CLI reads no config file, and `--env` or `SHIPELLE_ENV` only checks that the server has that name. A token in `SHIPELLE_API_TOKEN` is sent to whichever environment the command uses, so set it together with `SHIPELLE_SERVER_URL`.
