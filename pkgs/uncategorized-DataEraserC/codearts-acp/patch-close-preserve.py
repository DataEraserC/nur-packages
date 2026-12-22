import re
import sys

# The ACP `session/close` method releases a session; `session/delete` is a
# separate operation. CodeArts implements close by calling
# sdk.session.delete, which makes WebMux's chat->terminal switch resume a
# session ID that no longer exists. Replace the delete call with a harmless
# session/list call and correct the log message. The Bun SEA payload is
# plaintext and position-indexed, so both edits must be equal-length; any
# count other than one means upstream changed the kernel and the patch must
# be revisited rather than silently skipped.
#
# 26.12.7.7 renamed the surrounding minified locals (`h` -> `f`) and now
# lists sessions before calling delete, so match the delete call by its
# stable shape and capture the directory variable instead of pinning the
# one-letter name. The call we replace is followed by `.then((h)=>h.data)` and
# a comma sequence; padding spaces keep the byte offsets intact.
# argv: <kernel binary path>
delete_pattern = re.compile(
    rb"await this\.sdk\.session\.delete\(\{sessionID:([A-Za-z_$][A-Za-z0-9_$]*),directory:([A-Za-z_$][A-Za-z0-9_$]*)\},\{throwOnError:!0\}\)"
)
log_old = b"close_session deleted from storage"
log_new = b"close_session kept in storage     "
if len(log_old) != len(log_new):
    sys.exit("close log message replacement is not equal-length")
data = open(sys.argv[1], "rb").read()
matches = list(delete_pattern.finditer(data))
if len(matches) != 1:
    sys.exit(f"expected exactly one session/close delete call, found {len(matches)}")
match = matches[0]
directory = match.group(2)
old = match.group(0)
new = b"await this.sdk.session.list({directory:" + directory + b",roots:!0})"
if len(new) > len(old):
    sys.exit("session/list replacement is longer than the delete call")
new += b" " * (len(old) - len(new))
if (
    data[max(0, match.start() - 1500) : match.start()].rfind(b"unstable_closeSession")
    == -1
):
    sys.exit("session/close delete call is no longer inside unstable_closeSession")
data = data[: match.start()] + new + data[match.end() :]
if data.count(log_old) != 1:
    sys.exit("expected exactly one close_session log literal")
data = data.replace(log_old, log_new)
open(sys.argv[1], "wb").write(data)
