#!/bin/bash
# Opens the address that the Route points at, once the daemon is ready.
for _ in $(seq 150); do
	if ao remote on --lan-only >/dev/null 2>"$PULLCREW_RUN_DIR/remote.err"; then
		echo 'pullcrew: ready. Run "ao remote pair" in this pod for a one-time code that connects your computer.'
		exit 0
	fi
	sleep 2
done
echo "pullcrew: could not open the address for your computer: $(cat "$PULLCREW_RUN_DIR/remote.err")" >&2
