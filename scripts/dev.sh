#!/usr/bin/env bash
# dev.sh: run a development build of sonar beside the installed one.
#
# The dev build gets its own daemon, socket, database and logs under
# $SONAR_DEV_HOME (default ~/.sonar-dev), so the installed CLI, its daemon
# and the desktop app it serves are never touched. Builds are kept by label,
# so two versions can be compared, and the database can be saved and loaded,
# so a test can start from a known state.
#
#   scripts/dev.sh build [label] [--ref <git ref>]   build into versions/<label> and use it
#   scripts/dev.sh use <label>                       switch to another build (restarts the daemon)
#   scripts/dev.sh versions                          list the builds
#   eval "$(scripts/dev.sh env)"                     make `sonar` in this shell the dev build
#   scripts/dev.sh start | stop | restart | status   the dev daemon
#   scripts/dev.sh log                               follow the dev daemon log
#   scripts/dev.sh desktop                           open the installed desktop app on the dev daemon
#   scripts/dev.sh save <name> | load <name>         snapshot or restore the dev database
#   scripts/dev.sh reset                             stop the dev daemon and delete its state
#
# What is shared with the installed sonar, on purpose:
#   - the relay sign-in (the OS keychain), so `sonar share` uses the same account;
#   - ~/.config/sonar/config.yaml.
# What is not: the daemon, the socket, the database of names, claims and
# ports, and every log. Start the projects you test under the dev build only:
# two daemons each think they own the ports they start.
set -euo pipefail

DEV_HOME="${SONAR_DEV_HOME:-$HOME/.sonar-dev}"
STATE="$DEV_HOME/state"
SOCKET="$STATE/daemon.sock"
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

die() { echo "dev.sh: $*" >&2; exit 1; }

dev_env() {
	export SONAR_SOCKET="$SOCKET"
	export SONAR_DB="$STATE/sonar.db"
	export SONAR_LOG_DIR="$STATE/logs"
	export PATH="$DEV_HOME/bin:$PATH"
}

current() {
	[ -L "$DEV_HOME/current" ] || die "no build yet; run: scripts/dev.sh build"
	readlink "$DEV_HOME/current"
}

bin() { echo "$(current)/sonar"; }

link_bin() {
	mkdir -p "$DEV_HOME/bin"
	ln -sfn "$DEV_HOME/current/sonar" "$DEV_HOME/bin/sonar"
}

daemon_running() {
	(dev_env; SONAR_NO_AUTOSTART=1 "$(bin)" daemon status >/dev/null 2>&1)
}

cmd_build() {
	local label="" ref=""
	while [ $# -gt 0 ]; do
		case "$1" in
		--ref) ref="${2:?--ref needs a git ref}"; shift 2 ;;
		*) label="$1"; shift ;;
		esac
	done

	local src="$REPO" tmp=""
	if [ -n "$ref" ]; then
		tmp="$(mktemp -d)"
		git -C "$REPO" worktree add --detach "$tmp" "$ref" >/dev/null
		src="$tmp"
	fi
	local sha dirty=""
	sha="$(git -C "$src" rev-parse --short HEAD)"
	if [ -z "$ref" ] && [ -n "$(git -C "$src" status --porcelain)" ]; then
		dirty="-dirty"
	fi
	if [ -z "$label" ] && [ -z "$ref" ]; then
		label="$(git -C "$src" rev-parse --abbrev-ref HEAD)"
		if [ "$label" = HEAD ]; then
			# A detached HEAD, as `git worktree add <dir> <remote branch>`
			# leaves it: name the build after the remote branch it is on.
			label="$(git -C "$src" branch -r --points-at HEAD --format='%(refname:lstrip=3)' | grep -v '^HEAD$' | head -n1)"
			label="${label:-detached-$sha}"
		fi
	fi
	label="${label:-$ref}"
	label="${label//\//-}"
	local out="$DEV_HOME/versions/$label"
	mkdir -p "$out"

	echo "building $label ($sha$dirty) from $src"
	(cd "$src" && go build \
		-ldflags "-X github.com/raskrebs/sonar/internal/selfupdate.Version=dev-$label-$sha$dirty" \
		-o "$out/sonar" .)
	{
		echo "label=$label"
		echo "commit=$sha$dirty"
		echo "ref=${ref:-working tree}"
		echo "built=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	} >"$out/BUILD"
	if [ -n "$tmp" ]; then
		git -C "$REPO" worktree remove --force "$tmp"
	fi
	cmd_use "$label"
}

cmd_use() {
	local label="${1:?use <label>; see: scripts/dev.sh versions}"
	[ -x "$DEV_HOME/versions/$label/sonar" ] || die "no build called $label"
	local was=0
	if [ -L "$DEV_HOME/current" ] && daemon_running; then was=1; cmd_stop; fi
	ln -sfn "$DEV_HOME/versions/$label" "$DEV_HOME/current"
	link_bin
	echo "using $label: $("$(bin)" version)"
	if [ "$was" = 1 ]; then cmd_start; fi
}

