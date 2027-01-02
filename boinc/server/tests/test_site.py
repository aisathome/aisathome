# SPDX-License-Identifier: Apache-2.0
"""Offline checks of the BOINC project's site files (boinc/server; no host, no deploy):

- files/boinc_config.py applied to the stock project's tasks (tools/make_project at server 1.6.3): the statistics
  exports (db_dump) on, team_import off and kept off;
- the message boards: the board script (files/create_forums_aihome.php), the moderator script, and what the templates
  say about them (gui_urls.xml, project.inc's settings and post rules, about.php);
- the links to aisathome.org (the strip above the banner, the menu, the footer) and the style (files/aihome.css);
- requirements, how to join and the status (about.php, the front page's description), following the plan classes and
  the template switches;
- sign-up, consent (files/consent_types_aihome.php), outgoing mail and its limits, validated addresses (project.inc);
- the credit page's numbers; the titles, descriptions and link previews (project.inc's aihome_head_meta(), the
  sitemap); the front page's science panel (files/science.py).
Templates are rendered as Ansible's template module does (helpers.render)."""

import importlib.util
import json
import re
import subprocess
import sys
import xml.etree.ElementTree as ET

import pytest

from helpers import FILES, MASTER, VALUES, render

# The settings the deploy passes to boinc_config.py for the scheduled tasks.
BOINC_CONFIG = {"tasks_disabled": {"db_dump": 0, "run_in_ops ./team_import.php": 1}, "tasks_period": {"db_dump": "1 hour"}}


# The <tasks> make_project writes at server 1.6.3 (tools/make_project, Checked at 351ad42a1): db_dump and team_import
# disabled, the rest enabled.
STOCK_TASKS = [
    ("antique_file_deleter -d 2", 0),
    ("db_dump -d 2 --dump_spec ../db_dump_spec.xml", 1),
    ("run_in_ops ./update_uotd.php", 0),
    ("run_in_ops ./update_forum_activities.php", 0),
    ("update_stats", 0),
    ("run_in_ops ./update_profile_pages.php", 0),
    ("run_in_ops ./team_import.php", 1),
    ("run_in_ops ./notify.php", 0),
    ("run_in_ops ./badge_assign.php", 0),
]


def stock_config(tmp_path, tasks=STOCK_TASKS):
    tasks_xml = "".join(f"<task><period>24 hours</period><output>x.out</output><cmd>{c}</cmd><disabled>{d}</disabled></task>"
                        for c, d in tasks)
    f = tmp_path / "config.xml"
    f.write_text(f"<boinc><config><long_name>x</long_name></config><daemons/><tasks>{tasks_xml}</tasks></boinc>\n")
    return f


def apply_config(tmp_path, cfg, settings, *extra):
    s = tmp_path / "settings.json"
    s.write_text(json.dumps(settings))
    r = subprocess.run([sys.executable, str(FILES / "boinc_config.py"), str(cfg), str(s), *extra],
                       capture_output=True, text=True, timeout=30)
    assert r.returncode == 0, r.stderr
    tasks = {t.findtext("cmd"): t.findtext("disabled") for t in ET.parse(cfg).getroot().find("tasks")}
    return r.stdout.strip(), tasks


def test_the_exports_run_every_hour(tmp_path):
    cfg = stock_config(tmp_path)
    settings = {"tasks_period": BOINC_CONFIG["tasks_period"]}
    assert apply_config(tmp_path, cfg, settings)[0] == "changed: ~task db_dump period"
    periods = {t.findtext("cmd").split()[0]: t.findtext("period") for t in ET.parse(cfg).getroot().find("tasks")}
    assert periods.pop("db_dump") == "1 hour" and set(periods.values()) == {"24 hours"}
    assert apply_config(tmp_path, cfg, settings)[0] == "unchanged"


def test_stock_project_gets_db_dump_on_team_import_off(tmp_path):
    cfg = stock_config(tmp_path)
    out, tasks = apply_config(tmp_path, cfg, {"tasks_disabled": BOINC_CONFIG["tasks_disabled"]})
    assert out == "changed: ~task db_dump"
    assert tasks["db_dump -d 2 --dump_spec ../db_dump_spec.xml"] == "0"
    assert tasks["run_in_ops ./team_import.php"] == "1"
    # Everything else as make_project left it.
    assert {c: d for c, d in tasks.items() if not c.startswith(("db_dump", "run_in_ops ./team_import"))} == {
        c: str(d) for c, d in STOCK_TASKS if not c.startswith(("db_dump", "run_in_ops ./team_import"))}
    # Idempotent: a second run changes nothing.
    assert apply_config(tmp_path, cfg, {"tasks_disabled": BOINC_CONFIG["tasks_disabled"]})[0] == "unchanged"


def test_team_import_switched_on_by_hand_is_switched_off_again(tmp_path):
    tasks = [(c, 0 if c.startswith("run_in_ops ./team_import") else d) for c, d in STOCK_TASKS]
    out, got = apply_config(tmp_path, stock_config(tmp_path, tasks), {"tasks_disabled": BOINC_CONFIG["tasks_disabled"]})
    assert "~task run_in_ops ./team_import.php" in out and got["run_in_ops ./team_import.php"] == "1"


def test_plan_reports_and_changes_nothing(tmp_path):
    cfg = stock_config(tmp_path)
    before = cfg.read_text()
    out, _ = apply_config(tmp_path, cfg, {"tasks_disabled": BOINC_CONFIG["tasks_disabled"]}, "--check")
    assert out.startswith("changed") and cfg.read_text() == before


FORUMS = (FILES / "create_forums_aihome.php").read_text()


MODERATOR = (FILES / "forum_moderator_aihome.php").read_text()


