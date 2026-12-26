# Between a machine and the Mac, as the virtual socket of a machine with macOS 15 does it: it takes
# all that the machine says at once, and when the Mac has not taken 256 KB of it yet, it loses the
# rest of what comes, in blocks. Nobody hears of that. socket.pl <command...>
use strict;
use warnings;
use IPC::Open3;
use IO::Select;
use Symbol qw(gensym);
use Time::HiRes qw(sleep);

my $err  = gensym;
my $pid  = open3('<&STDIN', my $out, $err, @ARGV);
my $says = IO::Select->new($out, $err);
my ($waits, @blocks) = (0);
while ($says->count || @blocks) {
    for (1 .. 4) {
        for my $from ($says->can_read(@blocks ? 0 : 0.05)) {
            my $n = sysread($from, my $got, 65536);
            if (!$n) {
                $says->remove($from);
            } elsif ($waits + $n <= 262144) {
                push @blocks, [$from == $out ? \*STDOUT : \*STDERR, $got];
                $waits += $n;
            }
        }
    }
    my $block = shift @blocks or next;
    syswrite($block->[0], $block->[1]);
    $waits -= length $block->[1];
    sleep 0.001;
}
waitpid($pid, 0);
exit($? & 127 ? 128 + ($? & 127) : $? >> 8);
