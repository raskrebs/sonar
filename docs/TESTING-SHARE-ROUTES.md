# Testing project shares on your own machine

This is how to try `share_routes` against real projects without touching the
sonar you have installed. Everything runs through `scripts/dev.sh`.

## Set up once

```sh
git fetch origin feat/project-share-routes
git worktree add ../sonar-project-share-routes feat/project-share-routes
cd ../sonar-project-share-routes

scripts/dev.sh build                       # builds this checkout as "feat-project-share-routes"
scripts/dev.sh build main --ref origin/main  # optional: main, to compare against
scripts/dev.sh versions
```

Each build lands in `~/.sonar-dev/versions/<label>/`. `scripts/dev.sh use <label>`
switches between them and restarts the dev daemon on the new one. The version
string says which build is running: `sonar version` prints
`dev-<label>-<commit>[-dirty]`. A worktree on a detached HEAD (what
`git worktree add` does with a remote branch) is labelled after the remote
branch it is on.

## Use it

In each terminal you test from:

```sh
eval "$(scripts/dev.sh env)"   # `sonar` is now the dev build; the prompt says (sonar-dev)
scripts/dev.sh start
```

To use the desktop app with the dev daemon, quit the desktop app, then run
`scripts/dev.sh desktop`. To go back, quit it and open it the usual way.

| | Dev build | Installed sonar |
|---|---|---|
| Daemon and socket | `~/.sonar-dev/state/daemon.sock` | the usual one |
| Database (names, claims, ports) | `~/.sonar-dev/state/sonar.db` | `~/.config/sonar/sonar.db` |
| Daemon log | `~/.sonar-dev/state/daemon.log` (`scripts/dev.sh log`) | `~/.config/sonar/daemon.log` |
| Service logs | `~/.sonar-dev/state/logs/` | the usual place |
| Relay sign-in | **shared** (the keychain), so it is the same account | |
| `~/.config/sonar/config.yaml` | **shared** | |

The environment, not the binary, decides which daemon a command talks to.
In a shell that ran `dev.sh env`, the installed binary (say
`/opt/homebrew/bin/sonar`) also talks to the dev daemon, and `sonar share
--list` looks the same from both. `sonar daemon status` prints the version
and socket, so use it to check which one you are on.

Run the projects you test only under the dev daemon. Two daemons that each
start the same project would fight over its ports.

Note: the free plan allows one live share. A project share counts as one,
however many routes it has. A share made by your installed sonar counts too,
so stop that one first.

## States

- `scripts/dev.sh save <name>` copies the dev database aside, and
  `scripts/dev.sh load <name>` puts it back. Use this to return to a known
  state, such as "notes and shop known, shop's ports claimed".
- `scripts/dev.sh reset` deletes the dev state and keeps the builds.
- A state is also a `sonar.yaml`. Commit each variant on a branch of the test
  project, and switch branches to switch states.

## Naming the project

Inside the checkout you are testing, run `sonar share --check` or
`sonar share --public` with no name: it shares that checkout. In a linked
worktree the project's name is `<name>@<worktree>` (`sonar groups` lists
them); the bare name from `sonar.yaml` also means the worktree while you are
inside it, and the main checkout anywhere else.

The first visit to a share shows the relay's "You are about to open a
developer preview" page. Continue past it to reach the project.

## What to try, per project

For each stack (for example Next.js + FastAPI, Vite + Gin, a Node backend):

1. **Add routes.** Add `share_routes` to its `sonar.yaml`, with `/` for the
   frontend and `/api` for the backend. Run `sonar up`.
2. **Check.** `sonar share <project> --check` should show every route
   passing, the database staying private, and which services read
   `${public_url}`.
3. **Share.** `sonar share <project> --public`. Open the URL on your phone,
   off your wifi. Expected:
   - pages load;
   - API calls made from the browser work (that is, the app uses relative
     paths);
   - the database is not reachable.
4. **${public_url}.** Use it for whatever needs the full address: OAuth
   callback, CORS origin, links in emails. Restart with the command the share
   prints, then check the service sees the share URL.
5. **Strip.** Route a service that expects to live at `/` (for example a Gin
   API with routes at `/users`) with `strip: true`. `/legacy/users` should
   reach it as `/users`, carrying `X-Forwarded-Prefix: /legacy`.
6. **Hot reload.** With the Vite or Next dev server behind `/`, editing a
   file should update the page opened through the share (this is the
   WebSocket upgrade path).
7. **Refusals.** Each of these must be a 400 from sonar, and reach no service:

   ```sh
   curl -i --path-as-is "$URL/api/../admin"
   curl -i "$URL/api%2f.."
   curl -i "$URL//x"
   ```

   A path no route covers (only possible with no `/` route) must be a 404.
8. **A stopped service.**
   - Stop the API with `sonar down --only api`: `/api` should answer that it
     is not running, and the rest should keep working.
   - With the API stopped, `--check` and `--public` should fail and publish
     nothing.
   - Stopping the entry service marks the share degraded, then ends it after
     about a minute and a half, the same as a port share.
9. **Worktrees.** In a worktree with `port: auto`, the share gets its own
   URL, and the routes point at that worktree's ports.
10. **Stop and come back.**
    - `sonar share <project> --stop` ends the share, and the URL answers 410.
    - Sharing again gives back the same URL.
11. **Regression.** `sonar share 3000 --public` (a single port) works as
    before.

If something is wrong, the request log of the share shows which service got
each request: `sonar share --list`, then the desktop app's share view or the
daemon log.

## Without the hosted relay

You don't need any relay changes to test this. A project share is a normal
share whose service name is `*`, so the hosted relay serves it as it is. To
test fully offline, run sonar-relay locally on SQLite:

```sh
SONAR_RELAY_TUNNEL_KEYS=tk sonar-relay serve --listen 127.0.0.1:8787 \
  --db /tmp/relay.db --project-keys k --share-listen 127.0.0.1:8788 \
  --share-domain share.localtest --public-url http://127.0.0.1:8787 \
  --tunnel-listen 127.0.0.1:8789
```

Then point the dev build at it:

```sh
SONAR_RELAY=http://127.0.0.1:8787 SONAR_RELAY_TUNNEL=http://127.0.0.1:8789
```

Sign-in needs a provider. Without one, approve the device code in the
database:

```sh
UPDATE device_codes SET state='approved', account_id=<id> WHERE user_code=...
```

You need an account row for that id. Visit the share with
`curl -H "Host: <slug>.share.localtest:8788" http://127.0.0.1:8788/`.
