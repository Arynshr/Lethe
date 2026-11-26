#!/usr/bin/env bash
# Durable ownership for demo processes and temporary artifacts. Each server and
# worker runs as its own session so cleanup can terminate the complete process group.

DEMO_RUNTIME_ROOT="${LETHE_DEMO_RUNTIME_ROOT:-$PWD/.data/demo-runtime}"
DEMO_STATE_ROOT="$DEMO_RUNTIME_ROOT/state"
DEMO_WORK_ROOT="$DEMO_RUNTIME_ROOT/work"
DEMO_RUN_STATE=""
DEMO_RUN_WORKDIR=""

demo_process_begin() {
	local name=$1
	[[ "$name" =~ ^[a-z0-9-]+$ ]] || { echo "demo process: invalid run name" >&2; return 1; }
	mkdir -p "$DEMO_STATE_ROOT" "$DEMO_WORK_ROOT"
	chmod 700 "$DEMO_RUNTIME_ROOT" "$DEMO_STATE_ROOT" "$DEMO_WORK_ROOT"
	DEMO_RUN_STATE=$(mktemp "$DEMO_STATE_ROOT/$name.XXXXXXXX")
	DEMO_RUN_WORKDIR=$(mktemp -d "$DEMO_WORK_ROOT/$name.XXXXXXXX")
	chmod 600 "$DEMO_RUN_STATE"
	printf 'workdir:%s\n' "$DEMO_RUN_WORKDIR" > "$DEMO_RUN_STATE"
}

demo_process_track() {
	local pid=$1 kind=$2 start uid sid
	[[ "$pid" =~ ^[1-9][0-9]*$ && "$kind" =~ ^[a-z-]+$ ]] || return 1
	[ -n "$DEMO_RUN_STATE" ] || return 1
	start=$(awk '{print $22}' "/proc/$pid/stat")
	uid=$(stat -c %u "/proc/$pid")
	sid=$(ps -o sid= -p "$pid" | tr -d ' ')
	[ "$sid" = "$pid" ] || { echo "demo process: $kind is not an owned session" >&2; return 1; }
	printf 'process:%s:%s:%s:%s\n' "$pid" "$start" "$uid" "$kind" >> "$DEMO_RUN_STATE"
}

_demo_process_owned() {
	local pid=$1 start=$2 uid=$3 current_start current_uid current_sid current_state
	[ -r "/proc/$pid/stat" ] || return 1
	current_start=$(awk '{print $22}' "/proc/$pid/stat")
	current_state=$(awk '{print $3}' "/proc/$pid/stat")
	current_uid=$(stat -c %u "/proc/$pid")
	current_sid=$(ps -o sid= -p "$pid" | tr -d ' ')
	[ "$current_state" != Z ] && [ "$current_start" = "$start" ] && [ "$current_uid" = "$uid" ] && [ "$current_uid" = "$(id -u)" ] && [ "$current_sid" = "$pid" ]
}

demo_process_stop_state() {
	local state=$1 line tag pid start uid kind workdir="" alive i
	[ -f "$state" ] || return 0
	while IFS= read -r line; do
		IFS=: read -r tag pid start uid kind <<< "$line"
		case "$tag" in
		workdir) workdir=$pid ;;
		process)
			if _demo_process_owned "$pid" "$start" "$uid"; then
				kill -TERM -- "-$pid" 2>/dev/null || true
			fi
			;;
		esac
	done < "$state"
	for i in $(seq 1 50); do
		alive=0
		while IFS=: read -r tag pid start uid kind; do
			[ "$tag" = process ] || continue
			_demo_process_owned "$pid" "$start" "$uid" && alive=1
		done < "$state"
		[ "$alive" -eq 0 ] && break
		sleep 0.1
	done
	while IFS=: read -r tag pid start uid kind; do
		[ "$tag" = process ] || continue
		if _demo_process_owned "$pid" "$start" "$uid"; then
			kill -KILL -- "-$pid" 2>/dev/null || true
		fi
		wait "$pid" 2>/dev/null || true
	done < "$state"
	case "$workdir" in
	"$DEMO_WORK_ROOT"/*) [ ! -e "$workdir" ] || rm -rf -- "$workdir" ;;
	esac
	rm -f -- "$state"
}

demo_process_stop_current() {
	[ -z "$DEMO_RUN_STATE" ] || demo_process_stop_state "$DEMO_RUN_STATE"
	DEMO_RUN_STATE=""
	DEMO_RUN_WORKDIR=""
}

demo_process_stop_all() {
	local state
	mkdir -p "$DEMO_STATE_ROOT" "$DEMO_WORK_ROOT"
	chmod 700 "$DEMO_RUNTIME_ROOT" "$DEMO_STATE_ROOT" "$DEMO_WORK_ROOT"
	for state in "$DEMO_STATE_ROOT"/*; do
		[ -f "$state" ] || continue
		demo_process_stop_state "$state"
	done
}
