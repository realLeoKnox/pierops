"""Exercise scan semantics without accessing the developer's Git history."""

import io
from pathlib import Path
import runpy
import unittest
from types import SimpleNamespace
from unittest.mock import patch

scanner = runpy.run_path(str(Path(__file__).with_name("check-public.py")))
scan = scanner["inspect_history"]
read_blob = scanner["read_blob"]


class PublicCheckTests(unittest.TestCase):
    def test_content_is_reused_but_paths_and_commits_are_not(self):
        refs = [b"a" * 40, b"b" * 40]
        oid = b"1" * 40
        clean = b"2" * 40
        body = b"SQLite format 3\0test\n" + b"sk-" + b"x" * 32

        def git(*args):
            if args == ("rev-list", "--all"):
                return b"\n".join(refs)
            self.assertEqual(args[:3], ("ls-tree", "-r", "-z"))
            path = b"safe" if args[-1] == refs[0].decode() else b"copy/.env"
            return (b"100644 blob " + oid + b"\tfile with spaces\0" +
                    b"100644 blob " + clean + b"\t" + path + b"\0")

        stream = (oid + b" blob %d\n" % len(body) + body + b"\n" + clean + b" blob 0\n\n")
        reader = SimpleNamespace(stdin=io.BytesIO(), stdout=io.BytesIO(stream))
        findings = set()
        with patch.dict(scan.__globals__, git=git):
            scan(reader, findings)
        self.assertEqual(reader.stdin.getvalue(), oid + b"\n" + clean + b"\n")
        expected = {"commit bbbbbbbbbb: forbidden path: copy/.env"}
        for ref in refs:
            for issue in ("SQLite database", "possible api-secret"):
                expected.add(f"commit {ref[:10].decode()}: {issue}: file with spaces")
        self.assertEqual(findings, expected)

    def test_invalid_batch_response_never_passes(self):
        for data in (b"", b"aa missing\n", b"bb blob 0\n\n", b"aa tree 0\n\n",
                     b"aa blob 3\nx\n", b"aa blob 1\nx!"):
            with self.subTest(data=data):
                with self.assertRaises(RuntimeError):
                    read_blob(SimpleNamespace(stdin=io.BytesIO(), stdout=io.BytesIO(data)), b"aa")


if __name__ == "__main__":
    unittest.main()
