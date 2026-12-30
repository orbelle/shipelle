Who can reach an app is set by `access` in `deploy/app.toml`, applied by `shipelle deploy`. An app is **private** unless the file says otherwise:

- `access = "private"` (the default, also when `access` is not set): reachable from the internet at the URL `shipelle status <app>` shows, but only after Microsoft Entra sign-in to the operator's tenant. An anonymous request is redirected to sign-in. The shipelle server sets this up at deploy, with no manual Entra change. Where apps have a name under the operator's own domain, sign-in works on that name and on each domain that `shipelle certs add` gave the app, not on Azure's default address.
- `access = "public"`: reachable from the internet by anyone, with no sign-in.
- `access = "internal"`: reachable only by other apps inside the environment.

The file may say `ingress` instead: `ingress = "external"` is `public` and `ingress = "internal"` is `internal`. When both are set, `access` wins. `shipelle config` shows the access the file resolves to. `shipelle apps` (ACCESS column), `shipelle status <app>` and the dashboard show each deployed app's access.

`port` is the port the app listens on and `health` the path the startup and readiness probes call. Change the file and run `shipelle deploy` again to change access. `shipelle schema` lists every field and its allowed values.

## Agents checking the dashboard

An agent checks the live dashboard without a person signing in, with the dashboard's agent key: a known token kept as a secret (for non-production environments only). It lives in the shipelle server's vault as `AGENT_KEY`; whoever runs a check holds it in a mode-600 header file (`Authorization: Bearer <key>`) named by `SHIPELLE_AGENT_HEADER_FILE`, never on a command line.

- **What it sees:** the dashboard's pages read-only, as "agent (read-only key)": the Apps list, each app's page with its Secrets table (each key and its setting, Inherited or Operator only) and Settings (the agent setting, the company setting and the global Secrets table). It never sees a secret value, which the dashboard never shows anyone.
- **What it is refused:** every dashboard action (403) and every `/v1` API route (401, or 403 without the header `X-Shipelle-Client`). It is not a `shipelle` CLI credential. Each page it loads is logged as the agent.
- **The checks**, from the shipelle repo:
  - `scripts/agent-check.sh <base-url> <app>` loads the pages with the key and proves the refusals, one `ok` or `FAILED` line each.
  - `scripts/agent-browse.sh <base-url> <app>` reads the app's Secrets table and Settings in a real browser (Playwright from `tests/e2e/browser`) and saves screenshots. For example, `scripts/agent-browse.sh https://shipelle.example.com hello`.
- **Revoke:** an admin of the server rotates the key: stage a new one with `shipelle secrets set shipelle AGENT_KEY --stage`, the value on stdin, where `shipelle` stands for the shipelle server's own app. The server reads it when it next starts. Anyone holding the key is the agent until then.
