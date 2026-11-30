#!/usr/bin/env python3
"""Tests for scripts/pr_body.py: python3 scripts/pr_body_test.py"""
from __future__ import annotations

import pathlib
import subprocess
import sys
import unittest

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import pr_body as P  # noqa: E402

TEMPLATE = (HERE.parent / ".github" / "pull_request_template.md").read_text()
GOOD = """## Why

A client leaving as its request went out dropped the node.

## What changed

- The send no longer ends with the client.

## How it was tested

`go test -race ./gateway/` and a new regression test.
"""


class Body(unittest.TestCase):
    def test_a_filled_in_body_passes(self):
        self.assertEqual(P.problems(GOOD), [])
        self.assertEqual(P.problems(GOOD + "\n## Compatibility\n\nGateway only.\n\n## Follow-ups\n\n- Later.\n"), [])

    def test_the_template_as_it_comes_fails(self):
        found = P.problems(TEMPLATE)
        self.assertIn('section "## Why" is empty', found)
        self.assertIn('section "## Compatibility" is empty: delete it or fill it in', found)

    def test_the_template_has_every_section_in_order(self):
        names = [n for n, _ in P.sections(TEMPLATE) if n]
        self.assertEqual(names, list(P.REQUIRED + P.OPTIONAL))

    def test_comments_are_not_text(self):
        body = GOOD.replace("A client leaving as its request went out dropped the node.", "<!-- why -->")
        self.assertIn('section "## Why" is empty', P.problems(body))

    def test_missing_unexpected_duplicate_and_out_of_order_sections(self):
        self.assertIn('missing section "## How it was tested"', P.problems(GOOD.split("## How")[0]))
        self.assertTrue(any("unexpected section" in p for p in P.problems(GOOD + "\n## Owner steps\n\nx\n")))
        self.assertIn('section "## Why" appears more than once', P.problems(GOOD + "\n## Why\n\nagain\n"))
        swapped = "## What changed\n\n- x\n\n## Why\n\ny\n\n## How it was tested\n\nz\n"
        self.assertTrue(any("out of order" in p for p in P.problems(swapped)))

    def test_text_before_the_first_section_fails(self):
        self.assertTrue(any("before the first section" in p for p in P.problems("Intro.\n\n" + GOOD)))

    def test_length(self):
        long = GOOD.replace("- The send no longer ends with the client.", "- " + "x" * P.MAX_CHARS)
        self.assertTrue(any("characters; at most" in p for p in P.problems(long)))
        self.assertEqual(P.problems(GOOD + "<!-- " + "c" * 5000 + " -->"), [])  # comments do not count

    def test_tool_footers_fail(self):
        for line in ("Co-Authored-By: Someone <x@example.com>", "🤖 Generated with [Claude Code](https://claude.com)"):
            self.assertTrue(any("not part of the description" in p for p in P.problems(GOOD + "\n" + line + "\n")), line)

    def test_cli(self):
        ok = subprocess.run([sys.executable, str(HERE / "pr_body.py")], input=GOOD, text=True, capture_output=True)
        self.assertEqual(ok.returncode, 0, ok.stdout)
        bad = subprocess.run([sys.executable, str(HERE / "pr_body.py")], input="", text=True, capture_output=True)
        self.assertEqual(bad.returncode, 1)
        self.assertIn('missing section "## Why"', bad.stdout)


if __name__ == "__main__":
    unittest.main()
