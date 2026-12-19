"""Offline regression cases for the allowlisted handoff reader."""

import json
from pathlib import Path
import runpy
import unittest

render = runpy.run_path(str(Path(__file__).with_name("fabric-handoff.py")))["render"]


class HandoffTests(unittest.TestCase):
    def setUp(self):
        self.row = dict(index=1, revision=4, members=2, open_alerts=1, unacknowledged=1,
                        coverage="partial", remaining_rounds=0, stale_plan=False,
                        last_patrol="partial", notifications_enabled=True,
                        queued_or_sending=0, retained_delivery_issues_24h=1,
                        evidence=dict(revision=4, samples=1, members=2,
                                      saved_at="2026-12-20T01:00:00.123456789Z"))
        self.report = dict(schema="pierops.fabric.handoff.v1", as_of="2026-12-20T02:00:00Z",
                           networks=[self.row])

    def data(self):
        return json.dumps(self.report).encode()

    def test_review(self):
        text = render(self.data(), 30)
        for term in ("部分 1/2", "超过指定时限", "检查通知记录", "后台执行 未记录"):
            self.assertIn(term, text)
        self.report["background_paused"] = True
        self.assertIn("后台执行 已暂停", render(self.data()))

    def test_disallow_unexpected_data(self):
        for field, value in [("name", "internal"), ("last_patrol", "arbitrary"),
                             ("members", True), ("unacknowledged", 2), ("index", 0),
                             ("coverage", "complete"), ("remaining_rounds", 13)]:
            with self.subTest(field=field):
                self.report["networks"] = [{**self.row, field: value}]
                with self.assertRaises(ValueError):
                    render(self.data())

    def test_invalid_input(self):
        with self.assertRaises(ValueError):
            render(self.data().replace(b'"index": 1', b'"index": 1, "index": 1'))
        with self.assertRaises(ValueError):
            render(self.data() + b" " * (2 * 1024 * 1024))
        self.row["evidence"]["saved_at"] = "not-a-time"
        with self.assertRaises(ValueError):
            render(self.data())


if __name__ == "__main__":
    unittest.main()
