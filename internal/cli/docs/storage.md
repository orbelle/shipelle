An app gets a persistent object storage bucket with `shipelle storage create`, as `fly storage create` gives it a Tigris bucket. The bucket outlives every deploy, revision and restart of the app; only `shipelle storage destroy` removes it. Shipelle keeps buckets in the environment's storage account, which is made once, so a bucket needs no change to the platform. An environment without a storage account has no buckets, and the commands say so.

## Create a bucket for an app

```sh
shipelle storage create -a web
shipelle storage create web-uploads -a web
```

- `shipelle storage create [<bucket>] -a <app>` makes a private bucket (an Azure Blob container) named `<bucket>`, by default the app's name, and sets its access on the app as secrets, rolling a new revision, as `shipelle secrets set` does:
  - `BUCKET_NAME`: the bucket.
  - `AZURE_STORAGE_ACCOUNT`: the storage account.
  - `AZURE_STORAGE_BLOB_ENDPOINT`: the account's Blob endpoint, ending in `/`.
  - `AZURE_STORAGE_SAS_TOKEN`: a key for that bucket only (a SAS bound to the bucket's access policy), https only, read, add, create, write, delete and list, valid for a year.
- The app must have been deployed once. An app has one bucket: a second bucket for the same app is refused until the first is destroyed.
- shipelle never prints the token. `shipelle secrets list <app>` shows the four names and their digests; `shipelle deploy` keeps them.
- Run `shipelle storage create` again for the same bucket and app to replace the key: the old one stops working at once and the app gets the new one in a new revision.

## Use it from the app

The contract is the Azure Blob API (no S3 endpoint). An object is `$AZURE_STORAGE_BLOB_ENDPOINT$BUCKET_NAME/<name>?$AZURE_STORAGE_SAS_TOKEN`:

- write: `PUT` with the header `x-ms-blob-type: BlockBlob` and the bytes as the body;
- read: `GET`; delete: `DELETE`; list: `GET $AZURE_STORAGE_BLOB_ENDPOINT$BUCKET_NAME?restype=container&comp=list&$AZURE_STORAGE_SAS_TOKEN`.

An Azure SDK takes the same URL: in Go, `container.NewClientWithNoCredential(endpoint + bucket + "?" + token, nil)` from azblob. `examples/storage` in the shipelle repo is a working app that reads and appends an object at every start.

## List and destroy

```sh
shipelle storage list
shipelle storage destroy web-uploads --confirm web-uploads
```

- `shipelle storage list` shows each bucket shipelle made, its app, when and by whom (`--json` for agents).
- `shipelle storage destroy <bucket>` revokes the bucket's key, deletes the bucket and every object in it, and removes the four secrets from its app with a new revision. shipelle neither lists nor destroys a container it did not make. It refuses, and changes nothing, when the app is protected (see `shipelle help apps`). It needs the bucket's name typed at a prompt, or `--confirm <bucket>`.
