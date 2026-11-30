#!/usr/bin/env python3
"""Tests for scripts/flake_report.py: python3 scripts/flake_report_test.py (no network)"""
from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import flake_report as F  # noqa: E402


def hit(test: str, branch: str, sha: str, at: str = "2026-11-30T10:00:00Z") -> F.Hit:
    return F.Hit(test, "test", branch, sha, at, "https://example.test/job", "x_test.go:1: failed")


class Classify(unittest.TestCase):
    def rows(self, *hits: F.Hit) -> dict:
        rows: dict = {}
        for h in hits:
            rows.setdefault((h.test, "test"), F.Row(h.test, "test")).hits.append(h)
        return rows

    def test_a_pass_of_the_same_commit_is_intermittent(self):
        rows = self.rows(hit("TestA", "fix/a", "s1"))
        F.classify(rows, {"s1"})
        self.assertEqual(rows[("TestA", "test")].why, "same commit passed")

    def test_failures_on_two_branches_are_intermittent(self):
        rows = self.rows(hit("TestB", "fix/a", "s1"), hit("TestB", "main", "s2"))
        F.classify(rows, set())
        self.assertEqual(rows[("TestB", "test")].why, "2 branches")

    def test_one_branch_fixed_by_its_next_commit_is_not(self):
        rows = self.rows(hit("TestC", "feat/c", "s1"), hit("TestC", "feat/c", "s2"))
        F.classify(rows, {"s3"})
        self.assertEqual(rows[("TestC", "test")].why, "")

    def test_job_base_drops_the_matrix_suffix(self):
        self.assertEqual(F.job_base("e2e (2)"), "e2e")
        self.assertEqual(F.job_base("test"), "test")

    def test_markdown_lists_intermittent_first(self):
        rows = self.rows(hit("TestB", "fix/a", "s1"), hit("TestB", "main", "s2"), hit("TestC", "feat/c", "s3"))
        F.classify(rows, set())
        md = F.markdown(rows, 7, 1)
        self.assertLess(md.index("`TestB`"), md.index("## Other"))
        self.assertIn("- `TestC` (test): 1 on feat/c", md)
        self.assertIn("1 failed job log(s) had expired", md)


if __name__ == "__main__":
    unittest.main()