def test_board_script_has_our_three_boards_and_no_die():
    assert not re.search(r"^\s*die\(", FORUMS, re.M), "the stock script's die() stops it"
    assert "$cli_only = true;" in FORUMS
    code = FORUMS.split("$BOARDS = [", 1)[1].split("];", 1)[0]
    boards = re.findall(r'\[(\d+), "([^"]+)", "[^"]+", ([01])\]', code)
    assert boards == [("0", "News", "1"), ("1", "Number crunching", "0"), ("0", "Problems and questions", "0")]
    cats = re.findall(r'\[(\d+), "([^"]*)", ([01]), \[', code)
    assert cats == [("0", "", "0"), ("1", "Help", "1")], "News and Number crunching plain, the help desk on its own"
    # Idempotent: looks a board up by name before it inserts one.
    assert FORUMS.index("BoincForum::lookup(") < FORUMS.index("BoincForum::insert(")
    assert FORUMS.index("BoincCategory::lookup(") < FORUMS.index('$db->insert("category"')


def test_moderator_script_sets_moderator_and_administrator_only():
    assert "$want[S_MODERATOR] = \"1\";" in MODERATOR and "$want[S_ADMIN] = \"1\";" in MODERATOR
    assert MODERATOR.count("$want[") == 2, "no other flag is set"
    assert "$cli_only = true;" in MODERATOR and "(int)$argv[1]" in MODERATOR


def test_project_inc_board_settings_and_rules():
    inc = render("project.inc.j2")
    assert "define('REQUIRE_LOGIN_FORUM', false);" in inc and "define('REQUIRE_LOGIN', false);" in inc
    assert "define('NEED_CREDIT_TO_POST_EXCEPT_HELP', true);" in inc
    rules = inc.split("function project_forum_post_rules()", 1)[1].split("\n}", 1)[0]
    items = [i.strip() for i in rules.split("<li>")[1:]]
    assert len(items) == 3
    assert "never for criticism" in rules and "other projects, statistics sites or BOINC itself" in rules


def test_about_sends_problems_to_the_board():
    about = render("about.php.j2")
    assert 'href="forum_index.php"' in about and "forums open later" not in about


def navbar(**over):
    inc = render("project.inc.j2", **over)
    assert "sample_navbar(" not in inc.split("function project_banner", 1)[1], "project_banner uses ours"
    return inc.split("function aihome_navbar(", 1)[1].split("\nfunction ", 1)[0]


def test_navbar_login_pages_only_for_members():
    nav = navbar()
    # Each page that needs a login (REQUIRE_LOGIN or a user's own page) sits inside an `if ($user)` block.
    for page in ("prefs.php?subset=project", "prefs.php?subset=global", ".HOME_PAGE"):
        line = next(i for i, l in enumerate(nav.splitlines()) if page in l)
        assert "if ($user) {" in nav.splitlines()[line - 1] or "if ($user) {" in nav.splitlines()[line - 2], page


SITE_LINKS = [("aisathome.org", "/"), ("Science", "/science/"), ("Network", "/network/"), ("Docs", "/docs/"),
              ("AIs@home account", "/account")]


def php_echo(fn):
    """What a PHP function's single-quoted pieces print, in order (its comments, calls and "\\n" left out)."""
    code = re.sub(r"(^|;)\s*//.*$", r"\1", fn, flags=re.M)
    return "".join(re.findall(r"'((?:[^'\\]|\\.)*)'", code))


def test_strip_above_the_banner_lists_them_in_order():
    banner = render("project.inc.j2").split("function project_banner(", 1)[1].split("\n}\n", 1)[0]
    assert banner.index('class="aihome-strip"') < banner.index('class="aihome-banner"') < banner.index("aihome_navbar(")
    strip = banner.split('<nav class="aihome-strip" aria-label="aisathome.org"><div>', 1)[1].split("</div></nav>", 1)[0]
    assert re.findall(r'<a href="([^"]+)">([^<]+)</a>', strip) == [("https://aisathome.org" + p, l) for l, p in SITE_LINKS]
    one = render("project.inc.j2", boinc_site_links=[{"label": "FAQ", "path": "/faq/"}])
    assert one.count('class="aihome-strip"') == 1 and '<a href="https://aisathome.org/faq/">FAQ</a>' in one
    assert "/science/" not in one.split("function project_banner(", 1)[1].split("\n}\n", 1)[0]


def test_menu_starts_with_aisathome_and_keeps_it_in_the_project_menu():
    nav = navbar()
    lines = [l.strip() for l in nav.splitlines() if l.strip()]
    start = next(i for i, l in enumerate(lines) if l.startswith("navbar_start("))
    assert lines[start + 1] == 'navbar_item("aisathome.org", "https://aisathome.org/");'
    assert '$x[] = ["aisathome.org", "https://aisathome.org/"];' in nav


@pytest.mark.parametrize("boards", [True, False])
def test_community_menu_ends_with_the_community_page(boards):
    nav = navbar(boinc_forums_enabled=boards)
    menu = nav.split('navbar_menu(tra("Computing"), $x);', 1)[1].split('navbar_menu(tra("Community"), $x);', 1)[0]
    items = [l.strip() for l in menu.splitlines() if l.strip().startswith("$x[] = ")]
    assert items[-1] == '$x[] = ["Discord, Reddit, GitHub", "https://aisathome.org/community/"];'
    assert nav.count("/community/") == 1 and len(items) == (4 if boards else 3)


@pytest.mark.parametrize("boards", [True, False])
def test_footer_links_the_boards_the_dev_log_and_the_contact_address(boards):
    inc = render("project.inc.j2", boinc_forums_enabled=boards)
    footer = inc.split("function project_footer(", 1)[1].split("\n}\n", 1)[0]
    out = php_echo(footer)
    assert out.startswith('<footer class="aihome-footer"><a href="https://aisathome.org">aisathome.org</a> &middot; ')
    assert ('forum_index.php">Message boards</a>' in out) is boards
    assert (' &middot; <a href="https://aisathome.org/community/">Community</a>'
            ' &middot; <a href="https://aisathome.org/leaderboard/">Leaderboard</a>'
            ' &middot; <a href="https://aisathome.org/devlog/">Dev log</a>') in out
    assert ' &middot; <a href="mailto:contact@aisathome.org">contact@aisathome.org</a>' in out
    assert "Powered by BOINC" in footer and "pb_boinc.gif" in footer and "</footer>" in footer


