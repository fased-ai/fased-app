"""Single independent witness for the disposable Paper VM lab only."""
import json
import os
import re
from pathlib import Path

EMPTY = [0, "empty", "-", "-", "-"]


def decision(record, request):
    epoch, phase, slot, boot, digest = record
    op, previous, owner, peer, left, right = request
    if type(previous) is not int or previous != epoch or owner != boot:
        return "DENY", record
    if op in ("initialize", "fenced"):
        if op == "initialize":
            if record != EMPTY:
                return "DENY", record
        elif phase != "active":
            return "DENY", record
        if (left != right or not re.fullmatch("[0-9a-f]{64}", left)
                or peer == boot or not re.fullmatch("[0-9a-f-]{36}", peer)):
            return "DENY", record
        target = "B" if slot == "A" else "A"
        return "PREPARED", [epoch + 1, "prepared", target, peer, left]
    if phase != "prepared" or peer != slot:
        return "DENY", record
    if op == "repair" and sorted([left, right]) == ["-", digest]:
        return "REPAIR", record
    if op == "activate" and left == right == digest:
        return "GRANT", [epoch, "active", slot, boot, digest]
    return "DENY", record


def persist(path, state):
    pending = path.with_suffix(".next")
    with pending.open("x") as f:
        json.dump(state, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(pending, path)
    fd = os.open(path.parent, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def serve():
    if os.getpid() != 1 or os.getuid() != 1000 or not os.path.ismount("/tmp"):
        raise RuntimeError("witness guest only")
    path = Path("/tmp/authority.json")
    # No automatic initialization on reboot or ambiguous interrupted writes.
    if path.with_suffix(".next").exists():
        raise RuntimeError("incomplete authority update")
    state = json.loads(path.read_text())
    print("WITNESS", Path("/proc/sys/kernel/random/boot_id").read_text().strip(), *state)
    while True:
        result, updated = decision(state, json.loads(input()))
        if updated != state:
            persist(path, updated)
            state = updated
        print("REPLY", result, *state)


if __name__ == "__main__":
    serve()
