#! /usr/bin/env perl
# Replace a string inside a binary in place. The replacement must not be
# longer than the original; the remaining bytes are NUL-padded.
use strict;
use warnings;

my ($f, $old, $new) = @ARGV;
open my $in, "<:raw", $f or die "$f: $!";
local $/;
my $data = <$in>;
close $in;
die "$old does not fit into $f" if length($new) > length($old);
my $repl = $new . pack("x" . (length($old) - length($new)));
my $i = 0;
my $count = 0;
while (($i = index($data, $old, $i)) >= 0) {
  substr($data, $i, length($old)) = $repl;
  $i += length($old);
  $count++;
}
die "$old not found in $f" if $count == 0;
open my $out, ">:raw", $f or die "$f: $!";
print $out $data;
close $out;