def test_about_names_16_gb_cards_that_pass_the_speed_test():
    # The 16 GB examples are cards that pass; the slowest one that does is named as that, and no RTX 4060 Ti is offered.
    about = " ".join(re.sub(r"<[^>]+>", "", render("about.php.j2")).split())
    assert "NVIDIA, 16 GB, RTX 30, 40 or 50 series class, for example RTX 4080 or 5070 Ti" in about
    assert ("The slowest card that passes the speed test below is the RTX 5060 Ti 16 GB: about 14 tokens a second, just "
            "above the floor") in about
    assert "at least 12 tokens a second" in about and "4060" not in about


def test_front_page_points_to_the_boards_while_they_are_open():
    line = '<li>Questions, credit and settings: the <a href="forum_index.php">message boards</a></li>'
    assert render("project_description.php.j2").count(line) == 1
    assert "forum_index.php" not in render("project_description.php.j2", boinc_forums_enabled=False)


def test_strip_style_is_small_and_loads_nothing():
    css = (FILES / "aihome.css").read_text()
    rules = re.findall(r"^(\.aihome-strip[^{]*)\{([^}]*)\}", css, re.M)
    assert len(rules) == 4, [r[0] for r in rules]
    body = " ".join(b for _, b in rules)
    assert "flex-wrap: wrap" in body and "url(" not in body and "@import" not in body
    assert not re.search(r"#[0-9a-fA-F]{3,8}\b|rgba?\(", body), "only the banner's own colour variables"


def text(html):
    return re.sub(r"\s+", " ", re.sub(r"<[^>]+>", " ", html))


@pytest.mark.parametrize("bridge", [False, True])
@pytest.mark.parametrize("optin", [False, True])
def test_requirements_follow_the_server(bridge, optin):
    about = render("about.php.j2", boinc_bridge_prod_enabled=bridge, boinc_pilot_chat_optin=optin)
    front = render("project_description.php.j2", boinc_bridge_prod_enabled=bridge, boinc_pilot_chat_optin=optin)
    for page in (about, front):
        assert "libzip" not in page, "the wrapper is static"
        assert not re.search(r"\d+ of \d+ proofs|proofs submitted so far|17 November", page), "stale proof count"
        assert "planned before the public" not in page and "not yet: it needs its own app version" not in page
    req = text(about.split('id="requirements"', 1)[1].split('id="join"', 1)[0])
    assert 'id="credit"' not in req, "Requirements, then How to join"
    # The plan classes on the server: cuda_big/cuda_big_bw from 23,000 MiB, cuda_std/cuda_std_bw from 15,500 MiB, sm_86-89
    # and sm_120 (files/plan_class_spec.xml).
    assert "24 GB or more , RTX 30, 40 or 50 series" in req and "16 GB , RTX 30, 40 or 50 series" in req
    assert "525.60.13" in req and "for RTX 50, 570.26 or newer on Linux and 570.65 or newer on Windows" in req
    # The pilot's speed floor (node/setup/tiers.go, MinDecodeTPS), 12 since app version 1.12.
    assert "at least 12 tokens a second after a long (32,000-token) prompt" in req
    # A card below it (node/pilot: slowCacheFor 6 h; postpone.go postpones on Linux only).
    assert "A pass is kept for 7 days. A card below that is not tested again for 6 hours: on Linux" in req
    assert "shows the task as postponed, with the reason" in req and "on Windows the task ends with an error" in req
    assert "ends its task" not in req
    # RTX 50 runs on both systems since app version 1.07; AMD cards have a released app version since 1.13 (Vulkan).
    assert "Linux only" not in req + text(front)
    assert "AMD support is new, see below" in req and "through Vulkan, since app version 1.13" in req
    assert "one card has passed the speed test below so far, a Radeon Pro VII on Linux" in req
    assert "No AMD card has been confirmed on Windows yet" in req
    assert "AMD: no minimum version is checked" in req and "a current driver with Vulkan support" in req
    assert "finds an AMD card through OpenCL" in req                # no OpenCL: BOINC reports no AMD GPU, no work
    assert "or an AMD card with 16 GB or more, on 64-bit Windows" in text(front)
    assert "AMD cards are supported since app version 1.13" in text(front)
    assert "not confirmed on Windows yet" in text(front)
    for page in (req, text(front)):
        assert "test version" not in page and "Run test applications" not in page, "AMD left beta with 1.13"
    assert "glibc 2.34" in req and "Ubuntu 22.04, Debian 12" in req
    # BOINC before 7.20 reads every NVIDIA card as 4 GB (the project's min_core_client_version)
    assert "version 7.20 or newer" in req and "Ubuntu 22.04's own package is 7.18" in req
    assert "An NVIDIA or AMD card, on Linux or Windows (64-bit)." in req
    assert "16 GB or more" in text(front) and "Ubuntu 22.04, Debian 12" in text(front)


