# "iogrid build --test" sends this as the command, behind the lines that set scheme and device.
set -euo pipefail

# The one that was asked for, else the plain iPhone with the highest number, of the newest iOS.
choose() {
  wanted="$device" awk '
    /^-- / { ios = 0 }
    /^-- iOS / { split($3, v, "."); ios = (v[1] * 1000 + v[2]) * 1000 + v[3] }
    ios && match($0, /\([0-9A-F]+-[-0-9A-F]+\) \(/) {
      name = substr($0, 1, RSTART - 2)
      id = substr($0, RSTART + 1, RLENGTH - 4)
      sub(/^ +/, "", name)
      if (ENVIRON["wanted"] == "") { if (name !~ /^iPhone /) next }
      else if (name != ENVIRON["wanted"]) next
      rank = ios * 1000
      if (name ~ /^iPhone [0-9]+$/) rank += substr(name, 8)
      if (best == "" || rank > most || (rank == most && id < best)) { most = rank; best = id }
    }
    END { print best }'
}
phone="$(xcrun simctl list devices available | choose)"
if [ -z "$phone" ]; then
  echo "error: this Mac has no simulated ${device:-iPhone}. It has:"
  xcrun simctl list devices available
  exit 1
fi
xcrun simctl bootstatus "$phone" -b

# What the source has there is no result of these tests.
rm -rf build/tests.xcresult build/tests.mp4 build/screenshots
mkdir -p build/screenshots

xcrun simctl io "$phone" recordVideo --codec h264 --force build/tests.mp4 &
film=$!

# Beside a project xcodebuild does not take the workspace by itself.
set -- *.xcworkspace
if [ $# = 1 ] && [ -d "$1" ]; then set -- -workspace "$1"; else set --; fi
# One after another: for tests side by side Xcode starts more phones, and the film has only this one.
code=0
xcodebuild test ${1+"$@"} -scheme "$scheme" -destination "platform=iOS Simulator,id=$phone" \
  -parallel-testing-enabled NO -resultBundlePath build/tests.xcresult || code=$?

# From here on nothing changes how it ends. The film is whole only when simctl may finish it.
kill -INT "$film" 2> /dev/null || true
for _ in $(seq 60); do
  kill -0 "$film" 2> /dev/null || break
  sleep 1
done
kill -KILL "$film" 2> /dev/null || true
wait "$film" 2> /dev/null || true
[ -s build/tests.mp4 ] || echo "there is no film of these tests"
# One result that the service refuses for its size would fail a build whose tests have passed.
if [ -n "$(find build/tests.mp4 -size +300M 2> /dev/null)" ]; then
  rm build/tests.mp4
  echo "the film is larger than 300 MB and does not come back"
fi

if [ -d build/tests.xcresult ]; then
  shots="$(mktemp -d)"
  xcrun xcresulttool export attachments --path build/tests.xcresult --output-path "$shots" > /dev/null &&
    # With the report and the film that makes 50 files, the most that a build returns.
    perl - "$shots" build/screenshots 48 << 'PERL' || echo "the screenshots are only in build/tests.xcresult"
use strict;
use warnings;
use File::Copy;
use JSON::PP;
my ($from, $to, $most) = @ARGV;
open my $list, "<", "$from/manifest.json" or die "no manifest.json: $!\n";
my $tests = decode_json(do { local $/; <$list> });
my (@shots, %names);
for my $test (@$tests) {
    (my $of = $test->{testIdentifier}) =~ s/\(.*//;
    $of =~ s{.*/}{};
    for my $shot (@{$test->{attachments}}) {
        next if $shot->{exportedFileName} !~ /^[\w.-]+\.(png|jpe?g|heic)$/i;
        # "<name in the test>_<number>_<UUID>.png"
        (my $name = "$of-$shot->{suggestedHumanReadableName}") =~ s/(_\d+_[-0-9A-F]{36})?\.\w+$//;
        $name =~ s/[^A-Za-z0-9._+-]+/_/g;
        push @shots, [$shot->{timestamp} || 0, substr($name, 0, 100), "$from/$shot->{exportedFileName}"];
    }
}
@shots = sort { $a->[0] <=> $b->[0] } @shots;
for (splice @shots, 0, $most) {
    my (undef, $name, $file) = @$_;
    my $again = $names{lc $name}++;
    $name .= "-" . ($again + 1) if $again;
    if ($file =~ /\.png$/i) {
        copy($file, "$to/$name.png") or die "$name: $!\n";
    } else {
        system("sips -s format png '$file' --out '$to/$name.png' > /dev/null") == 0 or die "$name is no png\n";
    }
}
print @shots . " more screenshots are in build/tests.xcresult\n" if @shots;
PERL
fi
exit "$code"
