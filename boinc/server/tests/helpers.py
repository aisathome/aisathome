# SPDX-License-Identifier: Apache-2.0
"""Shared paths and the template renderer for the BOINC server files' tests (boinc/server/tests).

Templates are rendered as Ansible's template module renders them (Jinja2, trim_blocks, undefined variables are
errors), with VALUES: an example of every variable the templates read. A deployment supplies its own values; these
are the project's public ones where a test checks the text (the domain, the contact address), and made-up ones
otherwise (the SMTP host, the compose subnet, the invitation code)."""

import pathlib
import re

import jinja2

REPO = pathlib.Path(__file__).resolve().parents[3]
SERVER = REPO / "boinc" / "server"
FILES = SERVER / "files"
TEMPLATES = SERVER / "templates"
MASTER = "https://boinc.aisathome.org/aisathome/"

VALUES = {
    "boinc_bridge_prod_enabled": False,
    "boinc_compose_subnet": "192.0.2.0/24",
    "boinc_contact_email": "contact@aisathome.org",
    "boinc_credit_page_approved": False,
    "boinc_css_version": "0123456789ab",
    "boinc_forums_enabled": True,
    "boinc_invite_regex": "/^0123456789abcdef0123$/",
    "boinc_invite_required": False,
    "boinc_mail_drop_domain": "nomail.aisathome.org",
    "boinc_mail_enabled": True,
    "boinc_mail_from": "noreply@aisathome.org",
    "boinc_mail_from_name": "AIs@home",
    "boinc_mail_per_address_hour": 3,
    "boinc_mail_web_per_hour": 100,
    "boinc_news_feed": "https://aisathome.org/devlog/rss.xml",
    "boinc_pilot_chat_optin": True,
    "boinc_project": "aisathome",
    "boinc_sched_install": True,
    "boinc_server_release": "1.6.3",
    "boinc_site_links": [{"label": "aisathome.org", "path": "/"}, {"label": "Science", "path": "/science/"},
                         {"label": "Network", "path": "/network/"}, {"label": "Docs", "path": "/docs/"},
                         {"label": "AIs@home account", "path": "/account"}],
    "boinc_smtp_credentials": "/run/secrets/smtp.json",
    "boinc_smtp_host": "smtp.example.org",
    "boinc_smtp_port": 587,
    "master_url": MASTER,
    "site_url": "https://aisathome.org",
}


def render(name, **over):
    env = jinja2.Environment(undefined=jinja2.StrictUndefined, trim_blocks=True, keep_trailing_newline=True)
    env.filters["regex_replace"] = lambda v, pat, rep="": re.sub(pat, rep, v)
    env.filters["regex_escape"] = re.escape
    # Ansible's bool: an extra var (-e x=true) is a string.
    env.filters["bool"] = lambda v: v if isinstance(v, bool) else str(v).strip().lower() in ("yes", "on", "1", "true")
    return env.from_string((TEMPLATES / name).read_text()).render(**{**VALUES, **over})
