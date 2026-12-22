# data: an app that reads shared data sets

A working app that reads data through an environment's data service and holds no provider key: no credential of the systems behind the data is in its code, image, secrets or `deploy/app.toml`. It sits beside `examples/hello`, and `shipelle help data` is its guide.

A data service is an internal app that the environment's operator runs. This example calls it `data-api` and expects two data sets, `orders` and `products`. Yours will have other names: `shipelle data list` shows them, and `shipelle data describe <dataset>` shows each one's routes.

| Route | Calls | Data set |
| --- | --- | --- |
| `GET /orders` (`per_page`, 1 to 100, default 10) | `$DATA_URL/orders` | orders |
| `GET /products?q=<words>` | `$DATA_URL/products` | products |
| `GET /healthz` | nothing | |

The app is private (behind Entra sign-in), as it shows shared data. It is its own Go module (standard library only), so it can be copied into its own repo as is.

## The same code on your machine and in the environment

In the environment the app asks Container Apps' identity endpoint for a token for `$DATA_AUDIENCE` and sends it to `$DATA_URL`; on your machine `IDENTITY_ENDPOINT` is not set and it sends none, so it runs unchanged:

| Where | How |
| --- | --- |
| Your machine | `shipelle proxy data-api --as data-example`, then `DATA_URL=http://127.0.0.1:8765 go run .` and `curl 'localhost:8080/products?q=chair'` |
| The environment | `shipelle exec data-example -- wget -qO- localhost:8080/orders` |

## Deploy it with shipelle commands only

From this directory, signed in with `shipelle login`, with your registry in place of `exampleregistry.azurecr.io`:

| Step | Command |
| --- | --- |
| Test | `go test ./...` |
| Check | `shipelle config` |
| Create | `shipelle apps create data-example` |
| Push | `shipelle auth docker`, `docker build -t exampleregistry.azurecr.io/apps/data-example:<tag> .`, `docker push exampleregistry.azurecr.io/apps/data-example:<tag>` |
| Deploy | `shipelle deploy --image data-example:<tag>` |
| Attach | `shipelle data attach orders -a data-example`, `shipelle data attach products -a data-example` |
| Prove | `shipelle exec data-example -- wget -qO- 'localhost:8080/products?q=chair'` |

Before the attach, each route answers 503 (no `DATA_URL`); attached to one data set only, a call to the other passes on the data service's refusal.
