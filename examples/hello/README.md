# hello: a sample app

A minimal app: a Go HTTP server on busybox, so it has a shell for `shipelle exec`, and one declared secret, `greeting`, which `shipelle deploy` and `shipelle secrets sync` deliver as the file `/mnt/secrets/greeting`. `GET /` says whether the file is there and its length, never its value; `GET /healthz` answers `ok`. `GET /data` calls the environment's data service at `$DATA_URL/whoami?dataset=orders` (`DATA_SET` picks another data set) and shows its answer.

It is its own Go module (standard library only), so it can be copied into its own repo as is.

From the root of the shipelle repo, signed in with `shipelle login`, with your registry in place of `exampleregistry.azurecr.io`:

| Step | Command |
| --- | --- |
| Test | `go test ./...` in this directory |
| Check | `shipelle config --dir examples/hello` |
| Secret | `printf '%s' "$GREETING" \| shipelle secrets set hello greeting --stage` |
| Push | `shipelle auth docker`, `docker build -t exampleregistry.azurecr.io/apps/hello:<tag> examples/hello`, `docker push exampleregistry.azurecr.io/apps/hello:<tag>` |
| Deploy | `shipelle deploy --image hello:<tag> --dir examples/hello` |
| Prove | `shipelle exec hello -- cat /mnt/secrets/greeting \| wc -c`, `shipelle secrets sync --dir examples/hello` |

## The same code on your machine and in the environment

`GET /data` sends its managed identity token for `$DATA_AUDIENCE` only when it runs in the environment, where Container Apps sets `IDENTITY_ENDPOINT`; on your machine it sends none. So it runs unchanged in both places. Here the data service is called `data-api`, and `shipelle data list` shows its data sets:

| Where | How |
| --- | --- |
| Your machine | `shipelle proxy data-api --as hello`, then `DATA_URL=http://127.0.0.1:8765 GREETING_FILE=/dev/null go run .` and `curl localhost:8080/data`. The proxy calls the data service as app hello with your sign-in, and drops any Authorization header the app sends |
| The environment | `shipelle attach data-api/orders -a hello` sets `DATA_URL` and `DATA_AUDIENCE`; `curl https://hello.shipelle.example.com/data` |

Either way the answer is the data service's for app hello: its attachments decide what it reads.

## Its image

The final stage copies the build stage's CA bundle to `/etc/ssl/certs/ca-certificates.crt`: busybox has none, and without it `GET /data` cannot verify the data service's certificate.
