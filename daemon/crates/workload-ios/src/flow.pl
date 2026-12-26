# In a virtual machine: runs a command and passes on what it says, but never has more on the way
# than the Mac allows. A machine with macOS 15 loses what it sends beyond 256 KB that the Mac has
# not taken yet, and nobody hears of it (openai/tart, issue 1347).
# flow.pl <bytes on the way> <bytes per answer> <command...>
# From the Mac comes what the command reads, up to a zero byte. Each byte after that is an answer:
# the Mac has taken so many bytes more. It reads the last of them before it ends: Tart's program in
# the machine takes one that comes later for a fault, and drops what it has not passed on yet.
use strict;
use warnings;
use IO::Select;

my ($most, $unit) = splice(@ARGV, 0, 2);
pipe(my $its_in, my $in)   or die "pipe: $!";
pipe(my $out, my $its_out) or die "pipe: $!";
pipe(my $err, my $its_err) or die "pipe: $!";
my $command = fork;
defined $command or die "fork: $!";
if (!$command) {
    open(STDIN, '<&', $its_in) && open(STDOUT, '>&', $its_out) && open(STDERR, '>&', $its_err)
        or die "its streams: $!";
    exec {$ARGV[0]} @ARGV or die "$ARGV[0]: $!";
}
close $_ for $its_in, $its_out, $its_err;
$SIG{PIPE} = 'IGNORE';

sub pass {
    my ($to, $bytes) = @_;
    for (my $at = 0; $at < length $bytes;) {
        my $n = syswrite($to, $bytes, length($bytes) - $at, $at);
        return 0 unless defined $n;
        $at += $n;
    }
    return 1;
}

my $says   = IO::Select->new($out, $err);
my $way    = 0;                             # so many bytes are on the way
while ($says->count || $in || $way >= $unit) {
    my $hears = IO::Select->new(\*STDIN, $way < $most ? $says->handles : ());
    for my $from ($hears->can_read) {
        if ($from == \*STDIN) {
            exit 1 unless sysread(STDIN, my $got, 65536);    # the Mac has gone
            if ($in) {
                my $end = index($got, "\0");
                pass($in, $end < 0 ? $got : substr($got, 0, $end));
                next if $end < 0;
                close $in;
                undef $in;
                $got = substr($got, $end + 1);
            }
            $way -= $unit * length $got;
            next;
        }
        my $room = $most - $way;
        next if $room <= 0;
        my $n = sysread($from, my $got, $room < 16384 ? $room : 16384);
        if (!$n) {
            $says->remove($from);
            next;
        }
        pass($from == $out ? \*STDOUT : \*STDERR, $got) or exit 1;
        $way += $n;
    }
}
waitpid($command, 0);
exit($? & 127 ? 128 + ($? & 127) : $? >> 8);
