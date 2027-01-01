"""Cold authority repair must never invent a missing decision."""
import tempfile
import unittest
from pathlib import Path

from authority import EMPTY, fingerprint, persist, recover


class Recovery(unittest.TestCase):
    state = [2, 'prepared', 'B', 'b' * 36, 'c' * 64]

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.paths = [Path(tmp.name) / n for n in ('A.json', 'B.json')]
        self.pin = fingerprint(self.state)

    def test_missing_both(self):
        for target in (0, 1, -1):
            with self.assertRaises(FileNotFoundError):
                recover(self.paths, self.pin, target)
        self.assertFalse(any(p.exists() for p in self.paths))

    def test_stale_survivor(self):
        persist(self.paths[1], EMPTY)
        with self.assertRaises(RuntimeError):
            recover(self.paths, self.pin, 0)
        self.assertFalse(self.paths[0].exists())

    def test_two_stale_copies(self):
        for path in self.paths:
            persist(path, EMPTY)
        with self.assertRaises(RuntimeError):
            recover(self.paths, self.pin, -1)

    def test_incomplete(self):
        persist(self.paths[0], self.state)
        self.paths[0].with_suffix('.next').touch()
        with self.assertRaises(RuntimeError):
            recover(self.paths, self.pin, 1)
        self.assertFalse(self.paths[1].exists())

    def test_unmarked_loss(self):
        persist(self.paths[0], self.state)
        with self.assertRaises(FileNotFoundError):
            recover(self.paths, self.pin, -1)
        self.assertFalse(self.paths[1].exists())

    def test_conflict(self):
        persist(self.paths[0], self.state)
        persist(self.paths[1], EMPTY)
        before = [p.read_bytes() for p in self.paths]
        for target in (-1, 1):
            with self.assertRaises(RuntimeError):
                recover(self.paths, self.pin, target)
        self.assertEqual(before, [p.read_bytes() for p in self.paths])

    def test_corrupt(self):
        self.paths[0].write_bytes(b'[')
        with self.assertRaises(ValueError):
            recover(self.paths, self.pin, 1)
        self.assertFalse(self.paths[1].exists())

    def test_pinned_repair(self):
        persist(self.paths[0], self.state)
        self.assertEqual(recover(self.paths, self.pin, 1), self.state)
        self.assertEqual(recover(self.paths, self.pin, -1), self.state)

class ExternalRecord(unittest.TestCase):
    def test_exact_active_only(self):
        from authority import external_record
        boot = 'a' * 36
        current = [1, 'active', 'A', boot, 'f' * 64]
        pin = fingerprint(current)
        self.assertEqual(external_record(current, pin, 1, boot), current)
        for bad in [None, [], EMPTY, [0, *current[1:]], [1, 'prepared', *current[2:]],
                    [1, 'active', 'B', *current[3:]], [*current[:4], '0' * 64]]:
            with self.assertRaises(RuntimeError):
                external_record(bad, pin, 1, boot)
        for wanted, epoch, owner in [('0' * 64, 1, boot), (pin, 2, boot), (pin, 1, 'b' * 36)]:
            with self.assertRaises(RuntimeError):
                external_record(current, wanted, epoch, owner)
