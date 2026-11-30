#!/bin/sh
# Runs the tosser when moread asks for it, and tells moread about the mail.
#
# moread creates the poke flag when you log out, press Toss, or (with
# flags.poke_on_save) save a message. Run this script every minute, for
# instance from momail's scheduler (config.yaml):
#
#   cron:
#     - cron_spec: "@every 1m"
#       command: "/home/ftn/bin/toss-on-poke.sh"
#
# It does nothing unless the flag is there. After a toss it raises the
# new-mail flag, which moread watches (flags.new_mail) to refresh the open
# pages at once. The same "touch" in a momail trigger after a session
# (run_after_session) tells moread about mail tossed from there.
#
# Adjust the paths to match moread.yaml and motoss.yaml.

POKE=/home/ftn/.run/flags/moread.poke
NEWMAIL=/home/ftn/.run/flags/newmail
MOTOSS="motoss -c /home/ftn/motoss.yaml"

[ -f "$POKE" ] || exit 0
# Remove it first: a poke that comes while motoss runs asks for one more run.
rm -f "$POKE"
$MOTOSS toss scan || exit 1
touch "$NEWMAIL"
