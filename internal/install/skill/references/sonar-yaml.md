# Writing a sonar.yaml

`sonar.yaml` sits at the repository root, is committed, and says how the
project runs: which long-running processes it has, how each one starts, and
where each one finds the others. `sonar up` starts them in order, `sonar down`
stops them, and `sonar env` shows the port, URL and environment each would
get without starting any of them.

## The format

```yaml
name: my-app                      # the repository's name; no slashes or spaces
services:
  - name: db
    cmd: docker compose up db     # run directly, never through a shell
    port: 5432                    # a fixed port the service must have
  - name: api
    cmd: uv run uvicorn app:app --port ${port}
    cwd: backend                  # relative to this file, and inside it
    port: auto                    # sonar picks a free port, the same one each time
    health: /healthz              # an HTTP path sonar polls while it runs
    depends_on: [db]              # started after db is listening
    env:
      DATABASE_URL: postgres://localhost:${db.port}/app
      PUBLIC_URL: ${frontend.url}
  - name: frontend
    cmd: pnpm run dev --port ${port} --strictPort
    cwd: web
    port: auto
    depends_on: [api]
    env:
      VITE_API_URL: ${api.url}
ports: [9229]                     # ports that belong to the project without a service
```

- `name` is the project's name, the same in every checkout. Write the
  repository's name (`my-app`), never `my-app@<worktree>`: sonar adds the
  worktree itself, so every checkout of the repository is grouped under one
  project.
- `cmd` runs directly, not through a shell: no `&&`, no pipes, no `cd`, no
  `export`. Use `cwd` for the directory and `env` for variables.
- `cwd` is relative to the file and cannot leave its directory.
- `port: auto` gets a port sonar picks: the same one every time in this
  checkout, a different one in every other checkout. The service must use it —
  `${port}` on its command line, or `PORT` / `SONAR_PORT` from its
  environment. A fixed `port:` is for something outside the project that
  expects that exact number.
- `health` is a path sonar polls over **http** while the service runs. Leave
  it out for a service that only speaks https or is not HTTP at all.
- `depends_on` orders the start: a service waits until every service it names
  is listening on its port (30 s, or `sonar up --wait-timeout`). A dependency
  must therefore have a port.
- `env` is added to the environment the service inherits from the shell that
  ran `sonar up`. A real environment variable usually beats the same key in the
  app's own `.env` file (pydantic-settings, dotenv, Vite and Next all work that
  way), so the values here win.

### References

`${port}` and `${url}` are this service's own; `${<service>.port}` and
`${<service>.url}` are another's. They work in `cmd` and in `env`. `${url}` is
always `http://localhost:<port>`; for an https service write
`https://localhost:${<service>.port}` yourself.

Every port in the file is settled before anything starts, so a reference does
not need `depends_on`: an API can carry `PUBLIC_URL: ${frontend.url}` while the
frontend depends on the API. Anything else between `${` and `}`, such as
`${HOME}`, is left exactly as written.

## Working out the services

1. Find what a developer actually runs: the README's getting-started or
   "develop" section, `dev.sh`, a `Makefile`, a `Procfile`, the root
   `package.json`, `turbo.json`, `pyproject.toml`, `manage.py`, compose files.
   When the README offers several ways (everything in Docker, or storage in
   Docker and the apps on the host), pick the one with reload: that is the one
   people develop with.
2. One service per long-running process. A build, a test runner, a linter and
   a migration are not services.
3. A monorepo runner that starts several apps at once (`turbo dev`,
   `pnpm -r dev`, `nx run-many`, `concurrently`) is not one service: write one
   service per app, each with its own `cwd` and its own port. The app's own
   `package.json` script is usually the right `cmd` (`pnpm run dev`).
4. Check every port number the project writes down — in scripts, in a proxy
   config, in a `.env.example`, in compose — and follow it to the code that
   reads it. That is where `${port}` and `${<service>.url}` go.
5. Settings the development setup needs: if the README says to copy
   `.env.example` to `.env`, or to set a flag for local work (a dev sign-in, an
   insecure cookie, an open signup), check the app's real defaults in its
   config code. Where a default is the production value, put the development
   value in that service's `env:` — a fresh checkout has no `.env`, and
   `sonar up` should still give a working setup. Never put a secret there: a
   password, token or API key stays in the `.env` file the README describes.
