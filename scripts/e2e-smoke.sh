#!/bin/sh
# e2e-smoke.sh drives a build of Quicklaunch as a user would, through the
# automation plugin that builds with -tags e2e link in (e2e.go): the
# welcome window of a first launch, then a file found by name, a file found
# by the initials of its pinyin and a calculation in the panel, and the
# settings window. It saves a screenshot of each for a person or an agent
# to look at, and fails when the app does not show what it should or logs
# an error. macOS only.
#
#   scripts/e2e-smoke.sh [out-dir]     # screenshots go to build/e2e by default
#
# The app runs in English with a home folder of its own, in a temporary
# folder, which holds its data and the files it indexes, so the user's are
# left alone. The app and mygo-automation are built from the versions
# go.mod pins.
set -eu

if [ "$(uname)" != Darwin ]; then
	echo "e2e-smoke.sh runs on macOS." >&2
	exit 2
fi
out="${1:-build/e2e}"
mkdir -p "$out"
tmp="$(mktemp -d)"
pid=""
cleanup() {
	if [ -n "$pid" ]; then
		kill "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

echo "Building the app and mygo-automation…"
go build -tags e2e -o "$tmp/quicklaunch-e2e" .
go build -o "$tmp/mygo-automation" github.com/egoist/mygo/plugins/automation/cmd/mygo-automation

home="$tmp/home"
mkdir -p "$home/Projects"
: > "$home/Projects/smoke-quarterly-report.md"
: > "$home/Projects/季度报告.txt"

HOME="$home" MYGO_LOCALE=en MYGO_AUTOMATION="$tmp/app.sock" "$tmp/quicklaunch-e2e" > "$tmp/app.log" 2>&1 &
pid=$!

# fail says why the smoke test failed, with the app's log, and stops it.
fail() {
	echo "e2e-smoke: $*" >&2
	echo "--- the app's log:" >&2
	cat "$tmp/app.log" >&2
	exit 1
}

# a runs mygo-automation in a session of the smoke test's own.
a() { HOME="$home" MYGO_AUTOMATION_SESSION=smoke "$tmp/mygo-automation" "$@"; }

# ref prints the ref of the element of the targeted window with role and
# label.
ref() {
	r="$(a snapshot -i | grep -F "[$1] \"$2\"" | awk 'NR == 1 { print $1 }')"
	[ -n "$r" ] || fail "the window shows no $1 \"$2\""
	echo "$r"
}

# window prints the window titled title, waiting up to 30 seconds for it.
window() {
	i=0
	while :; do
		w="$(a windows | grep -F "\"$1\"" | awk 'NR == 1 { print $1 }')"
		if [ -n "$w" ]; then
			echo "$w"
			return
		fi
		i=$((i + 1))
		[ "$i" -le 300 ] || fail "no window \"$1\" after 30 seconds"
		sleep 0.1
	done
}

# The socket shows once the app listens.
i=0
until [ -S "$tmp/app.sock" ]; do
	kill -0 "$pid" 2>/dev/null || fail "the app quit"
	i=$((i + 1))
	[ "$i" -le 600 ] || fail "the app did not listen on its socket after 60 seconds"
	sleep 0.1
done
a open --socket "$tmp/app.sock" > /dev/null

# A failure in $(…) stops the script only in an assignment, under set -e.
echo "The welcome window of the first launch…"
w="$(window "Welcome to Quicklaunch")"
a window "$w" > /dev/null
a wait --settle > /dev/null
a screenshot "$out/welcome.png" > /dev/null
done="$(ref button "Get Started")"
a press "$done" > /dev/null

echo "The panel: a file by its name, by its pinyin, and a calculation…"
w="$(window "Quicklaunch")"
a window "$w" > /dev/null
field="$(ref textField "Search")"
a fill "$field" "quarterly" > /dev/null
a wait --text "smoke-quarterly-report.md" --timeout 60s > /dev/null || fail "the panel did not find smoke-quarterly-report.md"
a screenshot "$out/panel-file.png" > /dev/null
a fill "$field" "jdbg" > /dev/null
a wait --text "季度报告.txt" --timeout 30s > /dev/null || fail "the panel did not find 季度报告.txt by its initials, jdbg"
a screenshot "$out/panel-pinyin.png" > /dev/null
a fill "$field" "(1+2)*3^2" > /dev/null
a wait --text "27" --timeout 30s > /dev/null || fail "the panel did not compute (1+2)*3^2"
a screenshot "$out/panel-calc.png" > /dev/null

echo "The settings window…"
a key "CmdOrCtrl+," > /dev/null
w="$(window "Quicklaunch Settings")"
a window "$w" > /dev/null
a wait --settle > /dev/null
a screenshot "$out/settings.png" > /dev/null
a close > /dev/null

kill "$pid"
wait "$pid" || true
pid=""
if grep -q "level=ERROR" "$tmp/app.log"; then
	fail "the app logged errors"
fi
echo "Passed. Screenshots in $out: welcome.png, panel-file.png, panel-pinyin.png, panel-calc.png, settings.png"
