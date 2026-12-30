As fly secrets: every secret of an app is an environment variable of the app. Nothing is declared in `deploy/app.toml`.

```sh
printf '%s' "$DATABASE_URL" | shipelle secrets set web DATABASE_URL
shipelle secrets import web < secrets.env
shipelle secrets list web
shipelle secrets unset web OLD_KEY
```

- `set <app> NAME` reads the value from stdin and rolls a new revision so the app gets `NAME`. `import <app>` reads `NAME=VALUE` lines from stdin (`#` comments and blank lines skipped) and rolls once. `unset <app> NAME...` removes them and rolls.
- `--stage` on `set`, `import` and `unset` only stores the change; `shipelle secrets deploy <app>` rolls it out later, and so does the next `shipelle deploy`.
- `set` and `import` report success once a deploy that starts afterwards gives the app the secret. The Key Vault may take a while to list a new or recovered secret, so the shipelle server waits up to 60 seconds for it. When that is not enough, the command says that the secret is stored but that a deploy could still leave it out, rolls nothing and exits 1: run the same command again before you deploy.
- What a deploy does with a secret that is not there (`shipelle deploy`, `secrets deploy`, `secrets sync` and every other command that rolls a revision with the secrets):
  - A secret that `deploy/app.toml` declares is read by its name, also when the Key Vault does not list it yet. When it is not set, `shipelle deploy` and `secrets sync` are refused with its name and change nothing.
  - A secret that the Key Vault lists but does not give is read again for up to 20 seconds. After that the command fails with its name and rolls nothing. Run it again, and if it stays so, set the secret again or unset it.
  - A secret that was removed is left out, also while the Key Vault still lists it, and does not stop the deploy.
- A name is an environment variable name (capitals, digits and single underscores, starting with a letter, as `DATABASE_URL`) or lowercase letters, digits and single hyphens. `DATABASE_URL` and `database-url` are the same secret.
- `list <app>` prints each name and the first 12 hex of its value's sha256, never a value. `get <app> NAME` prints the value only to a terminal or with `--reveal` (see the safety rules).
- Each app sees its own secrets and the environment's global secrets, never another app's. An app's own secret of the same name wins over a global one.
- Global secrets: `printf '%s' "$V" | shipelle secrets set --global NAME` stores one for every app; `list`, `get`, `import` and `unset` take `--global` in place of the app. A global secret reaches each app on its next deploy, or now with `shipelle secrets sync --global`, which rolls every app. `shipelle secrets list <app>` marks the global names it gets with `(global)`. `global` is not an app name.
- Values with a newline, or starting with a quote, go in double quotes with JSON escapes (`\n`, `\"`, `\\`); a value in single quotes is taken as written. A value wrapped in matching quotes loses them on import, as `fly secrets import` reads it.
- Apps that read files: a secret named in `deploy/app.toml`'s `secrets` list is also a file `/mnt/secrets/<name>`. `shipelle secrets sync [<app>]` refuses if one of those is not set, mounts them, and rolls a revision.

## Export, backup and an external store

`shipelle secrets export <app>` (or `--global`) prints every secret of the app with its value, sorted, on stdout only: `NAME=VALUE` lines that `shipelle secrets import` reads back (`--format dotenv`, the default), or one JSON object of names to values (`--format json`). It prints the app's own secrets, not the global ones it gets. fly.io has no export, since its secrets are write-only; shipelle keeps secrets in the environment and lets them move out for a backup or another store.

- It follows the rule that masks `get`: when stdout is not a terminal (a file or a pipe) it needs `--reveal`, and it is always refused when `SHIPELLE_NO_REVEAL` is set. It needs a signed-in person, or an agent with a sign-in of its own, who may deploy; every app token is refused. The shipelle server logs each export with who ran it and the names, never a value.
- **Backup:** `(umask 077 && shipelle secrets export web --reveal > web.env)`. The file is yours to keep safe; shipelle never writes one. `shipelle secrets import web < web.env` restores it.
- **Infisical to shipelle:** in a pipeline, with a secrets token for the app in `SHIPELLE_API_TOKEN` (`shipelle tokens create web --scope secrets --name infisical`), run `infisical export --env dev --format dotenv | shipelle secrets import web`. Nobody signs in.
- **Shipelle to Infisical:** `(umask 077 && shipelle secrets export web --reveal > web.env)`, then load `web.env` into the Infisical project with the Infisical CLI or its UI (Import from .env), then remove the file.

A secrets token (`shipelle tokens create <app> --scope secrets`) may run `shipelle secrets set`, `import`, `unset`, `list` (names and digests) and `deploy` for its own app only. It is refused `get`, `export`, `shipelle deploy`, `shipelle auth docker`, the global secrets and every other app. A deploy token is refused every secrets command.

## Agents and secret values

The shipelle server decides whether an agent may read a secret's value; a person is never refused by these settings.

- **Who counts as an agent.** The shipelle CLI sends the header `X-Shipelle-Agent` when it runs under an agent: Claude Code (`CLAUDECODE`), Cursor (`CURSOR_AGENT`), Gemini CLI (`GEMINI_CLI`), Codex (`CODEX_SANDBOX`), satelle (`SATELLE_SESSION`), or any tool that sets `AI_AGENT` or `SHIPELLE_AGENT` to its name. It is a declaration, not a proof: it keeps an honest agent inside the owner's settings. An agent that signs in under its own name (see `shipelle help auth`) always counts as one.
- **The setting.** On the dashboard's Settings page each person chooses allow, deny or the company default for agents running with their sign-in. An admin sets the company default (allow or deny) and may deny for every user, which overrides each user's choice. `shipelle settings` shows the setting in force and which one decides; it changes nothing. When it denies, `shipelle secrets get` and `shipelle secrets export` from an agent are refused with the deciding setting named.
- **Operator-only secrets.** `shipelle secrets access <app> NAME... --operator-only` (or `--global`) marks secrets an agent never reads or exports, whatever the setting; a person still reads them. `--default operator` makes every key of the app (or of the global set) operator only, `--default all` returns to marking keys one by one, and `--all` opens named keys again. `shipelle secrets set` and `import` take `--operator-only` to mark the keys before their values are stored. The dashboard shows them as a table on each app's page, and for the global ones on Settings: one row per key, its setting Inherited (the scope default, shown in the label) or Operator only, with the default above the table.
- An agent, or a secrets token, may mark keys operator only but never opens them again; only a person does that (`--all`, `--default all`). `shipelle secrets list` marks operator-only keys with `(operator only)`. `shipelle secrets export` from an agent leaves them out and names them on stderr, exiting 0.
- Every change is logged by the shipelle server (`settings.change`, `secrets.access`) with who made it; each read and export names the agent.
- The settings cover shipelle's own secret reads (`get` and `export`). A running app still holds its secrets as environment variables, so `shipelle exec` into one of its replicas sees them.