def test_plan_classes_are_what_the_page_says():
    spec = ET.parse(FILES / "plan_class_spec.xml").getroot()
    pcs = {pc.findtext("name"): (int(pc.findtext("min_gpu_ram_mb")), int(pc.findtext("min_nvidia_compcap")),
                                 int(pc.findtext("min_driver_version"))) for pc in spec if pc.findtext("gpu_type") == "nvidia"}
    # cuda_big_old and cuda_std_old (compute capability 7.0 to 8.0) are not on the page: no such card has served.
    assert pcs == {"cuda_big": (23000, 806, 52560), "cuda_big_bw": (23000, 1200, 57026),
                   "cuda_std": (15500, 806, 52560), "cuda_std_bw": (15500, 1200, 57026),
                   "cuda_big_old": (23000, 700, 52560), "cuda_std_old": (15500, 700, 52560),
                   # The 12 GB classes: their only app versions are the Muse family's betas, which only hosts that run
                   # test applications get; the page's "16 GB or more" stays true for everyone else.
                   "cuda_small": (11500, 806, 52560), "cuda_small_bw": (11500, 1200, 57026),
                   "cuda_small_old": (11500, 700, 52560)}, "change about.php.j2 with it"
    # AMD's have the two tiers' memory and no driver minimum: the page says "16 GB or more" and "no minimum version".
    amd = {pc.findtext("name"): (int(pc.findtext("min_gpu_ram_mb")), pc.findtext("min_driver_version"))
           for pc in spec if pc.findtext("gpu_type") != "nvidia"}
    assert amd == {"amd_big": (23000, None), "amd_std": (15500, None), "amd_small": (11500, None)}, "change about.php.j2 with it"
    # Only the cuda classes need AVX2 and what comes with it (the Linux CUDA engine's baseline); the page says so.
    feats = {pc.findtext("name"): [f.text for f in pc.findall("cpu_feature")] for pc in spec}
    assert feats == {**{n: ["avx2", "fma", "f16c", "bmi2"] for n in pcs}, **{n: [] for n in amd}}, "change about.php.j2 with it"
    req = text(render("about.php.j2").split('id="requirements"', 1)[1].split("<h2", 1)[0])
    assert "with an NVIDIA card, one with AVX2" in req and "AMD cards do not need it." in req


def join_text(**over):
    return text(render("about.php.j2", **over).split('id="join"', 1)[1].split('id="credit"', 1)[0])


@pytest.mark.parametrize("invite", [False, True])
def test_join_steps_both_paths_once_the_prod_bridge_runs(invite):
    join = join_text(boinc_bridge_prod_enabled=True, boinc_invite_required=invite)
    assert "Starting on aisathome.org" in join and "Run on BOINC" in join
    assert "Starting on BOINC" in join and "Claim a BOINC account" in join
    assert ("invitation code" in join) == invite
    assert f"boinccmd --lookup_account {MASTER}" in join and f"boinccmd --project_attach {MASTER}" in join
    assert ("Use the same email address as on your other BOINC projects so your credit combines across projects "
            "(cross-project ID).") in join
    # "Run on BOINC" takes the person's own, checked address: no made-up one.
    assert "made-up address" not in join and "if you want cross-project statistics" not in join


@pytest.mark.parametrize("invite", [False, True])
def test_join_steps_without_the_prod_bridge_only_the_boinc_path(invite):
    join = join_text(boinc_invite_required=invite)
    assert "Run on BOINC" not in join and "Claim a BOINC account" not in join, "nothing serves those requests yet"
    assert ("invitation code" in join) == invite and f"boinccmd --project_attach {MASTER}" in join
    assert "(cross-project ID)." in join


def test_join_steps_open_sign_up_start_in_boinc_manager():
    join = join_text()
    assert "Anyone can join." in join and "invitation" not in join
    assert "No, new user" in join and '"Volunteer" and a number' in join and "Account information" in join
    assert "account manager (such as BAM!) start the same way" in join
    assert "signup.php" in render("about.php.j2"), "the site's Join is the second way and the one for boinccmd"
    assert "boinccmd --create_account sends no consent" in join
    closed = join_text(boinc_invite_required=True)
    assert "BOINC Manager cannot create the account for you here, because of the code." in closed
    assert "No, new user" not in closed


@pytest.mark.parametrize("invite", [False, True])
def test_status_follows_the_sign_up_switch(invite):
    front = text(render("project_description.php.j2", boinc_invite_required=invite))
    info = render("project.inc.j2", boinc_invite_required=invite).split("function project_rules_policies()", 1)[1]
    faq = render("about.php.j2", boinc_invite_required=invite)
    assert ("invitation-only alpha" in front) == invite and ("Status: alpha. Anyone can join" in front) != invite
    assert ("an invitation-only alpha" in info) == invite and ("project is in alpha" in info) != invite
    assert ("Why invitation-only?" in faq) == invite


@pytest.mark.parametrize("invite", [False, True])
def test_project_inc_invitation_code_only_when_required(invite):
    inc = render("project.inc.j2", boinc_invite_required=invite)
    code = "\n".join(l for l in inc.splitlines() if not l.lstrip().startswith("//"))
    for d in ("INVITE_CODES", "INVITE_CODES_RPC"):
        assert (f'define("{d}", \'/^0123456789abcdef0123$/\');' in code) == invite
    assert ("0123456789abcdef0123" in inc) == invite, "no code in project.inc while sign-up is open"


def test_project_inc_anti_spam_for_open_sign_up():
    inc = render("project.inc.j2")
    for line in ("define('TEAM_CREATE_NEED_CREDIT', true);", "define('POST_MAX_LINKS', 3);",
                 "define('NEED_CREDIT_TO_POST_EXCEPT_HELP', true);", 'define("DISABLE_PROFILES", true);'):
        assert line in inc, line


def test_project_inc_sends_no_applicant_data_to_stopforumspam():
    # On, BOINC's is_valid_email_sfs() (html/inc/email.inc, 1.6.3) sends the email and IP address of each sign-up
    # and address change to stopforumspam.com; the privacy notice names no such recipient.
    # Every line that names the flag outside a comment is the one plain define, so neither a second live define
    # nor a define kept only inside a /* */ block passes.
    code = re.sub(r"/\*.*?\*/", "", render("project.inc.j2"), flags=re.S)
    named = [l.strip() for l in code.splitlines()
             if "USE_STOPFORUMSPAM" in l.upper() and not l.lstrip().startswith("//")]
    assert named == ['define("USE_STOPFORUMSPAM", false);'], named


