#!/bin/sh
# Runs motoss when moread asks for it, for schedulers that cannot watch a
# file themselves. momail can: give it a semaphores entry instead, which
# runs motoss at once rather than within a minute:
#
#   semaphores:
#     - path: "/home/ftn/.run/flags/moread.poke"
#       command: "motoss -c /home/ftn/motoss.yaml toss scan"
#
# moread creates the poke flag when you log out, press Toss, or (with
# flags.poke_on_save) save a message. Run this script every minute, e.g.
# from an older momail's tasks:
#
#   tasks:
#     - cron_spec: "@every 1m"
#       command: "/home/ftn/bin/toss-on-poke.sh"
#
# It does nothing unless the flag is there. moread sees the tossed mail in
# the message base by itself.
#
# Adjust the paths to match moread.yaml and motoss.yaml.

POKE=/home/ftn/.run/flags/moread.poke
MOTOSS="motoss -c /home/ftn/motoss.yaml"

[ -f "$POKE" ] || exit 0
# Remove it first: a poke that comes while motoss runs asks for one more run.
rm -f "$POKE"
exec $MOTOSS toss scan