6. For `health`, look for a route the app already serves (`/health`,
   `/api/health`, `/healthz`) before falling back to the root path.

## Ports in commands

- Vite: `pnpm run dev --port ${port} --strictPort`. Without `--strictPort` Vite
  quietly takes the next port and sonar loses it.
- Next: `pnpm run dev --port ${port}` (or `next dev --port ${port}`).
- uvicorn / FastAPI: `uv run uvicorn pkg.main:app --reload --port ${port}`.
- Django: `uv run python manage.py runserver ${port}`.
- pnpm and bun pass extra arguments to the script; npm and yarn need `--`
  first: `npm run dev -- --port ${port}`.
- If a script already pins a port (`"dev": "next dev --port 3000"`), call the
  tool directly instead of appending a second flag:
  `cmd: pnpm exec next dev --port ${port}`. Keep any `predev` step the script
  relied on in mind — calling the tool directly skips it.
- A program that reads `PORT` needs nothing on its command line.

## Docker Compose services

Run each one on its own: `cmd: docker compose up <service>`. Compose starts
what that service depends on inside compose — a one-shot `bootstrap` that
writes certificates, say — by itself, so those need no entry here.

A compose port is only `auto` if compose takes it from the environment. If
`compose.yaml` publishes `"127.0.0.1:5432:5432"`, the port is fixed. Making it
follow sonar is a one-line change that keeps the old default:

```yaml
# compose.yaml
    ports:
      - "127.0.0.1:${PORT:-5432}:5432"
```

```yaml
# sonar.yaml
  - name: postgres
    cmd: docker compose up postgres
    port: auto
```

Two more things decide whether a second checkout can run compose side by side:

- **The project name.** Compose names containers and volumes after the
  directory, or after a top-level `name:` in `compose.yaml`. A top-level
  `name:` is the same in every checkout, so a worktree's `docker compose up`
  reuses the containers and volumes another checkout created: sonar then
  credits them to that other checkout, a service here that `depends_on` them
  times out, and state a checkout generates for itself (gitignored
  certificates, tokens) can disagree with the shared volume. sonar has no
  per-checkout value to hand compose yet. With a top-level `name:`, keep the
  compose ports fixed — moving them only re-creates the shared containers —
  and say in a comment that two checkouts cannot run these side by side.
- **Container-internal addresses.** A host process reaches a container through
  `localhost:<published port>`, never through the compose service name
  (`postgres:5432`). Write `localhost:${postgres.port}` in the host service's
  `env`.

## What a sonar.yaml cannot express yet

Say so in a comment and in your summary instead of working around it:

- **A step that runs once before a service** — migrations, seeding, writing
  dev certificates. A service with no port cannot be a dependency, and `cmd`
  cannot chain commands. Name the command in a comment above the service that
  needs it (`# first run: cd apps/api && uv run alembic upgrade head`).
- **An https health check.** Leave `health` out.
- **Two ways to run the same project** (profiles). Write the development one.
- **A per-checkout name for compose.** See above.

## Changing the project to fit

A port the code hard-codes defeats `port: auto`. The fix is usually one line
that reads an environment variable and keeps the current value as its default,
so nothing changes for anyone who does not use sonar:

```ts
// vite.config.ts
"/docs": { target: process.env.DOCS_URL ?? "http://localhost:3000" },
```

```yaml
  - name: web
    env:
      DOCS_URL: ${docs.url}
```

Make such a change only when you were asked to, or when you were told you may.
Otherwise keep the port fixed, explain why in a comment, and list the one-line
change in your summary.

## Checking the file

These two start nothing:

- `sonar doctor` reports a file that does not load and says why.
- `sonar --no-daemon groups` lists what the file declares. With a daemon
  running, a project it has not seen yet may not be listed until something
  starts in it.

`sonar env` prints every service's port, URL and expanded environment — the
quickest way to see that a reference resolves to what you meant. It starts no
service, but it does start the sonar daemon if it is not running and reserves a
port for each `port: auto` service (the port a later `sonar up` binds).

If you were asked to run it: `sonar up`, read the log path it prints for any
service that failed, and `sonar down` afterwards. `sonar up` reports a service
started once its port answers; a crash after that shows in its log.
