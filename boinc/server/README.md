# The BOINC project's server files

What the AIs@home BOINC project adds to BOINC's stock server (release 1.6.3, the
[boinc-server-docker](https://github.com/marius311/boinc-server-docker) layout): web pages and
PHP hooks, the plan classes, a patched scheduler function, and small helpers that run on the host.
The pilot app itself (the bridge, the validator, the wrapper, the work-unit templates) is in the
folders beside this one ([boinc/README.md](../README.md)).

A deployment copies `files/` to the host as they are and renders `templates/` with its own values
(Jinja2, as Ansible's template module does). The deployment itself (hosts, containers, the reverse
proxy, secrets, timers) is not here.

## Layout

| File | Installed as | What it does |
|---|---|---|
| `templates/project.inc.j2` | `html/project/project.inc` | The project's PHP settings: name, mail, sign-up and consent, the navbar, banner and footer, titles and link previews, the rules page. Holds the invitation code while sign-up needs one, so it is not world-readable. |
| `templates/project.xml.j2` | `project.xml` (read by `bin/xadd`) | Platforms and apps. |
| `files/plan_class_spec.xml` | `plan_class_spec.xml` | The plan classes: which GPUs, drivers and CPUs get which app version. |
| `templates/about.php.j2`, `index.php.j2`, `project_description.php.j2`, `rss_main.php.j2`, `sitemap.xml.j2` | `html/user/` (`project_description.php` in `html/project/`) | The pages: about and requirements, the front page, the news feed, the sitemap. |
| `templates/credit.php.j2` | `html/user/credit.php` | The credit page, installed only once its text is approved (`boinc_credit_page_approved`). |
| `templates/gui_urls.xml.j2` | `gui_urls.xml` | The client's project links and notices feeds. |
| `files/gpu_notice_aihome.inc`, `files/host_notices_aihome.php` | `html/project/`, `html/user/` | Why a host gets no tasks: on the computer's page and as a per-host notices feed. |
| `files/aihome.css`, `files/fonts/`, `files/jquery-3.7.1.slim.min.js` | `html/user/` | The style, its fonts, and jQuery served from the project instead of a CDN. |
| `files/create_forums_aihome.php`, `forum_moderator_aihome.php`, `consent_types_aihome.php`, `email_validated_aihome.php`, `spam_report_aihome.php` | `html/ops/` | Run by the deploy (or a timer) as the project's user: the message boards, the moderator's flags, the consent types, a one-time address validation, the weekly list-only spam report. |
| `files/boinc_config.py` | on the host | Sets the project's `config.xml` values, idempotently. |
| `files/news.py`, `files/science.py` | on the host, on a timer | The front page's news (aisathome.org's dev log) and science panel (the gateway's public prove2me records). |
| `files/scheduler/` | built on the host | The scheduler patch (below). |

## Template variables

The templates read these, all supplied by the deployment: `site_url`, `master_url`,
`boinc_project`, `boinc_server_release`, `boinc_contact_email`, `boinc_css_version` (a hash of
`aihome.css`, so a changed style gets a new address), `boinc_site_links`, `boinc_forums_enabled`,
`boinc_invite_required` and `boinc_invite_regex`, `boinc_bridge_prod_enabled`,
`boinc_pilot_chat_optin`, `boinc_credit_page_approved`, `boinc_sched_install`, the mail settings
(`boinc_mail_enabled`, `boinc_mail_from`, `boinc_mail_from_name`, `boinc_mail_drop_domain`,
`boinc_mail_per_address_hour`, `boinc_mail_web_per_hour`, `boinc_smtp_host`, `boinc_smtp_port`,
`boinc_smtp_credentials`: a path, never the login itself), `boinc_news_feed` and
`boinc_compose_subnet`. `tests/helpers.py` has an example of each.

## The scheduler patch

BOINC's stock `check_disk()` (in `sched/sched_check.cpp`) refuses a job when its disk bound is
more than the space the host may still use, and a pilot's model, a sticky file kept after the
first task, counts as used: a host got one pilot, ever. `check_disk_aihome.cpp` is the same
function, except that the job's sticky input files the host reports as present do not count
against the space it needs.

The deploy reads `check_disk_stock.cpp`, the stock function's exact text (so not one byte of it
may change, not even a header), finds it once in the release's `sched/sched_check.cpp`, replaces
it with `check_disk_aihome.cpp`, and builds BOINC's `cgi` with `Makefile` against the release's
build tree. `make check-sources` fails when a new BOINC release changed the scheduler's source
list. After a BOINC upgrade, read the new stock function first: if it changed, the patch no
longer applies and both files need a look.

## Tests

```sh
cd boinc/server
uv run --with-requirements tests/requirements.txt pytest tests
```

Offline. The PHP runs with `php` from the `PATH`, else in a container (the project's PHP image, or
`$BOINC_SERVER_PHP_IMAGE`). The scheduler tests that compile against BOINC need a git checkout of
BOINC with the pinned commit in `$BOINC_SRC`, and are skipped without it. CI runs all of them (the
`boinc-server` job).

## Licences

Most files are Apache-2.0, like the rest of the repository. Files that are modified copies of
BOINC's own are under BOINC's licence, LGPL-3.0-or-later, and say so in their header:
`files/create_forums_aihome.php`, `files/scheduler/check_disk_aihome.cpp`,
`templates/project.inc.j2`, `templates/index.php.j2` and `templates/gui_urls.xml.j2`.
`files/scheduler/check_disk_stock.cpp` is an unmodified excerpt of BOINC's
`sched/sched_check.cpp` (Copyright University of California, LGPL-3.0-or-later) and carries no
header, because the patch matches its text exactly. The licence texts are
[LICENSE-LGPL-3.0.txt](LICENSE-LGPL-3.0.txt) and [LICENSE-GPL-3.0.txt](LICENSE-GPL-3.0.txt).
jQuery is MIT (`files/jquery-3.7.1.LICENSE.txt`); the two fonts are under the SIL Open Font
License 1.1 (the `.OFL.txt` files beside them).
