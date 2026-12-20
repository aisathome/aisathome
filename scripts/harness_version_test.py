#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Tests for scripts/harness_version.py: python3 scripts/harness_version_test.py"""
from __future__ import annotations

import pathlib
import subprocess
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import harness_version as H  # noqa: E402


def git(root: pathlib.Path, *args: str) -> None:
    subprocess.run(["git", "-C", str(root), "-c", "user.name=t", "-c", "user.email=t@example.invalid",
                    "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", *args],
                   check=True, capture_output=True)


class Repo(unittest.TestCase):
    """A small repository with a harness at 1.0.0, committed and not tagged."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        (self.root / H.PACKAGE).mkdir(parents=True)
        self.write("1.0.0")
        (self.root / H.PACKAGE / "loop.py").write_text("x = 1\n")
        git(self.root, "init", "-q", "-b", "main")
        self.commit("1.0.0")

    def write(self, version: str, init: str | None = None, changelog: str | None = None) -> None:
        (self.root / H.PYPROJECT).write_text(f'[project]\nname = "h"\nversion = "{version}"\n\n[tool.x]\nversion = "9"\n')
        (self.root / H.INIT).write_text(f'"""doc"""\n__version__ = "{init or version}"\n')
        (self.root / H.CHANGELOG).write_text(f"# Changelog\n\n## [Unreleased]\n\n## [{changelog or version}] - unreleased\n")

    def commit(self, message: str) -> None:
        git(self.root, "add", "-A")
        git(self.root, "commit", "-q", "-m", message)

    def test_a_version_without_a_tag_may_change(self):
        self.assertEqual(H.problems(self.root), [])
        (self.root / H.PACKAGE / "loop.py").write_text("x = 2\n")
        self.commit("change")
        self.assertEqual(H.problems(self.root), [])

    def test_the_tagged_version_unchanged_passes(self):
        git(self.root, "tag", "harness-v1.0.0")
        self.assertEqual(H.problems(self.root, require_tags=True), [])
        # a change outside the package is not a change to the harness
        (self.root / "harness" / "README.md").write_text("docs\n")
        self.commit("docs")
        self.assertEqual(H.problems(self.root, require_tags=True), [])

    def test_a_change_after_the_tag_needs_a_new_version(self):
        git(self.root, "tag", "harness-v1.0.0")
        (self.root / H.PACKAGE / "loop.py").write_text("x = 2\n")
        for state in ("uncommitted", "committed"):
            with self.subTest(state):
                found = H.problems(self.root)
                self.assertEqual(len(found), 1, found)
                self.assertIn("differs from the tag harness-v1.0.0 (harness/aisathome_harness/loop.py)", found[0])
                self.assertIn("still 1.0.0", found[0])
            if state == "uncommitted":
                self.commit("change")
        self.write("1.0.1")
        self.commit("1.0.1")
        self.assertEqual(H.problems(self.root), [])

    def test_a_new_file_after_the_tag_counts_before_it_is_added(self):
        git(self.root, "tag", "harness-v1.0.0")
        (self.root / H.PACKAGE / "new.py").write_text("y = 1\n")
        found = H.problems(self.root)
        self.assertEqual(len(found), 1, found)
        self.assertIn("harness/aisathome_harness/new.py", found[0])

    def test_packaging_changes_after_the_tag_count_and_lint_settings_do_not(self):
        git(self.root, "tag", "harness-v1.0.0")
        py = self.root / H.PYPROJECT
        base = py.read_text()
        py.write_text(base + '\n# a comment\n[tool.ruff]\ntarget-version = "py312"\n')
        self.assertEqual(H.problems(self.root), [])
        py.write_text(base.replace('name = "h"', 'name = "h"\nrequires-python = ">=3.13"'))
        found = H.problems(self.root)
        self.assertEqual(len(found), 1, found)
        self.assertIn("harness/pyproject.toml (its packaging tables)", found[0])
        py.write_text(base + '\n[tool.setuptools.package-data]\n"h" = ["*.md"]\n')
        self.assertIn("its packaging tables", H.problems(self.root)[0])

    def test_an_annotated_tag_is_compared_too(self):
        git(self.root, "tag", "-a", "-m", "release", "harness-v1.0.0")
        self.assertEqual(H.problems(self.root), [])
        (self.root / H.PACKAGE / "loop.py").unlink()
        self.assertIn("differs from the tag", H.problems(self.root)[0])

    def test_the_three_places_must_agree(self):
        self.write("1.0.1", init="1.0.0")
        self.assertIn("__version__ is '1.0.0'", H.problems(self.root)[0])
        self.write("1.0.1", changelog="1.0.0")
        self.assertEqual(H.problems(self.root), ['harness/CHANGELOG.md: no section "## [1.0.1]"'])
        for bad in ("1.0", "01.0.0", "1.0.0rc1"):
            self.write(bad)
            self.assertIn("no version of the form 1.2.3", H.problems(self.root)[0], bad)

    def test_a_checkout_without_tags_fails_when_they_are_required(self):
        self.assertIn("no harness-v* tag", H.problems(self.root, require_tags=True)[0])
        git(self.root, "tag", "harness-v0.9.0")
        self.assertEqual(H.problems(self.root, require_tags=True), [])

    def test_a_shallow_clone_without_the_tag_fails(self):
        self.write("1.0.1")
        self.commit("1.0.1")
        clone = tempfile.TemporaryDirectory()
        self.addCleanup(clone.cleanup)
        subprocess.run(["git", "clone", "-q", "--depth", "1", "--no-tags", self.root.as_uri(), clone.name],
                       check=True, capture_output=True)
        found = H.problems(pathlib.Path(clone.name))
        self.assertEqual(len(found), 1, found)
        self.assertIn("a shallow clone without the tag harness-v1.0.1", found[0])

    def test_outside_git_it_says_so(self):
        plain = tempfile.TemporaryDirectory()
        self.addCleanup(plain.cleanup)
        root = pathlib.Path(plain.name)
        for rel in (H.PYPROJECT, H.INIT, H.CHANGELOG):
            (root / rel).parent.mkdir(parents=True, exist_ok=True)
            (root / rel).write_text((self.root / rel).read_text())
        # GIT_CEILING_DIRECTORIES is not set here: a temporary directory is under no repository
        self.assertIn("not a git checkout", H.problems(root)[0])


class Parsing(unittest.TestCase):
    def test_the_version_is_the_project_tables(self):
        self.assertEqual(H.pyproject_version('[tool.x]\nversion = "9"\n[project]\nversion = "1.2.3"  # now\n'), "1.2.3")
        self.assertIsNone(H.pyproject_version('[tool.x]\nversion = "9"\n'))
        self.assertIsNone(H.init_version("x = 1\n"))
        self.assertFalse(H.changelog_has("## [1.2.30]\n", "1.2.3"))
        self.assertTrue(H.changelog_has("# c\n\n## [1.2.3] - unreleased\n", "1.2.3"))


class ThisRepository(unittest.TestCase):
    def test_the_command_runs_here(self):
        # The real check is CI's own step (with the tags fetched); here only that the command line works.
        r = subprocess.run([sys.executable, str(HERE / "harness_version.py"), "--help"], capture_output=True, text=True)
        self.assertEqual(r.returncode, 0, r.stderr)


if __name__ == "__main__":
    unittest.main()
