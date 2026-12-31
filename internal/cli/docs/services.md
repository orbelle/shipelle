The register lists the internal APIs that apps publish. An internal API stays internal: nothing on the internet reaches it. Shipelle shares its endpoint details (where it is, the audience to ask a token for, and its contract) and lets a developer call it from their own machine, through the shipelle server, before deploying the app that uses it.

## Find a service

```sh
shipelle services list
shipelle services describe data-api
shipelle services describe data-api/orders
```

- `shipelle services list` shows every published service: its internal URL, the variables `shipelle attach` sets on an app, its data sets and how many routes it describes. `--json` gives the same for agents.
- `shipelle services describe <service>` prints the service's URL, audience and variables, then its own `GET /` markdown. `shipelle services describe <service>/<dataset>` prints the data set's `GET /docs/<dataset>` markdown. The contract is read live from the running service, so it is never out of date.
- A service is published when the shipelle server's settings name it, or when its own `deploy/app.toml` says `publish = true` with `access = "internal"`. It describes itself in markdown: one list item per route, starting with its method and path in backticks, and, when it has data sets, a `## Data sets` section linking `/docs/<dataset>`.

## Attach an app to it

```sh
shipelle attach data-api/orders -a hello
shipelle detach data-api/orders -a hello
```

- `shipelle attach <service>[/<dataset>] -a <app>` records the attachment and rolls a new revision of the app with `<SERVICE>_URL` and `<SERVICE>_AUDIENCE` (`DATA_URL` and `DATA_AUDIENCE` for data-api). A service with data sets needs one named; reader is the only role. When your entry is limited to named apps, the app and the service must both be named: someone without a limit attaches the others. `shipelle deploy` keeps the variables, and detaching the last attachment removes them.
- In the environment the app calls `$<SERVICE>_URL` with its own managed identity token for `$<SERVICE>_AUDIENCE`; no key is handed out. The service asks the shipelle server about its callers, and the shipelle server answers each published service about its own attachments only.
- `shipelle data attach <dataset> -a <app>` stays as the shorthand for `shipelle attach data-api/<dataset> -a <app>`.

## Test locally, as fly proxy

```sh
shipelle proxy data-api --as hello
DATA_URL=http://127.0.0.1:8765 go run .
```

- `shipelle proxy <service> --as <app>` listens on 127.0.0.1 (`--port`, 8765 by default) and forwards each request to the service through the shipelle server, with your sign-in. The service sees the call as from `<app>`, so the app's attachments decide what it may read, exactly as when the app runs in the environment. You must be able to deploy `<app>`; when your entry is limited to named apps (see `shipelle help auth`), the service must also be named or `<app>` attached to it, and a redirect of the service is not followed. Every call is logged with you and the app, by the shipelle server and by the service.
- No service secret, key or data store access reaches your machine: the shipelle server adds its own identity to each call, and the service stays internal.
- The same app code runs locally and in the environment. The app sends its managed identity token only when it runs in the environment (Container Apps sets `IDENTITY_ENDPOINT`), and none locally. The proxy drops any Authorization header the local app sends, so a token your machine's Azure sign-in picked up is never forwarded. `examples/hello` shows the pattern: `GET /data` calls `$DATA_URL/whoami?dataset=orders`.
- The flow for an agent: `shipelle services list` to find the API, `shipelle attach` to give the app access, `shipelle proxy` to run the app's integration tests on your machine, then `shipelle deploy`.

## Write a service

A published service decides itself which app may read what, from two facts it can check: who is calling, and what that app is attached to.

- **From an app,** the call carries the app's managed identity token for the service's audience. Its `oid` claim is the app's principal id.
- **From `shipelle proxy`,** the call carries the shipelle server's own identity token, with `X-Shipelle-As-Principal` (the principal id of the app named by `--as`) and `X-Shipelle-Person` (who runs the proxy). Trust these two headers only beside the shipelle server's token. A body is at most 4 MiB, and of the caller's own headers only `Accept` and `Content-Type` are passed on.
- **What the app is attached to:** `GET /v1/data/attachments?principal=<principal id>` on the shipelle server, with the service's own managed identity token for its own audience. The answer is `{"app": "web", "attachments": [{"dataset": "orders", "role": "reader"}]}`, for that service only. 404 means no app of shipelle's has that identity, 401 that the token is not valid for a published service, and 403 that it is not that service's own.
