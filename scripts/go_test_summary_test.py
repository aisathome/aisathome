#!/usr/bin/env python3
"""Tests for scripts/go_test_summary.py: python3 scripts/go_test_summary_test.py"""
from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import go_test_summary as S  # noqa: E402

PLAIN = """ok  \tgithub.com/x/y/node\t1.2s
--- FAIL: TestPressureCountsRequests (0.13s)
    pressure_test.go:416: outcomes map[refused:1]
FAIL
FAIL\tgithub.com/x/y/gateway\t12.0s
"""

VERBOSE = """-test.shuffle 1796065534916218964
=== RUN   TestOther
--- PASS: TestOther (0.01s)
=== RUN   TestRoutingByContext
time=2026-11-30T20:00:00Z level=INFO msg=noise
    guards_test.go:418: too long for every node: 400 {"error":"x"}
         (5.05s)
--- FAIL: TestRoutingByContext (15.75s)
=== RUN   TestSub
=== RUN   TestSub/one
    sub_test.go:9: bad
--- FAIL: TestSub (0.00s)
    --- FAIL: TestSub/one (0.00s)
FAIL
"""

RACE = """2026-11-30T19:00:00.1234567Z ==================
2026-11-30T19:00:00.1234567Z WARNING: DATA RACE
2026-11-30T19:00:00.1234567Z Read at 0x00c000780b58 by goroutine 616:
2026-11-30T19:00:00.1234567Z   bytes.(*Buffer).String()
2026-11-30T19:00:00.1234567Z ==================
2026-11-30T19:00:00.1234567Z --- FAIL: TestPilotProcessSigterm (366.72s)
2026-11-30T19:00:00.1234567Z     testing.go:1867: race detected during execution of test
"""


class Parse(unittest.TestCase):
    def test_plain_output_keeps_the_message(self):
        r = S.parse(PLAIN)
        self.assertEqual([(f.test, f.lines) for f in r.failures],
                         [("TestPressureCountsRequests", ["pressure_test.go:416: outcomes map[refused:1]"])])
        self.assertEqual(r.packages, ["github.com/x/y/gateway"])

    def test_verbose_output_takes_the_lines_after_the_run(self):
        r = S.parse(VERBOSE)
        byname = {f.test: f.lines for f in r.failures}
        self.assertEqual(byname["TestRoutingByContext"],
                         ['guards_test.go:418: too long for every node: 400 {"error":"x"}', "(5.05s)"])
        self.assertEqual(byname["TestSub/one"], ["sub_test.go:9: bad"])
        self.assertIn("TestSub", byname)
        self.assertNotIn("TestOther", byname)
        self.assertEqual(r.seeds, ["1796065534916218964"])

    def test_races_and_timestamps(self):
        r = S.parse(RACE)
        self.assertEqual(len(r.races), 1)
        self.assertEqual(r.races[0][0], "WARNING: DATA RACE")
        self.assertEqual(r.failures[0].test, "TestPilotProcessSigterm")

    def test_timeout_panic(self):
        r = S.parse("panic: test timed out after 10m0s\n\trunning tests:\n\t\tTestSlow (10m0s)\n")
        self.assertEqual(len(r.timeouts), 1)
        self.assertFalse(r.empty())

    def test_a_passing_log_prints_nothing(self):
        self.assertTrue(S.parse("=== RUN   TestA\n--- PASS: TestA (0.00s)\nPASS\nok\tx\t1s\n").empty())

    def test_markdown(self):
        md = S.markdown("test (Linux)", [S.parse(VERBOSE), S.parse(RACE)])
        self.assertIn("### Go test failures: test (Linux)", md)
        self.assertIn("`TestRoutingByContext` (15.75s)", md)
        self.assertIn("Shuffle seed(s): `1796065534916218964`", md)
        self.assertIn("<summary>DATA RACE</summary>", md)

    def test_markdown_is_bounded(self):
        big = "".join(f"--- FAIL: Test{i} (0.00s)\n    x_test.go:1: {'y' * 200}\n" for i in range(2000))
        self.assertLess(len(S.markdown("t", [S.parse(big)])), S.MAX_CHARS + 200)


if __name__ == "__main__":
    unittest.main()
