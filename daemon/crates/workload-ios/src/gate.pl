# In a virtual machine, beside a customer's program: one connection to a port of it, for this Mac. It needs no
# network in the machine: what goes in and out goes through `tart exec`.
# gate.pl <port> <bytes on the way> <bytes per answer>
# From the Mac: 'd', a length and so many bytes for the program; 'a' and a number: the Mac has taken so many
# parts more; 'e' and a zero: nothing more comes for the program.
# To the Mac: pieces as in flow.pl. 'o' is what the program says. 'e' is a word of this script: "open" or "no"
# at first, "end" when the program has closed the connection, so that nobody takes a break for an end.
# It lives until the Mac closes: Tart's program in the machine drops what is still on the way when a command ends.
use strict;
use warnings;
use Errno qw(EAGAIN EINTR);
use IO::Select;
use IO::Socket::INET;

my ($port, $most, $unit) = @ARGV;
my $way = 0;    # so many bytes of the program are on the way
my $sum = 0;

sub pass {
    my ($kind, $bytes) = @_;
    $sum = ($sum + length($bytes) + unpack('%32C*', $bytes)) % 4294967296;
    my $piece = $kind . pack('NN', length $bytes, $sum) . $bytes;
    for (my $at = 0; $at < length $piece;) {
        $at += syswrite(STDOUT, $piece, length($piece) - $at, $at) || exit 1;
    }
}

$SIG{PIPE} = 'IGNORE';
my $program = IO::Socket::INET->new(PeerAddr => '127.0.0.1', PeerPort => $port, Proto => 'tcp', Timeout => 5);
pass('e', $program ? 'open' : 'no');
$program->blocking(0) if $program;

my $came  = '';                    # from the Mac, and not read yet
my $text  = '';                    # what the program has to read and has not read yet
my $whole = 0;                     # nothing more comes for it to read
my $over  = $program ? 0 : 1;      # it says nothing more
while (1) {
    my ($ready, $takes) = IO::Select->select(
        IO::Select->new(\*STDIN, !$over && $way < $most ? $program : ()),
        length $text ? IO::Select->new($program) : undef,
    );
    if ($takes && @$takes) {
        my $n = syswrite($program, $text);
        if (defined $n) { substr($text, 0, $n, '') }
        elsif ($! != EAGAIN && $! != EINTR) { $text = '' }    # it does not read any more
    }
    for my $from (@{$ready || []}) {
        if ($from == \*STDIN) {
            exit 0 unless sysread(STDIN, $came, 65536, length $came);    # the Mac has closed
            while (length $came >= 5) {
                my ($kind, $n) = unpack('aN', $came);
                if ($kind eq 'd') {
                    last if length $came < 5 + $n;
                    $text .= substr($came, 5, $n) if !$over;
                    substr($came, 0, 5 + $n, '');
                    next;
                }
                if   ($kind eq 'a') { $way -= $unit * $n }
                else                { $whole = 1 }
                substr($came, 0, 5, '');
            }
            next;
        }
        my $room = $most - $way;
        my $n = sysread($program, my $got, $room < 16384 ? $room : 16384);
        next if !defined $n && ($! == EAGAIN || $! == EINTR);
        if ($n) {
            $way += $n;
            pass('o', $got);
            next;
        }
        $over = 1;
        $text = '';
        pass('e', defined $n ? 'end' : 'broke');
    }
    if ($whole && !$over && !length $text) {
        shutdown($program, 1);
        $whole = 0;
    }
}