def test_project_inc_sign_up_functions():
    inc = render("project.inc.j2")
    terms = inc.split("function aihome_join_terms()", 1)[1].split("\n}\n", 1)[0]
    # BOINC's own panel and box (html/inc/account.inc create_account_form(), 1.6.3), only with ENROLL and the file.
    assert "check_consent_type(CONSENT_TYPE_ENROLL)" in terms and "check_termsofuse()" in terms
    assert 'array(array("agree_to_terms_of_use", "", false))' in terms and "TERMSOFUSE_FILE" in terms
    # The text in a box that scrolls and takes keyboard focus; the checkbox is printed after the panel, outside it.
    box, after = terms.split("panel(tra('Terms of Use')", 1)[1].split("\n    });\n", 1)
    assert '<div class="aihome-terms" tabindex="0" role="region" aria-label="\'' in box and "nl2br($terms_of_use)" in box
    assert "form_checkboxes(" in after and "form_checkboxes(" not in box
    name = inc.split("function aihome_rpc_screen_name($user, $source)", 1)[1].split("\n}\n", 1)[0]
    assert '$source === "aisathome.org" && aihome_from_compose_network()' in name, \
        "the bridge's accounts (from inside the compose network) keep the name chosen on aisathome.org"
    consent = inc.split("function aihome_rpc_consent($consent_flag)", 1)[1].split("\n}\n", 1)[0]
    assert '$consent_flag !== null && $consent_flag !== "1"' in consent and "ERR_ACCT_REQUIRE_CONSENT" in consent
    net = inc.split("function aihome_from_compose_network()", 1)[1].split("\n}\n", 1)[0]
    assert 'explode("/", "192.0.2.0/24")' in net and '$_SERVER["REMOTE_ADDR"]' in net
    web = inc.split("function aihome_valid_web_name($name, &$reason)", 1)[1].split("\n}\n", 1)[0]
    assert "is_valid_user_name($name, $reason)" in web
    pat = re.search(r"preg_match\('(/.*/i)'", web).group(1)
    php_re = re.compile(pat[1:-2], re.I)
    for name_ in ("Volunteer 12", "volunteer12", "VOLUNTEER_7", "Volunteer-3", "Volunteer.9"):
        assert php_re.search(name_), name_
    for name_ in ("Volunteer", "Volunteer Kari", "Kari Volunteer 12", "Volunteers 2"):
        assert not php_re.search(name_), name_
    assert '"Volunteer ".intval($user->id)' in name and "BoincDb::escape_string($name)" in name


def test_credit_text_follows_the_prod_bridge():
    assert "Not granted yet." in render("about.php.j2")
    on = render("about.php.j2", boinc_bridge_prod_enabled=True)
    assert "Not granted yet." not in on and "Granted 6 hours after a task ends." in on
    assert "work units are still made by hand" in text(render("project_description.php.j2"))
    assert "made by hand" not in render("project_description.php.j2", boinc_bridge_prod_enabled=True)


def test_credit_page_numbers():
    page = text(render("credit.php.j2").split("?>", 1)[1])
    # One measurement: 384,745 credit in 48,355 node-seconds = 28,644 an hour.
    credit = 1923401 * 0.125 + 4020758 * 0.0125 + 75248584 * 0.00125
    per_hour = credit / (48355 / 3600)
    assert round(per_hour, -2) == 28600
    assert "About 28,600 credit per hour on an RTX 3090" in page and "28,750" not in page
    assert f"about {round(per_hour * 4, -3):,.0f}" in page and f"about {round(per_hour * 24, -4):,.0f}" in page
    # The caps: the gateway's connector defaults and the bridge's max_granted_credit.
    assert "150,000 per task" in page and "1,800,000 per account per day" in page
    assert 1.2 < 150000 / (per_hour * 4) < 1.4 and 1.2 < 1800000 / (per_hour * 24 * 2) < 1.4, "about 1.3 times"
    # The same rates as about.php, the hold, idle earns nothing, the comparison.
    for rate in ("0.125", "0.0125", "0.00125"):
        assert f">{rate}<" in render("credit.php.j2") and f">{rate}<" in render("about.php.j2")
    assert "6 hours after the task ends" in page and "Idle time" in page
    for other in ("Kessler@home", "about 740 per CPU-core hour", "Mnemosyne", "25,000 per task", "Einstein@Home"):
        assert other in page, other
    assert not re.search(r"\[(S|when|OWNER|LEGAL):? ", page), "no draft markers on a page that may be deployed"


# A made-up SMTP login for the offline tests: it must never reach project.inc or any output.
FAKE_LOGIN = {"smtp_user": "fake-smtp-user-for-tests", "smtp_password": "FakeSmtpPasswordForTestsOnly/NotReal+AtAll00"}


def test_mail_is_on_and_off_names_no_mailer():
    # Off (-e boinc_mail_enabled=false) means no make_php_mailer(), no EMAIL_USE_CMD, no ${MAILPASS} placeholder for
    # makeproject-step2 to fill, so BOINC falls back to PHP's mail() and sends nothing.
    inc = render("project.inc.j2", boinc_mail_enabled=False)
    assert "function make_php_mailer" not in inc and "EMAIL_USE_CMD" not in inc and "MAILPASS" not in inc
    assert "EMAIL_FROM" not in inc and "PHPMailer\\" not in inc


@pytest.mark.parametrize("on", [True, "true", "True"])   # -e boinc_mail_enabled=true arrives as a string
def test_mail_on_project_inc_sends_through_smtp_and_reads_the_login_outside_the_web_root(on):
    inc = render("project.inc.j2", boinc_mail_enabled=on, boinc_secrets=FAKE_LOGIN)
    assert inc.count("function make_php_mailer()") == 1
    assert '$mail->Host = "smtp.example.org";' in inc and "$mail->Port = 587;" in inc
    assert "$mail->SMTPSecure = PHPMailer\\PHPMailer\\PHPMailer::ENCRYPTION_STARTTLS;" in inc
    assert "$mail->SMTPAuth = true;" in inc and "$mail->isSMTP();" in inc
    # The one address the SMTP login may send from.
    assert 'define("EMAIL_FROM", "noreply@aisathome.org");' in inc and 'define("EMAIL_FROM_NAME", "AIs@home");' in inc
    assert "$mail->setFrom(EMAIL_FROM, EMAIL_FROM_NAME);" in inc
    assert '$mail->addReplyTo("contact@aisathome.org", "AIs@home");' in inc
    # The login: read when a mail goes out, from the secrets mount; never written into project.inc.
    assert 'file_get_contents("/run/secrets/smtp.json")' in inc
    assert FAKE_LOGIN["smtp_user"] not in inc and FAKE_LOGIN["smtp_password"] not in inc
    # Mail only to pseudonymous "Run on BOINC" addresses is dropped, not handed to the relay (it would bounce).
    assert "preg_match('/@nomail\\.aisathome\\.org$/i', $a[0])" in inc and "return parent::send();" in inc


