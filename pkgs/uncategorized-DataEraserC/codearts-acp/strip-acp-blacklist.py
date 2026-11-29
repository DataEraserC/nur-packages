import sys

# The launcher's QP command blacklist disables the `acp` subcommand; the Bun
# SEA payload is plaintext and position-indexed, so the edit must be
# equal-length. Flip the trailing "acp" entry to "acq". A count other than
# one means upstream changed the launcher, so fail loudly instead of
# shipping a silently different binary.
# argv: <kernel binary path>
old = b'["web","providers","provider","model","github","pr","extensions","plugin","db","acp"]'
new = b'["web","providers","provider","model","github","pr","extensions","plugin","db","acq"]'
data = open(sys.argv[1], "rb").read()
count = data.count(old)
if count != 1:
    sys.exit("expected exactly one QP command blacklist literal, found %d" % count)
open(sys.argv[1], "wb").write(data.replace(old, new))
