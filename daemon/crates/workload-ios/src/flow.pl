# In a virtual machine: runs a command and passes on what it says, but never has more on the way
# than the Mac allows. A machine with macOS 15 loses what it sends beyond 256 KB that the Mac has
# not taken yet, and nobody hears of it (openai/tart, issue 1347). And Tart's program in that
# machine (0.10) stands still when a command says something on both streams at once. So both leave
# as one, in pieces: 'o' or 'e' for the stream, the length, and a sum over all that came until here.
# A piece '-' is for the sum alone.
# flow.pl <bytes on the way> <bytes per answer> <seconds until it asks> <command...>
# From the Mac comes what the command reads, up to a zero byte. Each byte after that is an answer:
# the Mac has taken so many bytes more. It reads the last of them before it ends: Tart's program in
# the machine takes one that comes later for a fault, and drops what it has not passed on yet.
use strict;
use warnings;
use IO::Select;

my ($most, $unit, $long) = splice(@ARGV, 0, 3);
pipe(my $its_in, my $in)   or die "pipe: $!";
pipe(my $out, my $its_out) or die "pipe: $!";
pipe(my $err, my $its_err) or die "pipe: $!";
my $command = fork;
defined $command or die "fork: $!";
if (!$command) {
    setpgrp(0, 0);    # a build that ends its whole group must not end this
    open(STDIN, '<&', $its_in) && open(STDOUT, '>&', $its_out) && open(STDERR, '>&', $its_err)
        or die "its streams: $!";
    exec {$ARGV[0]} @ARGV or die "$ARGV[0]: $!";
}
close $_ for $its_in, $its_out, $its_err;
$SIG{PIPE} = 'IGNORE';

my $says  = IO::Select->new($out, $err);
my $way   = 0;     # so many bytes are on the way
my $sum   = 0;
my $text  = '';    # what the command has to read and has not read yet
my $whole = 0;     # nothing more comes for it to read
my $asked = 0;
my $over;          # how the command has ended, once that is known

sub pass {
    my ($kind, $bytes) = @_;
    $sum = ($sum + length($bytes) + unpack('%32C*', $bytes)) % 4294967296;
    my $piece = $kind . pack('NN', length $bytes, $sum) . $bytes;
    $way += length $piece;
    for (my $at = 0; $at < length $piece;) {
        $at += syswrite(STDOUT, $piece, length($piece) - $at, $at) || exit 1;
    }
}

while ($says->count || $in || $way >= $unit) {
    my ($ready, $takes) = IO::Select->select(
        IO::Select->new(\*STDIN, $way < $most ? $says->handles : ()),
        length $text ? IO::Select->new($in) : undef,
        undef, $asked ? undef : $long
    );
    # For a while nothing has come, no answer either. When what was sent last is lost, nothing would tell the Mac so.
    # One piece more does: it fills what is missing of another one, and then the sum is wrong. A Mac that is only slow,
    # as with an upload, takes it later and goes on. It is time for it when nothing more may leave, and when the command
    # is over, also if something that it has left behind keeps its streams open. A command may be quiet as long as it likes.
    if (!$ready) {
        $over = $? if !defined $over && waitpid($command, 1) == $command;    # 1: it does not wait
        if (!$asked && ($way >= $most || !$says->count || defined $over)) {
            $asked = 1;
            pass('-', "\0" x 16384);
        }
        next;
    }
    # The command may talk before it reads. So nobody waits for it: 512 bytes always go at once.
    if ($takes && @$takes) {
        my $n = syswrite($in, $text, 512);
        substr($text, 0, defined $n ? $n : length $text, '');    # it does not read any more
    }
    for my $from (@{$ready || []}) {
        if ($from == \*STDIN) {
            exit 1 unless sysread(STDIN, my $got, 65536);    # the Mac has gone
            if (!$whole) {
                my $end = index($got, "\0");
                $text .= $end < 0 ? $got : substr($got, 0, $end);
                next if $end < 0;
                $whole = 1;
                $got   = substr($got, $end + 1);
            }
            $way -= $unit * length $got;
            $asked = 0 if $way < $most && $says->count;    # there may be another time for it
            next;
        }
        my $room = $most - $way;
        next if $room <= 0;
        my $n = sysread($from, my $got, $room < 16384 ? $room : 16384);
        if (!$n) {
            $says->remove($from);
            next;
        }
        pass($from == $out ? 'o' : 'e', $got);
    }
    if ($in && $whole && !length $text) {
        close $in;
        undef $in;
    }
}
if (!defined $over) {
    waitpid($command, 0);
    $over = $?;
}
exit($over & 127 ? 128 + ($over & 127) : $over >> 8);
