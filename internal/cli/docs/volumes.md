Shipelle volumes are persistent storage for an app, as fly volumes. A volume is a named Azure Files share in the environment's storage account; an environment without one has no volumes, and the commands say so. The app mounts it at a path through `deploy/app.toml`, and the files it writes there survive restarts and new revisions. Everything goes through the shipelle server, as its own identity. The storage account key never leaves the shipelle server, and nothing in your repo or on your machine holds it.

## Create a volume

```sh
shipelle volumes create data -a hello --size 1
shipelle volumes list -a hello
```

- `shipelle volumes create <name> -a <app>` makes the volume and registers it with the app's environment.
  - `--size` is in GB: 1 by default, at most 100.
  - The name is lowercase letters and digits, starting with a letter, at most 15 long, with no hyphen.
  - A volume belongs to one app. You can create it before the app's first deploy.
- `shipelle volumes list -a <app>` (or `ls`) shows each volume's name, size, where the deployed app mounts it, and its state. `--json` gives the same for agents.

## Mount it, as fly [[mounts]]

```toml
[[mounts]]
source = "data"
destination = "/data"
```

- Add a `[[mounts]]` entry to `deploy/app.toml`, then run `shipelle deploy`. The volume is mounted read-write at `destination` in every replica, and in the `[deploy] release_command` container.
- An app mounts up to 5 volumes. `destination` is an absolute path. It may not be `/`, or `/mnt/secrets` or anything under it, which is where shipelle mounts the app's secrets.
- `shipelle deploy` refuses a mount of a volume that does not exist, and names the `shipelle volumes create` to run.
- Deploying without the `[[mounts]]` entry unmounts the volume. The volume and its data stay.
- Unlike a fly volume, which belongs to one machine, a shipelle volume is one share that every replica of the app mounts. Replicas see each other's files, so an app that scales past one replica must not let two replicas write the same file at once.
- Files are readable and writable by the image's user, root or not.

## Destroy a volume

```sh
shipelle volumes destroy data -a hello
shipelle volumes destroy data -a hello --confirm data
```

- `shipelle volumes destroy <name> -a <app>` deletes the volume and its data. You type the volume's name to confirm, or pass it with `--confirm` when no terminal is attached.
- A volume the deployed app still mounts is refused. Remove its `[[mounts]]` entry and `shipelle deploy` first.
- `shipelle destroy <app>` removes all the app's volumes along with the app, as fly does. Azure releases a volume a little after the app is gone, so destroy waits for it, up to 80 s; a volume still in use after that is named, and running `shipelle destroy` again finishes it.
- While the storage account keeps deleted shares, the people who run the shipelle server can recover one: ask them soon.
