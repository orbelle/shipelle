An app reads shared data through the environment's data service: one internal app that holds the credentials of the systems the data comes from, and gives each app only the data sets it is attached to. The app itself holds none of those credentials. Attaching an app to a data set is the only access step, as `shipelle db attach` is for a database.

The people who run the shipelle server deploy the data service and name it. This page calls it `data-api`, with the data sets `orders` and `products`; `shipelle data list` shows the real ones. When the environment has none, every data command says that no data service is configured.

## The rule: no provider key in an app

An app uses the data service and never the key of a system behind it. Do not ask for one, set one with `shipelle secrets set`, or call that system directly: attach the app to the data set and call `$DATA_URL`. If a data set lacks what the app needs, the change belongs in the data service, not in the app.

## What data sets exist

```sh
shipelle data list
shipelle data describe orders
```

`shipelle data list` is the live list of data sets and their routes; `shipelle data describe <dataset>` prints a data set's contract (each route, its parameters and the fields it returns), read live from the running service, so it is never out of date. `--json` gives both for agents.

## Attach an app

```sh
shipelle data attach orders -a web
shipelle data attach products -a web
shipelle data detach products -a web
```

- `shipelle data attach <dataset> -a <app>` gives the app `reader` (the only role) on that data set and rolls a new revision with `DATA_URL` (the data service's internal URL) and `DATA_AUDIENCE` (the audience to ask a token for). The app must have been deployed once, so it has its managed identity. When your entry is limited to named apps (see `shipelle help auth`), the app and the data service must both be named: someone without a limit attaches the others. Attach each data set the app reads; `shipelle deploy` keeps the variables.
- `shipelle data detach <dataset> -a <app>` takes the data set away; detaching the last one removes the variables.
- `shipelle data attach <dataset> -a <app>` is the shorthand for `shipelle attach data-api/<dataset> -a <app>` (see `shipelle help services`).
- The data service refuses a call to a data set the app is not attached to.

## Call it from the app

- In the environment the app asks Container Apps' identity endpoint (`IDENTITY_ENDPOINT`, with `IDENTITY_HEADER`) for a token for `$DATA_AUDIENCE` and sends it as `Authorization: Bearer <token>` to `$DATA_URL/<route>`. No key or secret is involved.
- On your machine, `shipelle proxy data-api --as <app>` forwards calls to the service as that app, with your sign-in, so the same code runs unchanged: the app sends a token only when `IDENTITY_ENDPOINT` is set.
- `examples/data` in the shipelle repo is a working app that reads two data sets this way, with its tests and its deploy as commands. `examples/hello` shows the smallest call, `GET /data`.

A data service is an ordinary internal app. `shipelle help services` says how it describes its data sets and learns which app is calling.
