# examples/grpc: a second, internal port for gRPC over h2c

One image, deployed as two shipelle apps, shows an app serving gRPC on an extra
internal port (`[[ports]]` in `deploy/app.toml`, as fly.io's `[[services]]`)
and another app calling it over plaintext h2c at `<app>:<port>`.

- HTTP on 8080: `GET /healthz` (the probes), and `GET /call?target=<app>:<port>`,
  which calls `grpc.health.v1.Health/Check` on the target over h2c and prints
  the answer (`SERVING`).
- gRPC on 9090, h2c (no TLS): the standard health service, so `grpcurl
  -plaintext grpc-a:9090 grpc.health.v1.Health/Check` answers from inside the
  environment.

Standard library only: Go's net/http speaks unencrypted HTTP/2 and the gRPC
wire format is a 5-byte frame around the protobuf message.

```text
shipelle apps create grpc-a && shipelle apps create grpc-b
shipelle auth docker
docker build -t exampleregistry.azurecr.io/apps/grpc-a:v1 examples/grpc
docker tag exampleregistry.azurecr.io/apps/grpc-a:v1 exampleregistry.azurecr.io/apps/grpc-b:v1
docker push exampleregistry.azurecr.io/apps/grpc-a:v1
docker push exampleregistry.azurecr.io/apps/grpc-b:v1
shipelle deploy --image grpc-a:v1 --config examples/grpc/deploy/app.toml
shipelle deploy --image grpc-b:v1 --config <a copy named grpc-b, without [[ports]]>
curl https://grpc-b.shipelle.example.com/call?target=grpc-a:9090
```

Port 9090 is reachable only inside the environment; `access` governs 8080.
