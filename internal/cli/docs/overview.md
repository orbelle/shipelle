shipelle is a developer environment for container apps, run on Azure Container Apps, and it follows fly.io. An app repo builds its image and pushes it to the container registry with its image pipeline; `shipelle` then deploys that image as the app. The people who run the shipelle server build the platform once; deploying or changing an app never needs a change to it.

`shipelle` talks only to the shipelle server, which does the work in Azure with its own identity and logs who asked. You need no Azure access and never run `az`.

## Install and sign in

Install the CLI from the shipelle server, then sign in with your work address:

```sh
{{install}}
shipelle login
shipelle env
```

`shipelle login` is a device sign-in: it prints a URL and a code (`--json` for agents) and waits until the person approves it. Signed out, every command says to run `shipelle login`.

## Environments

An environment is one shipelle server and the apps it runs, such as `dev` or `staging`. The server has the name; the CLI asks for it and records it. The install command above records the first environment and makes it the default.

```sh
shipelle env add https://shipelle.example.com   # ask the server for its name and record it
shipelle env list                               # the names, their servers and the default
shipelle env use staging                        # change the default
shipelle login --env staging                    # each environment has its own sign-in
shipelle deploy --tag 1a2b3c4 --env staging     # one command in another environment
```

See `shipelle help auth` for the rules.

## Keep shipelle up to date

`shipelle update` installs the shipelle server's version of the CLI in place of the running one, as `fly version update`: it downloads this machine's build from the shipelle server's `/download/` (no sign-in), checks its sha256 against the server's list, and replaces the binary only when they match. Already current, it says so and changes nothing. `shipelle update --check` only reports; both take `--json`. A failed download, a checksum mismatch or a binary shipelle cannot write leaves the installed one untouched and exits 1 naming the cause.

Every command that calls the shipelle server reads the server's version from its answer. When this shipelle is older, the command prints one line on stderr: "shipelle: this shipelle is <version>, the shipelle server runs <version>: run shipelle update". Its stdout, `--json` output and exit code stay the same. A dev build never prints it, and `SHIPELLE_NO_UPDATE_NOTICE=1` turns it off, for pipelines.

As an agent, when you see that line, run `shipelle update` and then read `shipelle --skill` again: help from an older shipelle misses newer commands.

## Working with shipelle as an agent

- Read `shipelle help <topic>` or `shipelle help <command>` for detail; `shipelle help --json` lists every command and flag.
- Most commands take `--json` and then print one JSON document on stdout. Messages and errors go to stderr.
- Exit codes: 0 done, 1 failed (the shipelle server or Azure refused, or the thing is missing), 2 usage error (a bad flag, name or argument; nothing was done).
- `--env NAME` picks the environment for one command, and `SHIPELLE_ENV` for a shell; with neither, the default environment is used. `shipelle env list` shows the names.

## Safety rules

- A secret value goes on stdin, never in an argument: `printf '%s' "$VALUE" | shipelle secrets set <app> NAME`. shipelle never logs a value.
- `shipelle secrets get` masks the value (length and sha256) unless stdout is a terminal or `--reveal` is given, and always when `SHIPELLE_NO_REVEAL` is set. Do not reveal values into logs or transcripts; `shipelle secrets list` shows names and digests only.
- `shipelle destroy <app>` deletes the app. It needs the app's name typed at a prompt or `--confirm <app>`; give `--confirm` only when the person asked for the app to be destroyed.
- `shipelle release` changes the shipelle server itself; it is for the people who run a shipelle server, not for app work.
