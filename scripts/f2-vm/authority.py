"""Single independent witness for the disposable Paper VM lab only."""
import hashlib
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


def fingerprint(state):
    return hashlib.sha256(json.dumps(state).encode()).hexdigest()


def external_record(record, expected, epoch, boot):
    """Validate the watchdog's last closed witness session, never a new grant."""
    if (not isinstance(record, list) or len(record) != 5
            or type(epoch) is not int or epoch < 1 or type(record[0]) is not int
            or record[:4] != [epoch, "active", "A", boot]
            or not re.fullmatch("[0-9a-f-]{36}", boot)
            or not isinstance(record[4], str) or not re.fullmatch("[0-9a-f]{64}", record[4])
            or fingerprint(record) != expected):
        raise RuntimeError("unverified external authority record")
    return record


def recover(paths, expected, replacement):
    # An absent record on an existing disk is damage. Only a freshly
    # provisioned replacement may receive a copy of the surviving decision.
    if replacement not in (-1, 0, 1):
        raise ValueError('invalid replacement')
    states = []
    for index, path in enumerate(paths):
        if path.with_suffix(".next").exists():
            raise RuntimeError("incomplete authority update")
        if index == replacement:
            if path.exists():
                raise RuntimeError("replacement not empty")
            continue
        state = json.loads(path.read_text())
        if fingerprint(state) != expected:
            raise RuntimeError("authority history mismatch")
        states.append(state)
    if replacement != -1:
        persist(paths[replacement], states[0])
    return states[0]


def serve():
    if os.getpid() != 1 or os.getuid() != 1000 or not os.path.ismount("/tmp"):
        raise RuntimeError("witness guest only")
    if not os.path.ismount("/mirror"):
        raise RuntimeError("missing authority mirror")
    paths = [Path(root) / "authority.json" for root in ("/tmp", "/mirror")]
    state = recover(paths, os.environ["expected"], int(os.environ["replace_disk"]))
    print("WITNESS", Path("/proc/sys/kernel/random/boot_id").read_text().strip(), *state)
    while True:
        result, updated = decision(state, json.loads(input()))
        if updated != state:
            for path in paths:
                persist(path, updated)
            state = updated
        print("REPLY", result, *state)


if __name__ == "__main__":
    serve()
