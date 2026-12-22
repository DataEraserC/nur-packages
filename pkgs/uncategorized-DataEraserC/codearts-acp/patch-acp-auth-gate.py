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
# be equal-length: the always-false condition `if(!0==0)` replaces the
# minified `if(!<callee>())` while the trailing `<receiver>.info(...)` is
# left byte-for-byte intact. Only the condition is rewritten so the
# minified receiver variable name never has to be predicted — upstream's
# minifier renames it between releases (26.12.5 changed `re.info` -> `ne.info`
# and the callee to `o4`, which broke the old one-shot `re.info` match). The
# stable upstream symbol AUTH_FAILED_NO_AKSK anchors the site while the
# callee and the message formatter are matched by wildcard (26.12.7.7
# renamed the formatter `h` -> `f`). A count other than one, or a callee
# whose length breaks the equal-length rule, means upstream changed the
# gate, so fail loudly instead of shipping a silently different binary.
# argv: <kernel binary path>
pattern = re.compile(
    rb"if\(!([A-Za-z_$][A-Za-z0-9_$]*)\(\)\)[A-Za-z_$][A-Za-z0-9_$]*\.info\([A-Za-z_$][A-Za-z0-9_$]*\(u\.AUTH_FAILED_NO_AKSK"
)
data = open(sys.argv[1], "rb").read()
matches = list(pattern.finditer(data))
if len(matches) != 1:
    sys.exit(f"expected exactly one acp auth gate literal, found {len(matches)}")
callee = matches[0].group(1)
old = b"if(!" + callee + b"())"
new = b"if(!0==0)"
if len(old) != len(new):
    sys.exit(f"gate callee {callee!r} has no same-length !0==0 replacement")
start = matches[0].start()
if data[start : start + len(old)] != old:
    sys.exit("gate condition slice mismatch, upstream layout changed")
data = data[:start] + new + data[start + len(old) :]
open(sys.argv[1], "wb").write(data)