def test_project_inc_never_turns_error_display_on():
    # BOINC's html/project.sample/project.inc calls display_errors() (ini_set at run time); ours does not.
    code = "\n".join(l for l in render("project.inc.j2").splitlines() if not l.lstrip().startswith("//"))
    assert "display_errors(" not in code and "ini_set" not in code


CSS = (FILES / "aihome.css").read_text()


TITLE_FACE = "Big Shoulders Display Title"


def css_rules(css=CSS):
    """[(selector, body)] of the top-level rules, comments dropped (no rule inside @media is wanted here)."""
    return [(sel.strip(), body) for sel, body in re.findall(r"([^{}]+)\{([^{}]*)\}", re.sub(r"/\*.*?\*/", "", css, flags=re.S))]


def test_titles_get_the_headline_font_and_nothing_else():
    rules = [body for sel, body in css_rules() if sel == ".aihome-title, .panel-title"]
    assert [" ".join(b.split()) for b in rules] == [f"font-family: '{TITLE_FACE}', var(--aihome-font);"], \
        "the family only, the text font (today's) behind it: no size, weight, colour or spacing"
    # The face is the banner's own file, already served from this host, and no new one.
    faces = [body for sel, body in css_rules() if sel == "@font-face"]
    (face,) = [f for f in faces if f"'{TITLE_FACE}'" in f]
    assert "url(fonts/big-shoulders-display-latin-wght-normal.woff2)" in face and "size-adjust: 121%;" in face
    assert "font-display: swap;" in face, "the text font shows until the file is there"
    urls = set(re.findall(r"url\(([^)]*)\)", CSS))
    assert urls == {"fonts/public-sans-latin-wght-normal.woff2", "fonts/big-shoulders-display-latin-wght-normal.woff2"}
    assert all((FILES / u).is_file() for u in urls)
    # What the titles had before stays: the size and margin of the page title, the headings' weight and text font.
    old = dict(reversed(css_rules()))   # the first rule of a name: the later one is the phones' (@media)
    assert " ".join(old[".aihome-title"].split()) == "font-size: 28px; margin: 0 0 18px;"
    assert " ".join(old[".panel-title"].split()) == "font-size: 19px; font-weight: 700;"
    assert "font-family: var(--aihome-font);" in old["h1, h2, h3, h4, .h1, .h2, .h3, .h4"]


def test_the_terms_box_scrolls_and_shows_keyboard_focus():
    rules = dict(css_rules())
    box = dict(d.strip().split(": ", 1) for d in rules[".aihome-terms"].split(";") if d.strip())
    assert box["max-height"] == "320px" and box["overflow-y"] == "scroll"
    assert set(box) == {"max-height", "overflow-y", "border", "border-radius", "padding"}
    assert "outline:" in rules[".aihome-terms:focus-visible"]
    assert [sel for sel, _ in css_rules() if "aihome-terms" in sel] == [".aihome-terms", ".aihome-terms:focus-visible"]


CONSENT = (FILES / "consent_types_aihome.php").read_text()


def test_consent_script_turns_enroll_on_and_keeps_statsexport_off():
    assert '$WANT = ["ENROLL" => 1, "STATSEXPORT" => 0];' in CONSENT
    assert "$cli_only = true;" in CONSENT and not re.search(r"^\s*die\(", CONSENT, re.M)
    # Stock rows only: looked up, never inserted; ENROLL only with the terms file there.
    assert "BoincConsentType::lookup(" in CONSENT and "insert" not in CONSENT.split("$WANT", 1)[1].lower()
    assert CONSENT.index("check_termsofuse()") < CONSENT.index("BoincConsentType::update(")
    assert 'echo $changes ? implode("\\n", $changes)."\\n" : "unchanged\\n";' in CONSENT


def test_info_page_shows_the_terms():
    inc = render("project.inc.j2")
    rules = inc.split("function project_rules_policies()", 1)[1].split("\n}", 1)[0]
    assert "will be published here" not in rules and "being written; they" not in rules
    assert "being written" not in rules and "covers this BOINC site" in rules
    # The STATSEXPORT consent type is off, so the exports list everyone; the page says so.
    assert "list <b>every</b> account" in rules and "CPID" in rules and "every computer" in rules
    assert "nomail.aisathome.org" in rules
    assert 'href="#terms-of-use"' in rules and 'id=\\"terms-of-use\\"' in rules
    assert "nl2br(htmlspecialchars(trim(file_get_contents(TERMSOFUSE_FILE))))" in rules
    assert "file_exists(TERMSOFUSE_FILE)" in rules


def test_project_inc_validated_email_to_post():
    inc = render("project.inc.j2", master_url=MASTER)
    assert "define('VALIDATE_EMAIL_TO_POST', true);" in inc
    assert "function aihome_check_validated_email($user)" in inc
    # bridge accounts (made inside the compose network for aisathome.org) count as validated
    body = inc[inc.index("function aihome_rpc_screen_name("):]
    body = body[:body.index("\n}\n")]
    assert 'update("email_validated=1")' in body and "aihome_from_compose_network()" in body


