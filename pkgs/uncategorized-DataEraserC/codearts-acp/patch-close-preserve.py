import sys

# The ACP `session/close` method releases a session; `session/delete` is a
# separate operation. CodeArts implements close by calling
# sdk.session.delete, which makes WebMux's chat->terminal switch resume a
# session ID that no longer exists. Replace the delete call with a harmless
# session/list call and correct the log message. The Bun SEA payload is
# plaintext and position-indexed, so both edits must be equal-length; any
# count other than one means upstream changed the kernel and the patch must
# be revisited rather than silently skipped.
# argv: <kernel binary path>
patches = [
    (
        b"await this.sdk.session.delete({sessionID:n,directory:h},{throwOnError:!0})",
        b"await this.sdk.session.list({directory:h,roots:!0})                       ",
    ),
    (
        b"close_session deleted from storage",
        b"close_session kept in storage     ",
    ),
]
data = open(sys.argv[1], "rb").read()
for old, new in patches:
    if len(old) != len(new):
        sys.exit(f"patch is not equal-length: {old!r}")
    count = data.count(old)
    if count != 1:
        sys.exit("expected exactly one %r, found %d" % (old[:48], count))
    data = data.replace(old, new)
open(sys.argv[1], "wb").write(data)
