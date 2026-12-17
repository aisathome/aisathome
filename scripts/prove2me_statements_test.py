#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Tests for scripts/prove2me_statements.py: python3 scripts/prove2me_statements_test.py
(standard library only, no network: a stand-in theorem page)."""

import json
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import prove2me_statements as S  # noqa: E402

URL = "https://prove2.me/theorems/7f145aaf-e97f-4d4f-bd5a-1b6d57c5d1fa"
FORMAL = (
    "namespace Toy.Paper\n\n"
    "/-- **Lemma 2.** Doe, Roe, *A Paper About Toy Results*, arXiv:2401.01234v2, §2. -/\n"
    "theorem lemma_2 (n : ℕ) (h : 0 < n) : -- the bound\n"
    '    n ≠ 0 := by sorry\n\nend Toy.Paper\n'
)


def page(when="Oct 30, 2026", formal=FORMAL, source="Doe, Roe, A Paper About Toy Results, arXiv:2401.01234v2, §2, p. 3",
         plain="Let $n$ be **positive**.\n\nDifferences from the source:\n- none"):
    payload = json.dumps('6:["$","div",null,{"className":"h-mh-nl","text":"$14"}]\n14:T' + format(len(plain.encode()), "x") + "," + plain)
    esc = formal.replace("&", "&amp;").replace("<", "&lt;")
    return (
        '<p class="h-pedia-meta">by<!-- --> <a href="/users/x">someone</a> · <!-- -->' + when + '<!-- --> · Mathlib</p>'
        '<div class="uf-tag-chips-row"><span class="uf-tag-chip">toy-results</span><span class="uf-tag-chip">Bad Tag</span><span class="uf-tag-chip">p2o-v1</span></div>'
        '<section class="h-mh-block"><div class="h-mh-block-label">Formal statement</div><pre class="h-mh-statement">'
        + esc + '</pre></section><section class="h-mh-block"><div class="h-mh-block-label">Source</div>'
        '<div class="h-thm-prov-text"><span>' + source + "</span></div></section>"
        "<script>self.__next_f.push([1," + payload + "])</script>"
    )


class Statements(unittest.TestCase):
    def test_comments_and_sorry_go(self):
        self.assertEqual(S.clean_statement(FORMAL), "namespace Toy.Paper\n\ntheorem lemma_2 (n : ℕ) (h : 0 < n) :\n    n ≠ 0\n\nend Toy.Paper")
        self.assertEqual(S.strip_comments('a /- x /- nested -/ y -/ b "--not" -- c'), 'a  b "--not" ')

    def test_entry_keeps_no_person(self):
        e = S.entry(URL, page())
        self.assertEqual(e["published"], "2026-10-30")
        self.assertEqual(e["paper"], "A Paper About Toy Results")
        self.assertEqual(e["arxiv"], "2401.01234")
        self.assertEqual(e["tags"], ["toy-results"])
        self.assertEqual(e["plain"], "Let $n$ be **positive**.")
        text = json.dumps(e)
        for name in ("someone", "Doe", "Roe", "/users/"):
            self.assertNotIn(name, text)

    def test_before_the_licence_terms_nothing_is_kept(self):
        self.assertIsNone(S.entry(URL, page(when="Sep 24, 2026")))
        self.assertIsNotNone(S.entry(URL, page(when="Sep 25, 2026")))
        self.assertIsNone(S.entry(URL, page(when="")))

    def test_paper_titles_from_source_lines(self):
        cases = {
            "Kasiviswanathan, Lee, Raskhodnikova and Smith, What Can We Learn Privately?, arXiv:0803.0924v3, pp. 30–31": "What Can We Learn Privately?",
            "Sethi and Cheng, Optimality of (s, S) policies in inventory models, Oper. Res. 45(6) (1997), p. 934": "Optimality of (s, S) policies in inventory models",
            "Kelso and Crawford, Job matching, coalition formation, and gross substitutes, Econometrica 50 (1982)": "Job matching, coalition formation, and gross substitutes",
            "Ekmekci, White & Wu, Platform Competition: The Net Fee Model, accepted working-paper version (December 12, 2024)": "Platform Competition: The Net Fee Model",
            "Alrabiah, Arunachalam, Grewal and Wright, arXiv:2608.00265v1, Lemma 5.7, p. 26": None,
            "Oper. Res. 68(5), Theorem 6, p. 1434": None,
            "Wikipedia, Special relativity, https://en.wikipedia.org/wiki/Special_relativity": None,
            "chaomeng chen, Junhao Dong, STOC 2027 submission #1424 (October 2026), Lemma 4.7": None,
            "Johnson, Jungbauer, Preuss, Online Advertising, Data Sharing, and Consumer Control, SSRN 3": None,
        }
        for source, want in cases.items():
            self.assertEqual(S.paper_from_source(source), want, source)


if __name__ == "__main__":
    unittest.main()
