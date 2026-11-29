import re
import sys

# The CLI's auth gate hard-exits any subcommand (including `acp`) with the
# styled error box on stdout when CODEARTS_CLI_AK/SK carry no value — even
# when the portal OAuth login has already written auth.json. The error box
# is what corrupts webmux's JSON-RPC stream ("invalid json (3 bytes)").
#
# Seeding sentinel env values is NOT a workaround: the kernel treats any
# non-empty CODEARTS_CLI_AK/SK as authoritative and skips the auth.json
# restore + token refresh in all three places that check (the gate's
# credential write-in, vp(), and the chat.headers hook's `if(_$())return`),
# so the sentinel reaches the AWS-style signer verbatim and Huawei's
# gateway answers every snap-access call with 503 APIG.0613 ("The IAM
# service is currently unavailable"). With the gate disabled instead, an
# acp spawn takes the env-free path: vp() syncs credentials from
# auth.json (refreshing expired ones) and inference signs with real
# temporary AK/SK + security token.
#
# The Bun SEA payload is plaintext and position-indexed, so the edit must
# be equal-length: the always-false `!0==0` replaces the minified
# `!_<name>()`. The callee name is minified and matched by wildcard while
# the stable upstream symbol AUTH_FAILED_NO_AKSK anchors the site; a count
# other than one, or a callee whose length breaks the equal-length rule,
# means upstream changed the gate, so fail loudly instead of shipping a
# silently different binary.
# argv: <kernel binary path>
pattern = re.compile(
    rb"if\(!([A-Za-z_$][A-Za-z0-9_$]*)\(\)\)re\.info\(h\(u\.AUTH_FAILED_NO_AKSK"
)
data = open(sys.argv[1], "rb").read()
matches = pattern.findall(data)
if len(matches) != 1:
    sys.exit(f"expected exactly one acp auth gate literal, found {len(matches)}")
old = b"if(!" + matches[0] + b"())re.info"
new = b"if(!0==0)re.info"
if len(old) != len(new) or data.count(old) != 1:
    sys.exit(
        f"gate callee {matches[0]!r} has no same-length !0==0 replacement or the site is not unique"
    )
open(sys.argv[1], "wb").write(data.replace(old, new))