cmd_versions() {
	local cur=""
	[ -L "$DEV_HOME/current" ] && cur="$(basename "$(readlink "$DEV_HOME/current")")"
	for d in "$DEV_HOME"/versions/*/; do
		[ -d "$d" ] || continue
		local name mark=" "
		name="$(basename "$d")"
		[ "$name" = "$cur" ] && mark="*"
		printf '%s %-28s %s\n' "$mark" "$name" "$(grep -E '^(commit|built)=' "$d/BUILD" 2>/dev/null | cut -d= -f2 | tr '\n' ' ')"
	done
}

cmd_env() {
	cat <<EOF
export SONAR_SOCKET='$SOCKET'
export SONAR_DB='$STATE/sonar.db'
export SONAR_LOG_DIR='$STATE/logs'
export PATH='$DEV_HOME/bin':"\$PATH"
export PS1="(sonar-dev) \${PS1:-}"
EOF
}

cmd_start() {
	mkdir -p "$STATE"
	chmod 700 "$STATE"
	if daemon_running; then echo "dev daemon already running ($(basename "$(current)"))"; return; fi
	(dev_env; "$(bin)" serve --detach)
	echo "dev daemon running on $SOCKET ($(basename "$(current)"))"
}

cmd_stop() {
	if daemon_running; then (dev_env; "$(bin)" daemon stop); else echo "dev daemon not running"; fi
}

cmd_status() {
	echo "build:  $(basename "$(current)") ($("$(bin)" version))"
	echo "socket: $SOCKET"
	(dev_env; SONAR_NO_AUTOSTART=1 "$(bin)" daemon status) || true
}

cmd_log() { tail -n 100 -F "$STATE/daemon.log"; }

cmd_desktop() {
	cmd_start
	local app=""
	case "$(uname -s)" in
	Darwin)
		app="${SONAR_DESKTOP_APP:-/Applications/Sonar.app}/Contents/MacOS/Sonar"
		if pgrep -f "$app" >/dev/null; then
			die "the desktop app is already running; quit it first (it is single-instance, so a second launch would only focus the one on your installed daemon)"
		fi
		;;
	*)
		app="${SONAR_DESKTOP_APP:-$(command -v sonar-desktop || command -v Sonar || true)}"
		;;
	esac
	[ -n "$app" ] && [ -x "$app" ] || die "cannot find the desktop app; set SONAR_DESKTOP_APP to its binary"
	(dev_env; nohup "$app" >"$STATE/desktop.log" 2>&1 &)
	echo "desktop app started on the dev daemon (log: $STATE/desktop.log)"
	echo "quit it and open it normally to go back to the installed daemon"
}

cmd_save() {
	local name="${1:?save <name>}"
	[ -f "$STATE/sonar.db" ] || die "no dev database yet"
	mkdir -p "$DEV_HOME/saved"
	local was=0
	if daemon_running; then was=1; cmd_stop; fi
	cp "$STATE/sonar.db" "$DEV_HOME/saved/$name.db"
	echo "saved the dev database as $name"
	if [ "$was" = 1 ]; then cmd_start; fi
}

cmd_load() {
	local name="${1:?load <name>}"
	[ -f "$DEV_HOME/saved/$name.db" ] || die "nothing saved as $name; saved: $(ls "$DEV_HOME/saved" 2>/dev/null | sed 's/\.db$//' | tr '\n' ' ')"
	local was=0
	if daemon_running; then was=1; cmd_stop; fi
	mkdir -p "$STATE"
	rm -f "$STATE/sonar.db" "$STATE/sonar.db-wal" "$STATE/sonar.db-shm"
	cp "$DEV_HOME/saved/$name.db" "$STATE/sonar.db"
	echo "loaded $name"
	if [ "$was" = 1 ]; then cmd_start; fi
}

cmd_reset() {
	if [ -L "$DEV_HOME/current" ]; then cmd_stop; fi
	rm -rf "$STATE"
	echo "dev state deleted (builds and saved databases are kept)"
}

case "${1:-}" in
build) shift; cmd_build "$@" ;;
use) shift; cmd_use "$@" ;;
versions) cmd_versions ;;
env) cmd_env ;;
start) cmd_start ;;
stop) cmd_stop ;;
restart) cmd_stop; cmd_start ;;
status) cmd_status ;;
log) cmd_log ;;
desktop) cmd_desktop ;;
save) shift; cmd_save "$@" ;;
load) shift; cmd_load "$@" ;;
reset) cmd_reset ;;
*) sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
esac
