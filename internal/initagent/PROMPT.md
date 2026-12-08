Write a `sonar.yaml` for this project.

`sonar.yaml` sits at the repository root and says how the project runs, so that
`sonar up` brings it up the way a `dev.sh` would — except that sonar picks
the ports and tells each service where the others are.

## What sonar already knows

- Project root: `{{.Root}}`
- Write the file to: `{{.ConfigPath}}`
- Name the project `{{.Name}}`, the repository's name. Keep that name even in a
  worktree: sonar adds the worktree's name itself.
{{- if .Legacy}}
- There is an older `{{.Legacy}}`. Move it with `git mv` instead of leaving two files behind.
{{- end}}
{{- if .Listening}}

Listening right now, inside this project:

{{range .Listening}}- {{.}}
{{end}}
{{- end}}

This is the draft sonar writes on its own. It is a starting point, not an
answer: it knows only what is running, plus whatever a compose file or a
`package.json` states outright. Drop any of its services that are not how a
developer runs the project — a compose service that only exists for the
all-in-Docker setup, a one-shot job, a monorepo runner that starts several apps.

```yaml
{{.Draft}}
```

## Rules

- Do not start, stop or kill anything. Writing the file is the task.
- Do not invent a service. If the repository does not say how something runs,
  leave it out and say so at the end.
- You may make a one-line change elsewhere in the repository when it is the
  only way a port can follow sonar — a compose port read from `${PORT:-5432}`,
  a proxy target read from an environment variable — as long as the current
  value stays the default, so nothing changes for anyone who does not use
  sonar. List every such change at the end.
- Leave the file's comments and any existing services alone unless they are
  wrong.
- Check the file with the binary that started you — the `sonar` on PATH may
  be an older release that does not know this format:
  - `{{.Sonar}} doctor` reports a file that does not load
  - `{{.Sonar}} env` shows every service's port, URL and expanded env
  - `{{.Sonar}} --no-daemon groups` lists what the file declares
{{- if .HasSkill}}
- The `sonar` skill is installed here and documents the rest of the tool.
{{- end}}

When you are done, show the file, then list briefly:

- what you could not work out,
- what the project needs that the file cannot express (the guide's
  "cannot express yet" section),
- every change you made outside `sonar.yaml`.

---

{{.Reference}}
