# storage: an app with a persistent bucket

A working app that shows `shipelle storage` (as fly storage): its bucket outlives every deploy, revision and restart. `shipelle help storage` is its guide.

At every start the app reads the object `boots` from its bucket, appends one line (its revision, replica and the time), writes it back, and logs:

    storage: boot <n>; earlier: <the lines it read>

So `shipelle logs storage-demo` shows each start reading what the earlier ones wrote. It reaches the bucket through the Azure Blob API with the variables `shipelle storage create` sets (`AZURE_STORAGE_BLOB_ENDPOINT`, `BUCKET_NAME`, `AZURE_STORAGE_SAS_TOKEN`), standard library only, and serves `GET /healthz` and `GET /boots`. Without the variables it logs `storage: not attached`. It is internal and runs one replica.

## Deploy it with shipelle commands only

From this directory, signed in with `shipelle login`:

| Step | Command |
| --- | --- |
| Test | `go test ./...` |
| Create | `shipelle apps create storage-demo` |
| Push | `shipelle auth docker`, `docker build -t exampleregistry.azurecr.io/apps/storage-demo:<tag> .`, `docker push exampleregistry.azurecr.io/apps/storage-demo:<tag>` |
| Deploy | `shipelle deploy --image storage-demo:<tag>` |
| Bucket | `shipelle storage create -a storage-demo`: the new revision logs `storage: boot 1` |
| Prove | `shipelle deploy --image storage-demo:<tag>` again, then `shipelle restart storage-demo`: `shipelle logs storage-demo` shows `storage: boot 2` and `storage: boot 3`, each naming the earlier starts |