def test_project_inc_mail_limits():
    v = VALUES
    on = render("project.inc.j2", master_url=MASTER, boinc_mail_enabled=True)
    assert "function aihome_mail_refused($addr)" in on and "$why = aihome_mail_refused($a[0]);" in on
    body = on[on.index("function aihome_mail_refused"):]
    body = body[:body.index("\n}\n")]
    assert f"strtolower(trim($addr))), {v['boinc_mail_per_address_hour']})" in body
    assert f'PHP_SAPI !== "cli" && !aihome_rate_take("all-web", {v["boinc_mail_web_per_hour"]})' in body
    assert body.index("hash(") < body.index('"all-web"'), "per address first: a refused mail spends no web slot"
    assert "function aihome_mail_refused" not in render("project.inc.j2", master_url=MASTER, boinc_mail_enabled=False)


def test_nomail_domain_banned_outside_the_compose_network():
    inc = render("project.inc.j2", master_url=MASTER)
    assert re.search(r'if \(!aihome_from_compose_network\(\)\) \{\n    \$banned_email_domains = \["@nomail\.[a-z0-9.-]+"\];\n\}', inc)
    assert inc.index("function aihome_from_compose_network(") < inc.index("$banned_email_domains")


@pytest.mark.parametrize("bridge", [False, True])
def test_about_confirm_email_and_downloads(bridge):
    about = " ".join(render("about.php.j2", boinc_bridge_prod_enabled=bridge).split())
    assert "Before your first post or message, confirm your email address once" in about
    assert ("accounts made through aisathome.org are usually confirmed already; if the board asks, use the link"
            in about) is bridge
    assert "confirmed already)" not in about.replace("use the link)", "")
    assert ("the first task on a machine downloads the app (about 0.5 GB, about 1 GB more once unpacked) and the "
            "model: about 14.3 GB for the 24 GB tier, about 13.1 GB for the 16 GB tier") in about
    # The patched scheduler is installed (boinc_sched_install on): a later task needs only what the model leaves.
    assert ("For its first task, BOINC must be allowed 17.5 GB more disk than it uses already; each later task needs "
            "about 4.5 GB more, as the model is already there.") in about
    assert ("A 24 GB card can also get 16 GB tier tasks; the first of those downloads that tier's model and needs "
            "17.5 GB more again") in about
    assert "17.5 GB more than it uses for the first task, about 4.5 GB for later ones" in about
    assert "For every task" not in about
    # Switched off (the stock scheduler), or off as a string from -e, every task needs the full bound.
    for off in (False, "false"):
        stock = " ".join(render("about.php.j2", boinc_bridge_prod_enabled=bridge, boinc_sched_install=off).split())
        assert ("For every task, BOINC must be allowed 17.5 GB more disk than it uses already, also when the model is "
                "already there. In all, allow BOINC about 33 GB for this project") in stock
        assert "4.5 GB" not in stock and "17.5 GB more than it uses, for every task" in stock
    assert "14.25" not in about and "490 MB" not in about
    assert "<dt>Why does my first task look stuck?</dt>" in about
    assert "That first download takes 5 to 30 minutes" in about and "Later tasks start in about a minute." in about


def seo_pages(**over):
    """project.inc's aihome_seo_pages(): {script: (path, description)}."""
    body = render("project.inc.j2", **over).split("function aihome_seo_pages() {", 1)[1].split("\n}\n", 1)[0]
    pages = {}
    for script, path, desc in re.findall(r'"([\w.]+)" => \["([^"]*)", ((?:"[^"]*"\s*\.?\s*)+)\]', body):
        pages[script] = (path, "".join(re.findall(r'"([^"]*)"', desc)))
    return pages


def test_descriptions_are_short_and_true_to_the_about_page():
    pages = seo_pages(boinc_credit_page_approved=True)
    assert set(pages) == {"index.php", "about.php", "credit.php", "info.php", "server_status.php", "stats.php"}
    for script, (_, desc) in pages.items():
        assert 70 <= len(desc) <= 155, f"{script}: {len(desc)} characters"
    about = text(render("about.php.j2"))
    assert "Qwen3.8 27B" in about and "on your GPU" in about and "Lean" in about
    assert "Linux or Windows" in about and "16 GB" in about
    assert "Qwen3.8 27B" in pages["index.php"][1] and "Lean 4" in pages["index.php"][1]
    for script in ("index.php", "about.php"):
        assert "on your GPU" in pages[script][1] and "NVIDIA" not in pages[script][1], "AMD cards run it too"


def test_head_meta_suffixes_titles_and_tags_only_the_described_pages():
    inc = render("project.inc.j2")
    fn = inc.split("function aihome_head_meta($t) {", 1)[1].split("\n}\n", 1)[0]
    assert '$t .= " | AIs@home BOINC";' in fn and 'strpos($t, "AIs@home BOINC") === false' in fn
    assert 'strpos($script, $base) === 0' in fn, "only the project's own pages, not the ops pages' index.php"
    for tag in ['name=\\"description\\"', 'rel=\\"canonical\\"', 'property=\\"og:title\\"', 'property=\\"og:url\\"',
                'property=\\"og:image\\"', 'name=\\"twitter:card\\"']:
        assert tag in fn, tag
    assert '"https://aisathome.org/og.png"' in fn
    assert "htmlspecialchars($s, ENT_QUOTES" in fn


def test_titles_and_one_h1():
    inc = render("project.inc.j2")
    banner = inc.split("function project_banner(", 1)[1].split("\n}\n", 1)[0]
    assert '<h1 class=\\"aihome-title\\">$title</h1>' in banner and "<h2" not in banner
    index = render("index.php.j2")
    assert ('page_head(null, null, true, "", null,\n    "AIs@home BOINC project: open-weight LLM on volunteer GPUs '
            'for Lean 4 proofs");') in index
    right = index.split("function right() {", 1)[1].split("\n}\n", 1)[0]
    assert "aihome_panel_h2(tra('News')," in right and "panel(" not in right.replace("aihome_panel_h2(", "")
    assert '<h2 class="panel-title">' in index.split("function aihome_panel_h2(", 1)[1].split("\n}\n", 1)[0]
    assert 'page_head("About the AIs@home BOINC project");' in render("about.php.j2")
    front = render("project_description.php.j2")
    assert '<a href="https://aisathome.org">aisathome.org</a>: the project\'s main site' in front


