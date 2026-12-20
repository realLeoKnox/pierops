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

    def test_nanosecond_age_and_clock_order(self):
        for saved, read, expired, reversed_clock in [
            ("01:00:00Z", "02:00:00Z", False, False),
            ("01:00:00.1Z", "02:00:00.100000000Z", False, False),
            ("01:00:00.100000000Z", "02:00:00.100000001Z", True, False),
            ("01:00:00.100000001Z", "02:00:00.1Z", False, False),
            ("01:00:00.100Z", "02:00:00.900Z", True, False),
            ("01:00:00.000000001Z", "01:00:00Z", False, True),
            ("01:00:00.9Z", "01:00:00.900000001Z", False, False),
        ]:
            with self.subTest(saved=saved, read=read):
                self.row["evidence"]["saved_at"] = "2026-12-20T" + saved
                self.report["as_of"] = "2026-12-20T" + read
                text = render(self.data(), 60)
                self.assertIn(self.report["as_of"], text)
                self.assertEqual("快照超过指定时限" in text, expired)
                self.assertEqual("核对 Hub 时钟" in text, reversed_clock)

    def test_fractional_utc_across_midnight(self):
        self.row["evidence"]["saved_at"] = "2026-12-31T23:59:59.999999999Z"
        self.report["as_of"] = "2027-01-01T01:00:00Z"
        self.assertIn("快照超过指定时限", render(self.data(), 60))
        self.assertNotIn("快照超过指定时限", render(self.data()))

    def test_invalid_utc_stays_rejected(self):
        for stamp in ("2026-02-29T00:00:00Z", "2026-12-20T01:00:00.Z",
                      "2026-12-20T01:00:00.1234567890Z", "2026-12-20T01:00:00+00:00"):
            with self.subTest(stamp=stamp):
                self.report["as_of"] = stamp
                with self.assertRaises(ValueError):
                    render(self.data())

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
