# Between a machine and the Mac, as the virtual socket of a machine with macOS 15 does it: it takes
# all that the machine says at once, and when the Mac has not taken 256 KB of it yet, it loses the
# rest of what comes, in blocks. Nobody hears of that. And as Tart's program in the machine does it
# up to version 0.15: what comes for a command that has ended is a fault, and all else is dropped.
# And up to 0.10 it stands still when the command says something on both streams at once.
# A test can write a word here. From the block with it on all is lost, until nothing has come for a while. With $cut
# what is in that block before the word still comes, and when it is 'ends' the connection ends then, as if all was well.
# socket.pl <command...>
use strict;
use warnings;
use IPC::Open3;
use IO::Select;
use Symbol qw(gensym);
use Time::HiRes qw(sleep time);

my $word = '';
my $cut  = '';

my $err  = gensym;
my $pid  = open3(my $in, my $out, $err, @ARGV);
my $says = IO::Select->new($out, $err);
my $mac  = IO::Select->new(\*STDIN);
my ($waits, @blocks) = (0);
my $lost = 0;
$SIG{PIPE} = 'IGNORE';
while ($says->count || @blocks) {
    if ($mac->can_read(0)) {
        if (!sysread(STDIN, my $got, 65536)) {
            $mac->remove(\*STDIN);
            close $in;
        } elsif (!defined syswrite($in, $got)) {
            print STDERR "Error: unknown (2): write |1: broken pipe\n";
            exit 1;
        }
    }
    for (1 .. 4) {
        my $spoke = 0;
        for my $from ($says->can_read(@blocks ? 0 : 0.05)) {
            my $n = sysread($from, my $got, 65536);
            sleep 1000 if $n && ++$spoke == 2;
            if (!$n) {
                $says->remove($from);
                next;
            }
            my $at = length $word && !$lost ? index($got, $word) : -1;
            if ($at >= 0 && $cut) {
                push @blocks, [\*STDOUT, substr($got, 0, $at)];
                $waits += $at;
            }
            if ($at >= 0 && $cut eq 'ends') {
                kill 'KILL', $pid;
                syswrite($_->[0], $_->[1]) for @blocks;
                exit 0;
            }
            if ($at >= 0 || $lost && time - $lost < 0.3) {
                $lost = time;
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