_sci = importlib.util.spec_from_file_location("boinc_science", FILES / "science.py")


science = importlib.util.module_from_spec(_sci)


_sci.loader.exec_module(science)


def gateway(**over):
    """A small gateway: t6 finished (two open leaves, a calibration leaf, a reuse), t7 running (one leaf started of two),
    probes and a trial being prepared, and results on two pages."""
    item = lambda i, role="open": {"id": f"p2m-{i}", "role": role, "labels": {"alias": f"N{i}"}}
    camp = lambda i, status, items, kind="trial": {"id": i, "status": status, "items": items, "labels": {"kind": kind},
                                                   "started_at": None if status == "preparing" else "2026-12-01T00:00:00Z"}
    res = lambda i, leaf, at, state="accepted", kind="proof": {
        "id": i, "campaign": "t6", "item": f"p2m-{leaf}", "state": state, "labels": {"kind": kind}, "submitted_at": at, "verdict_at": at}
    task = lambda i, leaf, started, at="2026-12-01T01:00:00Z", trial="t7": {
        "id": i, "labels": {"trial": trial, "leaf": f"p2m-{leaf}"}, "created_at": at, "started_at": started}
    d = {
        "/v1/projects/prove2me/campaigns?limit=200": {"campaigns": [
            camp("t8", "preparing", [item("g")]), camp("t7", "running", [item("d"), item("e")]),
            camp("t6p", "finished", [item("x")], "probes"),
            camp("t6", "finished", [item("a"), item("b"), item("c", "calibration"), item("r")])], "next": None},
        "/v1/projects/prove2me/results?limit=500": {"results": [
            res("1", "a", "2026-11-12T06:00:00Z"), res("2", "r", "2026-11-13T06:00:00Z", kind="reuse")], "next": "p 2"},
        "/v1/projects/prove2me/results?limit=500&after=p%202": {"results": [
            res("3", "b", "2026-12-02T06:00:00Z"), res("4", "b", "2026-12-02T07:00:00Z", state="rejected")], "next": None},
        "/v1/tasks?project=prove2me&limit=500": {"tasks": [
            task("k1", "d", "2026-12-01T02:00:00Z"), task("k2", "e", None),
            task("k3", "a", "2026-11-12T00:00:00Z", at="2026-11-12T00:00:00Z", trial="t6")], "next": "older"},
    }
    return {**d, **over}


def test_science_counts_as_the_site_does():
    proofs, tried = science.records(gateway().__getitem__)  # an older page of tasks would be a KeyError
    assert [p.day for p in proofs] == [12, 2], "accepted, without the reuse and the rejected one"
    assert tried == len(science.FROZEN_OPEN) + 3, "a, b and the started d: not e, the calibration, reused or prepared leaf"
    with pytest.raises(ValueError):
        science.records(gateway(**{"/v1/projects/prove2me/results?limit=500": {"results": [], "next": None}}).__getitem__)


def test_science_panel_and_chart():
    now = science.datetime(2026, 12, 20, tzinfo=science.timezone.utc)
    proofs, tried = science.records(gateway().__getitem__)
    page = science.render(proofs, tried, "Qwen <3>", "https://aisathome.org", now)
    ET.fromstring(f"<div>{page.replace('&middot;', '')}</div>")
    assert "2 Lean proofs by Qwen &lt;3&gt; accepted by prove2me so far, from 20 open leaves tried." in text(page)
    for path in ("/science/prove2me/theorems/", "/science/prove2me/"):
        assert f'href="https://aisathome.org{path}"' in page
    assert "Tau Ceti" not in page
    assert 'aria-label="Proofs accepted by prove2me, counted up: from 0 on 7 Nov to 2 on 20 Dec"' in page
    # Without aihome.css (a browser's old copy) the chart is still a chart, not black boxes.
    svg = ET.fromstring(page[page.index("<svg"):page.index("</svg>") + 6])
    assert svg.get("fill") == "currentColor" and svg.find("g").get("fill") == "transparent"
    assert svg.find("polygon").get("fill") == svg.find("polyline").get("fill") == "none" and svg.find("polyline").get("stroke")
    assert page.count("<rect") == 44 and "2 Dec: 2 in all, 1 that day" in page
    assert [science.nice(n) for n in (1, 9, 10, 240, 301, 1000)] == [1, 10, 10, 300, 400, 1000]


def test_the_stylesheets_address_follows_its_content():
    assert "define('STYLESHEET', 'aihome.css?v=0123456789ab');" in render("project.inc.j2")


def test_science_failure_keeps_the_last_copy(tmp_path, monkeypatch, capsys):
    (tmp_path / "science.html").write_text("last good")
    argv = ["science.py", "--api", "https://api.invalid", "--site", "https://aisathome.org", "--model", "M", "--out", str(tmp_path)]
    monkeypatch.setattr(sys, "argv", argv)
    monkeypatch.setattr(science, "fetch", lambda url: {"campaigns": "not a list"})
    assert science.main() == 1 and (tmp_path / "science.html").read_text() == "last good"
    monkeypatch.setattr(science, "fetch", lambda url: gateway()[url.removeprefix("https://api.invalid")])
    assert science.main() == 0 and 'class="aihome-count"' in (tmp_path / "science.html").read_text()
    assert [p.name for p in tmp_path.iterdir()] == ["science.html"], "no temporary file left"


def test_front_page_has_the_science_panel_and_links_aisathome():
    index = render("index.php.j2")
    left = index.split("function left(){", 1)[1].split("\n}\n", 1)[0]
    assert "aihome_science_panel();" in left
    panel = index.split("function aihome_science_panel() {", 1)[1].split("\n}\n", 1)[0]
    assert "news/science.html" in panel and 'href="https://aisathome.org/">Go to aisathome.org</a>' in panel
    more = render("project.inc.j2").split("function project_help_more() {", 1)[1].split("\n}\n", 1)[0]
    assert '<a href="https://aisathome.org/">aisathome.org</a>' in more
