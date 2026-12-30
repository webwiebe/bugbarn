#!/bin/sh
# run-bounded.sh SECONDS COMMAND...: run COMMAND and end it, with every process it
# started, when it takes longer than SECONDS. Exits 124 then, and with the
# command's status otherwise. macOS agents ship no `timeout`.
exec perl -e '
  my $limit = shift;
  my $pid = fork // die "fork: $!";
  if (!$pid) { setpgrp(0, 0); exec @ARGV or exit 127 }
  $SIG{ALRM} = sub { print STDERR "run-bounded: over ${limit}s, killing @ARGV\n"; kill "KILL", -$pid; exit 124 };
  $SIG{$_} = sub { kill "TERM", -$pid } for qw(INT TERM HUP);
  alarm $limit;
  1 while waitpid($pid, 0) < 0 && $!{EINTR};
  exit($? & 127 ? 128 + ($? & 127) : $? >> 8);
' "$@"
