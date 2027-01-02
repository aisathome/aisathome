# SPDX-License-Identifier: Apache-2.0
"""Offline checks of the no-tasks notice (files/gpu_notice_aihome.inc and files/host_notices_aihome.php): why a
BOINC host gets no AIs@home tasks (its system, its GPU's memory or generation, its processor's features, its free
disk), in the client's Notices tab (a per-host feed in gui_urls.xml) and on the computer's page.

The PHP runs against stand-ins for BOINC's html/inc (util.inc, boinc_db.inc, notify.inc: the few functions the two
files call, notify_rss_auth() as BOINC 1.6.3 has it), files/plan_class_spec.xml, and a made-up work-unit template and
config.xml: with `php` on the PATH, else in a container ($BOINC_SERVER_PHP_IMAGE, by default the base image of the
project's Apache image, PHP 8.5); skipped without either. The hosts are made up."""

import json
import os
import re
import shutil
import subprocess
import time
import xml.etree.ElementTree as ET
from email.utils import parsedate_to_datetime

import pytest

from helpers import FILES, MASTER, REPO, TEMPLATES, render

# The base image of the project's Apache image (php:apache-bookworm, pinned by digest).
PHP_IMAGE = ("docker.io/library/php:8.5.14-apache-bookworm"
             "@sha256:064db5d626d35853eb910647cc0dfd9baa94ea19420afab8664d7951711ab877")


UTIL_INC = r"""<?php
// Stand-in for BOINC's html/inc/util.inc (and util_basic.inc): what the two files call.
define("PROJECT", "AIs@home");
function project_dir() { return dirname(__FILE__)."/../.."; }
function secure_url_base() { return "%MASTER%"; }
function tra($s) { return $s; }
// The signed-in viewer: VIEWER's user id, or nobody.
function get_logged_in_user($must_be_logged_in=true) {
    if (!getenv("VIEWER")) return null;
    $u = new stdClass; $u->id = (int)getenv("VIEWER"); return $u;
}
function row2($x, $y) { echo "ROW[$x|$y]\n"; }
function xml_error($num=-1, $msg=null) {
    echo "<error>\n    <error_num>$num</error_num>\n    <error_msg>$msg</error_msg>\n</error>\n";
    exit();
}
if (getenv("QUERY_STRING") !== false) parse_str(getenv("QUERY_STRING"), $_GET);
"""


BOINC_DB_INC = r"""<?php
// Stand-in for BOINC's html/inc/boinc_db.inc: hosts and users from the test's fixture.json. With DB_DOWN set, the
// lookups fail as BoincDb::get() does when it cannot connect: an XML error in XML mode, else an HTML page.
function aihome_fixture($kind, $id) {
    global $generating_xml;
    if (getenv("DB_DOWN")) {
        if ($generating_xml) xml_error(-138, "Can't connect to database");
        echo "<html><body>Can't connect to database</body></html>"; exit();
    }
    $f = json_decode(file_get_contents(project_dir()."/fixture.json"));
    return isset($f->$kind->$id) ? $f->$kind->$id : null;
}
class BoincHost {
    static function lookup_id($id) { $h = aihome_fixture("hosts", $id); if ($h) $h->id = $id; return $h; }
}
class BoincUser {
    static function lookup_id($id) { $u = aihome_fixture("users", $id); if ($u) $u->id = $id; return $u; }
}
// The project's app versions: fixture.json's "app_versions" (rows with plan_class, beta, deprecated), else the
// project's as the test's APP_VERSIONS has them. NO_APP_VERSIONS leaves the class out (the helper without BOINC's
// database).
if (!getenv("NO_APP_VERSIONS")) {
    class BoincAppVersion {
        static function enum($clause) {
            if (getenv("DB_DOWN")) aihome_fixture("app_versions", 0);
            if (getenv("APP_VERSIONS_FAIL")) return null;   // BoincDb::enum() after a failed query
            $f = json_decode(file_get_contents(project_dir()."/fixture.json"), true);
            $rows = array_key_exists("app_versions", $f) ? $f["app_versions"] : json_decode('%APP_VERSIONS%', true);
            if ($clause !== "deprecated=0") { echo "unexpected app_version clause: $clause\n"; exit(1); }
            $out = [];
            foreach ($rows as $r) { if (!$r["deprecated"]) $out[] = (object)$r; }
            return $out;
        }
    }
}
// The host's results: fixture.json's "results" (hostid => count); each clause is kept for the test to read.
class BoincResult {
    static function count($clause) {
        global $aihome_queries;
        $aihome_queries[] = $clause;
        if (!preg_match('/^hostid=(\d+)$/', $clause, $m)) return 0;
        $n = aihome_fixture("results", $m[1]);
        return $n === null ? 0 : (int)$n;
    }
}
"""


NOTIFY_INC = r"""<?php
// BOINC 1.6.3's html/inc/notify.inc notify_rss_auth(), as the scheduler's get_rss_auth() computes it.
function notify_rss_auth($user) {
    return md5($user->authenticator.$user->passwd_hash."notify_rss");
}
"""


DECIDE_PHP = r"""<?php
// Each case's notice from the real helper: {"name": host} in cases.json, {"name": notice or null} out, and the
// result queries it made under "_queries". SPEC, TEMPLATE and CONFIG point it at other files.
require_once("../inc/util.inc");
require_once("../inc/boinc_db.inc");
require_once("../project/gpu_notice_aihome.inc");
$spec = getenv("SPEC") ?: null;
$disk = getenv("TEMPLATE") || getenv("CONFIG") ? aihome_disk_need(getenv("TEMPLATE") ?: null, getenv("CONFIG") ?: null) : null;
$out = [];
$aihome_queries = [];
foreach (json_decode(file_get_contents("../../cases.json")) as $name => $host) {
    $out[$name] = aihome_gpu_notice($host, $spec === null ? null : aihome_gpu_classes($spec),
                                    getenv("TEMPLATE") || getenv("CONFIG") ? ($disk ?: false) : null);
}
$out["_queries"] = $aihome_queries;
echo json_encode($out);
"""


# A work-unit template as boinc/templates/pilot_in.xml has it (installed as templates/pilot_in), cut
# to what the helper reads, and config.xml without default_disk_min_free_gb (the scheduler's 1 GB).
PILOT_IN = """<input_template>
    <file_info><number>0</number><sticky/><no_delete/></file_info>
    <workunit>
        <!-- a comment, as the real one has -->
        <rsc_memory_bound>6442450944</rsc_memory_bound>
        <rsc_disk_bound>17.5e9</rsc_disk_bound>
        <delay_bound>172800</delay_bound>
    </workunit>
</input_template>
"""


CONFIG_XML = "<boinc>\n<config>\n<long_name>AIs@home</long_name>\n</config>\n<daemons/>\n</boinc>\n"


def av(plan_class, beta=0, deprecated=0):
    return {"plan_class": plan_class, "beta": str(beta), "deprecated": str(deprecated)}


# The project's app versions as the stand-in gives them by default: every plan class released except the 12 GB ones
# (the Muse family's pilot_muse_small, beta only), and a deprecated beta row beside a released one.
APP_VERSIONS = ([av(c) for c in ("cuda_big", "cuda_big_bw", "cuda_std", "cuda_std_bw", "cuda_big_old", "cuda_std_old",
                                 "amd_big", "amd_std")]
                + [av(c, beta=1) for c in ("cuda_small", "cuda_small_bw", "cuda_small_old", "amd_small")]
                + [av("cuda_std", beta=1, deprecated=1)])


def php_tree(tmp_path, hosts=None, users=None):
    """A project tree: the stand-ins, the two real files, the plan classes and a fixture."""
    for rel, text in {"html/inc/util.inc": UTIL_INC.replace("%MASTER%", MASTER), "html/inc/boinc_db.inc": BOINC_DB_INC.replace("%APP_VERSIONS%", json.dumps(APP_VERSIONS)),
                      "html/inc/notify.inc": NOTIFY_INC, "html/user/decide.php": DECIDE_PHP,
                      "fixture.json": json.dumps({"hosts": hosts or {}, "users": users or {}})}.items():
        (tmp_path / rel).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / rel).write_text(text)
    (tmp_path / "html/project").mkdir(exist_ok=True)
    shutil.copy(FILES / "gpu_notice_aihome.inc", tmp_path / "html/project/gpu_notice_aihome.inc")
    shutil.copy(FILES / "host_notices_aihome.php", tmp_path / "html/user/host_notices_aihome.php")
    shutil.copy(FILES / "plan_class_spec.xml", tmp_path / "plan_class_spec.xml")
    (tmp_path / "templates").mkdir(exist_ok=True)
    (tmp_path / "templates/pilot_in").write_text(PILOT_IN)
    (tmp_path / "config.xml").write_text(CONFIG_XML)
    return tmp_path


def php(tree, script, env=None, cwd="html/user"):
    """Runs script with PHP in tree/cwd; returns stdout. PHP's errors go to stderr and fail the test."""
    env = env or {}
    if shutil.which("php"):
        r = subprocess.run(["php", "-d", "display_errors=stderr", "-d", "error_reporting=-1", script], cwd=tree / cwd,
                           env={"PATH": os.environ["PATH"], **env}, capture_output=True, text=True, timeout=60)
    elif shutil.which("docker"):
        image = os.environ.get("BOINC_SERVER_PHP_IMAGE") or PHP_IMAGE
        r = subprocess.run(["docker", "run", "--rm", "--network", "none", "-u", f"{os.getuid()}:{os.getgid()}",
                            "-v", f"{tree}:/t:ro", "-w", f"/t/{cwd}", *[a for k, v in env.items() for a in ("-e", f"{k}={v}")],
                            image, "php", "-d", "display_errors=stderr", "-d", "error_reporting=-1", script],
                           capture_output=True, text=True, timeout=300)
    else:
        pytest.skip("needs php or docker")
    assert r.returncode == 0 and not r.stderr.strip(), r.stderr
    return r.stdout


def gpu(typ, model, ram_mb, count=1):
    return {"type": typ, "model": model, "count": count, "ram_mb": ram_mb, "driver_version": "57260", "opencl_version": 300}


def misc(*gpus):
    m = {"client_version": "8.2.4"}
    if gpus:
        m["gpus"] = list(gpus)
    return json.dumps(m)


# Made-up hosts: host.misc as server 1.6.3 writes it (sched/sched_host.cpp), or only serialnum (an older record).
HOSTS = {
    "nvidia_8gb": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3060 Ti", 8191)), "serialnum": ""},
    "nvidia_12gb_serialnum": {"misc": "", "serialnum": "[BOINC|8.0.4][CUDA|NVIDIA GeForce RTX 3060|1|12287MB|56506|300]"},
    "nvidia_12gb": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3060", 12287)), "serialnum": ""},
    "nvidia_16gb": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 4060 Ti", 16303)), "serialnum": ""},
    "nvidia_24gb": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3090", 24575)), "serialnum": ""},
    "amd_16gb": {"misc": misc(gpu("amd", "AMD Radeon RX 6800", 16368)), "serialnum": ""},
    "amd_16gb_serialnum": {"misc": "", "serialnum": "[BOINC|8.0.4][CAL|AMD Radeon RX 6800|1|16368MB|1.4.1848|200]"},
    "amd_8gb": {"misc": misc(gpu("amd", "AMD Radeon RX 6600", 8176)), "serialnum": ""},
    "intel_integrated": {"misc": misc(gpu("intel", "Intel(R) UHD Graphics 630", 6383)), "serialnum": ""},
    "amd_integrated": {"misc": misc(gpu("amd", "AMD Radeon(TM) 780M Graphics", 37800)), "serialnum": ""},
    "no_gpu": {"misc": misc(), "serialnum": "[BOINC|8.2.4]"},
    "android_no_os_name": {"misc": json.dumps({"client_version": "7.18.1"}), "serialnum": "[BOINC|7.18.1]"},
    "nothing_reported": {"misc": "", "serialnum": ""},
    "nvidia_8gb_and_amd_integrated": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3070", 8192),
                                                   gpu("amd", "AMD Radeon(TM) Graphics", 37800)), "serialnum": ""},
    "nvidia_8gb_and_amd_12gb": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3070", 8192),
                                             gpu("amd", "AMD Radeon RX 6700 XT", 12272)), "serialnum": ""},
    "nvidia_count_0": {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3090", 24575, count=0)), "serialnum": ""},
    # misc is current (server 1.6.3 writes it on every request); serialnum is what an older server left there.
    "card_removed_stale_serialnum": {"misc": misc(), "serialnum": "[BOINC|8.0.4][CUDA|NVIDIA GeForce RTX 3090|1|24575MB|56506|300]"},
}


LEAD = "AIs@home needs a GPU with at least 16 GB of memory (NVIDIA, or AMD through Vulkan)."


TOO_SMALL_12 = (LEAD + " This computer reports NVIDIA GeForce RTX 3060 with 12 GB, so it gets no AIs@home tasks."
                " Your other BOINC projects are not affected.")


NO_GPU = LEAD + " This computer reports no such GPU, so it gets no AIs@home tasks. Your other BOINC projects are not affected."


@pytest.fixture(scope="module")
def decided(tmp_path_factory):
    tree = php_tree(tmp_path_factory.mktemp("decide"))
    (tree / "cases.json").write_text(json.dumps(HOSTS))
    return json.loads(php(tree, "decide.php"))


@pytest.mark.parametrize("name, kind, card", [
    ("nvidia_8gb", "too_small", "NVIDIA GeForce RTX 3060 Ti with 8 GB"),
    ("nvidia_12gb", "too_small", "NVIDIA GeForce RTX 3060 with 12 GB"),
    ("nvidia_12gb_serialnum", "too_small", "NVIDIA GeForce RTX 3060 with 12 GB"),
    ("nvidia_16gb", None, None),             # 16,303 MiB: over cuda_std's 15500
    ("nvidia_24gb", None, None),
    ("amd_16gb", None, None),
    ("amd_16gb_serialnum", None, None),
    ("amd_8gb", "too_small", "AMD Radeon RX 6600 with 8 GB"),
    ("intel_integrated", "no_gpu", None),
    ("amd_integrated", "no_gpu", None),      # integrated graphics report the machine's RAM: not a 37 GB card
    ("no_gpu", "no_gpu", None),
    ("android_no_os_name", "no_gpu", None),
    ("nothing_reported", "no_gpu", None),
    ("nvidia_8gb_and_amd_integrated", "too_small", "NVIDIA GeForce RTX 3070 with 8 GB"),
    ("nvidia_8gb_and_amd_12gb", "too_small", "AMD Radeon RX 6700 XT with 12 GB"),   # the card with the most memory
    ("nvidia_count_0", "no_gpu", None),
    ("card_removed_stale_serialnum", "no_gpu", None),
])
def test_the_helper_decides_from_the_plan_classes(decided, name, kind, card):
    n = decided[name]
    if kind is None:
        assert n is None, "enough memory for a plan class: nothing to say"
        return
    assert n["kind"] == kind
    if card:
        assert n["text"] == f"{LEAD} This computer reports {card}, so it gets no AIs@home tasks. Your other BOINC projects are not affected."
        assert n["title"] == "No AIs@home tasks for " + re.sub(r" with (\d+ GB)$", r" (\1)", card)
    else:
        assert n["text"] == NO_GPU and n["title"] == "No AIs@home tasks for this computer"


def test_the_volunteer_texts(decided):
    assert decided["nvidia_12gb"]["text"] == TOO_SMALL_12
    assert decided["no_gpu"]["text"] == NO_GPU


def test_the_numbers_come_from_the_plan_classes(tmp_path):
    tree = php_tree(tmp_path)
    (tree / "cases.json").write_text(json.dumps({k: HOSTS[k] for k in ("nvidia_12gb", "nvidia_8gb", "amd_8gb")}))
    spec = (FILES / "plan_class_spec.xml").read_text()
    # A 12 GB tier for NVIDIA only (11000 MiB): the 12 GB card passes, the lead says 11 GB, AMD keeps its 15500.
    (tree / "lower.xml").write_text(spec.replace("<min_gpu_ram_mb>15500</min_gpu_ram_mb>\n        <gpu_ram_used_mb>15500"
                                                 "</gpu_ram_used_mb>\n        <ngpus>1</ngpus>\n        <cpu_frac>0.1</cpu_frac>\n"
                                                 "    </plan_class>\n    <plan_class>\n        <name>cuda_std_bw</name>",
                                                 "<min_gpu_ram_mb>11000</min_gpu_ram_mb>\n        <gpu_ram_used_mb>15500"
                                                 "</gpu_ram_used_mb>\n        <ngpus>1</ngpus>\n        <cpu_frac>0.1</cpu_frac>\n"
                                                 "    </plan_class>\n    <plan_class>\n        <name>cuda_std_bw</name>", 1))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../lower.xml"}))
    assert got["nvidia_12gb"] is None
    assert got["nvidia_8gb"]["text"].startswith("AIs@home needs a GPU with at least 11 GB of memory (NVIDIA, or AMD through Vulkan).")
    assert got["amd_8gb"]["text"].startswith(LEAD), "an AMD card is told AMD's minimum, not NVIDIA's lower one"
    # NVIDIA classes only: the lead names NVIDIA alone, and an AMD card is no supported GPU.
    (tree / "nvidia.xml").write_text(re.sub(r"<plan_class>\s*<name>amd_\w+</name>.*?</plan_class>", "", spec, flags=re.S))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../nvidia.xml"}))
    assert got["nvidia_8gb"]["text"].startswith("AIs@home needs a GPU with at least 16 GB of memory (NVIDIA).")
    assert got["amd_8gb"]["kind"] == "no_gpu"
    # Plan classes that cannot be read: nothing is said rather than something wrong.
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../missing.xml"}))
    assert got == {"nvidia_12gb": None, "nvidia_8gb": None, "amd_8gb": None, "_queries": []}


def test_plan_classes_have_the_types_the_helper_reads():
    root = ET.parse(FILES / "plan_class_spec.xml").getroot()
    mins = {c.findtext("gpu_type").strip(): set() for c in root.iter("plan_class")}
    for c in root.iter("plan_class"):
        mins[c.findtext("gpu_type").strip()].add(int(c.findtext("min_gpu_ram_mb")))
    # The lead's 16 GB is ceil(15500 / 1024) while the 11500 classes have beta app versions only (APP_VERSIONS).
    assert mins == {"nvidia": {11500, 15500, 23000}, "amd": {11500, 15500, 23000}}


# ------------------------------------------------------------------ plan classes without an app version the host may get
BETA_PREFS = "<project_preferences>\n<allow_beta_work>1</allow_beta_work>\n</project_preferences>\n"
OWNERS = {"1": {"project_prefs": ""}, "2": {"project_prefs": BETA_PREFS},
          "3": {"project_prefs": "<project_preferences><allow_beta_work>0</allow_beta_work></project_preferences>"},
          "4": {"project_prefs": "<project_preferences><allow_beta_work/></project_preferences>"},
          # Test applications at work only: BOINC reads the host's venue's section, else what is outside all sections.
          "5": {"project_prefs": "<project_preferences>\n<allow_beta_work>0</allow_beta_work>\n<venue name=\"work\">\n"
                                 "<allow_beta_work>1</allow_beta_work>\n</venue>\n</project_preferences>\n"}}


def decide_with(tmp_path, cases, app_versions=None, env=None):
    tree = php_tree(tmp_path, users=OWNERS)
    if app_versions is not None:
        f = json.loads((tree / "fixture.json").read_text())
        (tree / "fixture.json").write_text(json.dumps({**f, "app_versions": app_versions}))
    (tree / "cases.json").write_text(json.dumps(cases))
    return json.loads(php(tree, "decide.php", env))


def test_12_gb_classes_with_beta_versions_only_count_for_owners_who_run_test_applications(tmp_path):
    """The 12 GB classes (cuda_small, amd_small) have beta app versions only: a 12 GB card whose owner does not run
    test applications gets nothing from them and keeps today's notice; one whose owner does gets none."""
    nv12, amd12, nv8 = HOSTS["nvidia_12gb"], {"misc": misc(gpu("amd", "AMD Radeon RX 6700 XT", 12272)), "serialnum": ""}, HOSTS["nvidia_8gb"]
    cases = {"no_owner": nv12, "no_prefs": {**nv12, "userid": 1}, "beta": {**nv12, "userid": 2},
             "beta_0": {**nv12, "userid": 3}, "beta_empty_tag": {**nv12, "userid": 4}, "amd_beta": {**amd12, "userid": 2},
             "amd_no_beta": {**amd12, "userid": 1}, "venue_work": {**nv12, "userid": 5, "venue": "work"},
             "venue_home": {**nv12, "userid": 5, "venue": "home"}, "venue_none": {**nv12, "userid": 5}, "small_beta": {**nv8, "userid": 2}, "unknown_owner": {**nv12, "userid": 99}}
    got = decide_with(tmp_path, cases)
    for name in ("no_owner", "no_prefs", "beta_0", "unknown_owner", "venue_home", "venue_none"):
        assert got[name]["text"] == TOO_SMALL_12, name
    assert got["amd_no_beta"]["kind"] == "too_small" and got["amd_no_beta"]["text"].startswith(LEAD)
    for name in ("beta", "beta_empty_tag", "amd_beta", "venue_work"):
        assert got[name] is None, name
    # An 8 GB card of an owner who runs test applications is told the smallest minimum it could get: 12 GB.
    assert got["small_beta"]["text"].startswith("AIs@home needs a GPU with at least 12 GB of memory (NVIDIA, or AMD through Vulkan).")


def test_released_deprecated_and_missing_versions(tmp_path):
    nv12 = {**HOSTS["nvidia_12gb"], "userid": 1}
    released = [r for r in APP_VERSIONS if "_small" not in r["plan_class"]]
    # Released 12 GB versions: every 12 GB card counts.
    got = decide_with(tmp_path / "a", {"h": nv12}, released + [av("cuda_small")])
    assert got["h"] is None
    # Only deprecated ones, or none at all: as if the class were not there.
    got = decide_with(tmp_path / "b", {"h": nv12, "b": {**nv12, "userid": 2}},
                      released + [av("cuda_small", deprecated=1), av("cuda_small", beta=1, deprecated=1)])
    assert got["h"]["text"] == TOO_SMALL_12 and got["b"]["text"] == TOO_SMALL_12
    # No app version at all: nothing fits, nothing is said rather than something wrong.
    got = decide_with(tmp_path / "c", {"h": nv12, "big": {**HOSTS["nvidia_24gb"], "userid": 1}}, [])
    assert got["h"] is None and got["big"] is None
    # A failed app_version query counts as no database, not as no versions.
    got = decide_with(tmp_path / "e", {"h": nv12}, env={"APP_VERSIONS_FAIL": "1"})
    assert got["h"] is None
    # Without BOINC's database (no BoincAppVersion), every plan class counts.
    got = decide_with(tmp_path / "d", {"h": nv12}, env={"NO_APP_VERSIONS": "1"})
    assert got["h"] is None


# CPU flags as a Linux client sends them (/proc/cpuinfo), cut down; made up, not read from a host.
FLAGS_IVY = "fpu vme de pse tsc msr pae mce cx8 apic sep mtrr sse sse2 ht ssse3 cx16 sse4_1 sse4_2 popcnt aes xsave avx f16c rdrand"


FLAGS_HASWELL = FLAGS_IVY + " fma movbe avx2 bmi1 bmi2 erms"


FLAGS_NO_BMI2 = FLAGS_IVY + " fma avx2 bmi1 avx512f avx512_vbmi2"   # "avx512_vbmi2" is not "bmi2"


XEON_V2 = "Intel(R) Xeon(R) CPU E5-2680 v2 @ 2.80GHz"


GB = 1e9


GIB = 1024 ** 3


def host(*gpus, os_name="Linux Ubuntu", p_model=XEON_V2 + " [Family 6 Model 62 Stepping 4]", features=FLAGS_HASWELL,
         d_free=200 * GB, hostid=None):
    m = {"client_version": "8.2.4", "gpus": list(gpus)}
    if features is not None:
        m["p_features"] = features   # what a scheduler patch would write; the pinned server writes none
    h = {"os_name": os_name, "p_model": p_model, "d_free": d_free, "misc": json.dumps(m), "serialnum": ""}
    if hostid is not None:
        h["id"] = hostid
    return h


RTX3090 = gpu("nvidia", "NVIDIA GeForce RTX 3090", 24575)


RTX4060TI = gpu("nvidia", "NVIDIA GeForce RTX 4060 Ti", 16303)


RTX3070 = gpu("nvidia", "NVIDIA GeForce RTX 3070", 8192)


RX6800 = gpu("amd", "AMD Radeon RX 6800", 16368)


OTHERS = " Your other BOINC projects are not affected."


CPU_3 = ("AIs@home tasks for NVIDIA GPUs need a processor with AVX2, FMA and BMI2. This computer reports " + XEON_V2 +
         ", which lacks them, so it gets no AIs@home tasks. Tasks for AMD GPUs do not need them." + OTHERS)


DISK_12 = ("A first AIs@home task needs 17.5 GB of disk space, and BOINC leaves at least 1.1 GB free. This computer"
           " reports 12.3 GB free on the disk BOINC uses, so it gets no AIs@home tasks." + OTHERS)


MACOS = ("AIs@home has tasks only for 64-bit Windows and Linux on Intel or AMD processors. This computer runs macOS,"
         " so it gets no AIs@home tasks." + OTHERS)


MORE = {
    # The system first: a Mac with a card that would pass, a Mac with a small one, Android.
    "mac_intel_amd_16gb": host(gpu("amd", "AMD Radeon Pro W6800X", 16368), os_name="Darwin"),
    "mac_small_card": host(gpu("amd", "AMD Radeon Pro 5500M", 8176), os_name="Darwin", d_free=1 * GB, hostid=60),
    "mac_apple": host(gpu("apple", "Apple M2 Max", 98304), os_name="Darwin", features=None),
    "android": host(os_name="Android", p_model="ARMv8 Processor rev 4 (v8l)", features="fp asimd"),
    # Other systems are not guessed at: Linux on ARM gets the GPU's answer.
    "linux_arm": host(os_name="Linux Debian", p_model="Cortex-A76", features="fp asimd evtstrm"),
    # The processor: a card with enough memory, CPU features missing.
    "ivy_3090": host(RTX3090, features=FLAGS_IVY),
    "ivy_4060ti": host(RTX4060TI, features=FLAGS_IVY),
    "vbmi2_not_bmi2": host(RTX3090, features=FLAGS_NO_BMI2),
    "haswell_3090": host(RTX3090),
    "uppercase_flags": host(RTX3090, features=FLAGS_HASWELL.upper()),
    "ivy_3090_and_amd_16gb": host(RTX3090, RX6800, features=FLAGS_IVY),   # the AMD card's classes fit
    "ivy_amd_16gb": host(RX6800, features=FLAGS_IVY),
    "ivy_3070": host(RTX3070, features=FLAGS_IVY),                         # the card first
    "no_features_recorded": host(RTX3090, features=None),
    "empty_features": host(RTX3090, features="  "),
    # Older clients put the features in p_model's brackets; the scheduler reads both.
    "features_in_p_model": host(RTX3090, p_model=XEON_V2 + " [fpu sse avx2 fma f16c bmi2]", features="fpu sse"),
    "no_p_model": host(RTX3090, p_model="", features=FLAGS_IVY),
    # The disk: 1 GiB is the scheduler's floor; a first task needs 17.5e9 bytes.
    "disk_short": host(RTX4060TI, d_free=12.34 * GB, hostid=50),
    "disk_short_had_a_task": host(RTX4060TI, d_free=12.34 * GB, hostid=51),
    "disk_just_enough": host(RTX4060TI, d_free=17.5 * GB + GIB, hostid=52),
    "disk_one_byte_short": host(RTX4060TI, d_free=17.5 * GB + GIB - 1, hostid=53),
    "disk_not_reported": host(RTX4060TI, d_free=0, hostid=54),
    "disk_full": {**host(RTX4060TI, d_free=0, hostid=58), "d_total": 500 * GB},
    "disk_short_no_features": host(RTX4060TI, d_free=12.34 * GB, features=None, hostid=55),
    "disk_short_ivy": host(RTX4060TI, d_free=12.34 * GB, features=FLAGS_IVY, hostid=56),   # the processor first
    "disk_short_small_card": host(RTX3070, d_free=12.34 * GB, hostid=57),                  # the card first
    "disk_short_no_id": host(RTX4060TI, d_free=12.34 * GB),
}


RESULTS = {"51": 3}


def decide(tmp_path, cases, env=None, results=RESULTS):
    tree = php_tree(tmp_path, hosts={}, users={})
    (tree / "fixture.json").write_text(json.dumps({"hosts": {}, "users": {}, "results": results}))
    (tree / "cases.json").write_text(json.dumps(cases))
    return json.loads(php(tree, "decide.php", env))


@pytest.fixture(scope="module")
def more(tmp_path_factory):
    return decide(tmp_path_factory.mktemp("more"), MORE)


@pytest.mark.parametrize("name, kind", [
    ("mac_intel_amd_16gb", "no_platform"), ("mac_small_card", "no_platform"), ("mac_apple", "no_platform"),
    ("android", "no_platform"), ("linux_arm", "no_gpu"),
    ("ivy_3090", "no_cpu"), ("ivy_4060ti", "no_cpu"), ("vbmi2_not_bmi2", "no_cpu"), ("haswell_3090", None),
    ("uppercase_flags", None), ("ivy_3090_and_amd_16gb", None), ("ivy_amd_16gb", None), ("ivy_3070", "too_small"),
    ("no_features_recorded", None), ("empty_features", None), ("features_in_p_model", None), ("no_p_model", "no_cpu"),
    ("disk_short", "no_disk"), ("disk_short_had_a_task", None), ("disk_just_enough", None),
    ("disk_one_byte_short", "no_disk"), ("disk_not_reported", None), ("disk_full", "no_disk"), ("disk_short_no_features", "no_disk"),
    ("disk_short_ivy", "no_cpu"), ("disk_short_small_card", "too_small"), ("disk_short_no_id", None),
])
def test_one_reason_per_host_in_order(more, name, kind):
    n = more[name]
    if kind is None:
        assert n is None, n
    else:
        assert n is not None and n["kind"] == kind, n
    if n:
        assert n["text"].endswith(OTHERS) and n["text"].count("so it gets no AIs@home tasks") == 1


def test_the_new_volunteer_texts(more):
    assert more["mac_intel_amd_16gb"] == {"kind": "no_platform", "title": "No AIs@home tasks for macOS", "text": MACOS,
                                          "summary": "no_platform|macOS"}
    assert more["android"]["title"] == "No AIs@home tasks for Android"
    assert more["android"]["text"] == MACOS.replace("macOS", "Android")
    assert more["ivy_3090"]["title"] == "No AIs@home tasks for " + XEON_V2, "p_model without its bracketed part"
    assert more["ivy_3090"]["text"] == CPU_3
    assert more["vbmi2_not_bmi2"]["text"] == (
        "AIs@home tasks for NVIDIA GPUs need a processor with BMI2. This computer reports " + XEON_V2 +
        ", which lacks it, so it gets no AIs@home tasks. Tasks for AMD GPUs do not need it." + OTHERS)
    assert more["no_p_model"]["title"] == "No AIs@home tasks for this processor"
    assert more["no_p_model"]["text"].startswith("AIs@home tasks for NVIDIA GPUs need a processor with AVX2, FMA and"
                                                 " BMI2. This computer's processor lacks them, so it gets")
    assert more["disk_short"]["title"] == "No AIs@home tasks for this computer"
    assert more["disk_short"]["text"] == DISK_12
    # Free space rounded down, the need and the floor (1 GiB) up: the numbers never add up to enough.
    assert "reports 18.5 GB free" in more["disk_one_byte_short"]["text"]
    assert "This computer reports 0 GB free on the disk" in more["disk_full"]["text"]
    assert more["linux_arm"]["text"] == NO_GPU


def test_the_summary_changes_with_the_reason_and_its_subject(more):
    summaries = [more[k]["summary"] for k in ("mac_intel_amd_16gb", "android", "ivy_3090", "vbmi2_not_bmi2",
                                              "no_p_model", "disk_short", "disk_one_byte_short", "linux_arm")]
    assert len(set(summaries)) == len(summaries)
    assert more["ivy_3090"]["summary"] == more["ivy_4060ti"]["summary"], "the same processor and features"


def test_the_result_query_runs_only_when_the_disk_is_short(more):
    """One indexed query (result's (hostid, id desc)), and only for a host whose disk is already short."""
    assert more["_queries"] == ["hostid=50", "hostid=51", "hostid=53", "hostid=58", "hostid=55"]


def test_the_processor_reason_follows_the_plan_classes(tmp_path):
    spec = (FILES / "plan_class_spec.xml").read_text()
    cases = {k: MORE[k] for k in ("ivy_3090", "ivy_3090_and_amd_16gb", "ivy_amd_16gb", "haswell_3090")}
    # The AMD classes asking for AVX2 too: the AMD card no longer helps, and nothing says AMD does not need it.
    (tmp_path / "a").mkdir()
    (tmp_path / "amd_avx2.xml").write_text(spec.replace("<gpu_type>amd</gpu_type>",
                                                        "<gpu_type>amd</gpu_type>\n        <cpu_feature>avx2</cpu_feature>"))
    tree = php_tree(tmp_path / "a")
    shutil.copy(tmp_path / "amd_avx2.xml", tree / "amd_avx2.xml")
    (tree / "cases.json").write_text(json.dumps(cases))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../amd_avx2.xml"}))
    assert got["ivy_3090"]["text"] == CPU_3.replace(" Tasks for AMD GPUs do not need them.", "")
    assert got["ivy_amd_16gb"]["text"].startswith("AIs@home tasks for AMD GPUs need a processor with AVX2. ")
    assert "Tasks for NVIDIA GPUs do not need it" not in got["ivy_amd_16gb"]["text"], "NVIDIA's classes ask for it"
    both = got["ivy_3090_and_amd_16gb"]
    assert both["kind"] == "no_cpu" and both["text"].startswith("AIs@home tasks need a processor with AVX2, FMA and BMI2.")
    assert got["haswell_3090"] is None
    # No cpu_feature anywhere: the processor is never the reason.
    (tree / "none.xml").write_text(re.sub(r"\s*<cpu_feature>\w+</cpu_feature>", "", spec))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../none.xml"}))
    assert got["ivy_3090"] is None and got["ivy_amd_16gb"] is None


@pytest.mark.parametrize("spec", ["missing.xml", "garbage.xml"])
def test_unreadable_plan_classes_say_nothing_about_gpu_or_processor(tmp_path, spec):
    tree = php_tree(tmp_path)
    (tree / "garbage.xml").write_text("<plan_classes><plan_class>")
    cases = {k: MORE[k] for k in ("ivy_3090", "ivy_3070", "disk_short", "mac_apple")}
    (tree / "cases.json").write_text(json.dumps(cases))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../" + spec}))
    assert got["ivy_3090"] is None and got["ivy_3070"] is None and got["disk_short"] is None
    assert got["mac_apple"]["kind"] == "no_platform", "the system needs no file"


@pytest.mark.parametrize("config, short_at, floor", [
    (CONFIG_XML, 17.5 * GB + GIB, ", and BOINC leaves at least 1.1 GB free"),
    (CONFIG_XML.replace("<config>", "<config>\n<default_disk_min_free_gb>3</default_disk_min_free_gb>"),
     17.5 * GB + 3 * GIB, ", and BOINC leaves at least 3.3 GB free"),
    (CONFIG_XML.replace("<config>", "<config>\n<default_disk_min_free_gb>0.5</default_disk_min_free_gb>"),
     17.5 * GB + 0.5 * GIB, ", and BOINC leaves at least 0.6 GB free"),
    (CONFIG_XML.replace("<config>", "<config>\n<default_disk_min_free_gb>0</default_disk_min_free_gb>"), 17.5 * GB, ""),
])
def test_the_disk_numbers_come_from_config_and_template(tmp_path, config, short_at, floor):
    tree = php_tree(tmp_path)
    (tree / "config.xml").write_text(config)
    (tree / "fixture.json").write_text(json.dumps({"hosts": {}, "users": {}, "results": {}}))
    cases = {"short": host(RTX4060TI, d_free=short_at - 1, hostid=1), "enough": host(RTX4060TI, d_free=short_at, hostid=2)}
    (tree / "cases.json").write_text(json.dumps(cases))
    got = json.loads(php(tree, "decide.php"))
    assert got["enough"] is None
    assert got["short"]["text"].startswith(f"A first AIs@home task needs 17.5 GB of disk space{floor}. This computer")
    # A bigger work unit needs more.
    (tree / "templates/pilot_in").write_text(PILOT_IN.replace("17.5e9", "30e9"))
    got = json.loads(php(tree, "decide.php", {"TEMPLATE": "../../templates/pilot_in"}))
    assert got["enough"]["kind"] == "no_disk" and "needs 30 GB of disk space" in got["enough"]["text"]


@pytest.mark.parametrize("broken", ["no_template", "garbage_template", "no_bound", "no_config", "garbage_config"])
def test_disk_files_missing_or_unreadable_say_nothing(tmp_path, broken):
    tree = php_tree(tmp_path)
    t, c = tree / "templates/pilot_in", tree / "config.xml"
    {"no_template": lambda: t.unlink(), "garbage_template": lambda: t.write_text("<input_template><workunit>"),
     "no_bound": lambda: t.write_text(PILOT_IN.replace("<rsc_disk_bound>17.5e9</rsc_disk_bound>", "")),
     "no_config": lambda: c.unlink(), "garbage_config": lambda: c.write_text("<boinc><config>")}[broken]()
    (tree / "cases.json").write_text(json.dumps({"disk_short": MORE["disk_short"]}))
    got = json.loads(php(tree, "decide.php"))
    assert got["disk_short"] is None and got["_queries"] == []


def test_the_code_repos_template_gives_the_numbers():
    """The real boinc/templates/pilot_in.xml, which the deploy installs as the work units' template."""
    real = ET.fromstring((REPO / "boinc" / "templates" / "pilot_in.xml").read_text()).find("workunit").findtext("rsc_disk_bound").strip()
    assert float(real) == 17.5e9, "DISK_12 and the about page say 17.5 GB"


def test_platforms_are_the_ones_the_notice_assumes():
    """no_platform says the project has tasks only for 64-bit Windows and Linux on x86_64."""
    xml = (TEMPLATES / "project.xml.j2").read_text()
    root = ET.fromstring(re.sub(r"\{#.*?#\}", "", xml, flags=re.S))
    assert sorted(p.findtext("name") for p in root.iter("platform")) == ["windows_x86_64", "x86_64-pc-linux-gnu"]


def test_cpu_features_are_on_the_nvidia_classes_only():
    """The texts' "Tasks for AMD GPUs do not need them" holds for the plan classes."""
    root = ET.parse(FILES / "plan_class_spec.xml").getroot()
    feats = {c.findtext("name"): [f.text for f in c.iter("cpu_feature")] for c in root.iter("plan_class")}
    assert {n: f for n, f in feats.items() if f} == {n: ["avx2", "fma", "f16c", "bmi2"] for n in feats if n.startswith("cuda_")}


def nv(model, ram_mb, count=1):
    return gpu("nvidia", model, ram_mb, count)


V100 = nv("Tesla V100-SXM2-32GB", 32510, count=2)       # 7.0: cuda_big_old and cuda_std_old take it


P40 = nv("Tesla P40", 24451)                             # 6.1: no plan class does


P40_TEXT = ("AIs@home tasks run on NVIDIA cards of the RTX 30, 40 and 50 series, or on AMD cards through Vulkan. This"
            " computer reports Tesla P40, an NVIDIA card of another generation, so it gets no AIs@home tasks."
            + OTHERS)


# Made-up hosts; the names are as nvidia-smi and BOINC show the cards, the memory about what they report (MiB).
GENERATION = {
    # Supported: never the generation notice.
    "rtx_3090": host(nv("NVIDIA GeForce RTX 3090", 24576)),
    "rtx_4090": host(nv("NVIDIA GeForce RTX 4090", 24564)),
    "rtx_5080": host(nv("NVIDIA GeForce RTX 5080", 16303)),
    "rtx_5090": host(nv("NVIDIA GeForce RTX 5090", 32607)),
    "rtx_4070_ti_super": host(nv("NVIDIA GeForce RTX 4070 Ti SUPER", 16376)),
    "rtx_4080": host(nv("NVIDIA GeForce RTX 4080", 16375)),
    "rtx_a5000": host(nv("NVIDIA RTX A5000", 24564)),
    "rtx_2000_ada": host(nv("NVIDIA RTX 2000 Ada Generation", 16380)),      # not an RTX 20
    "rtx_5000_ada": host(nv("NVIDIA RTX 5000 Ada Generation", 32760)),
    "rtx_pro_6000_blackwell": host(nv("NVIDIA RTX PRO 6000 Blackwell Workstation Edition", 97887)),
    "a40": host(nv("NVIDIA A40", 46068)),                                   # 8.6, not an A30 or A100
    "a10": host(nv("NVIDIA A10", 23028)),
    "l40s": host(nv("NVIDIA L40S", 46068)),
    "amd_vulkan": host(gpu("amd", "AMD Radeon RX 7900 XTX", 24560)),
    "amd_vulkan_16gb": host(RX6800),
    "unknown_name": host(nv("NVIDIA Graphics Device", 24576)),              # a name the table does not know
    # Compute capability 7.0, 7.5 and 8.0 with enough memory: the *_old plan classes take them.
    "v100_x2": host(V100),
    "v100_16gb": host(nv("Tesla V100-PCIE-16GB", 16160)),
    "v100s": host(nv("Tesla V100S-PCIE-32GB", 32510)),
    "quadro_gv100": host(nv("Quadro GV100", 32508)),
    "titan_rtx": host(nv("NVIDIA TITAN RTX", 24220)),
    "quadro_rtx_6000": host(nv("Quadro RTX 6000", 24220)),
    "quadro_rtx_5000": host(nv("Quadro RTX 5000", 16384)),
    "rtx_2080_ti_22gb": host(nv("NVIDIA GeForce RTX 2080 Ti", 22528)),      # a card rebuilt with more memory
    "a100": host(nv("NVIDIA A100-SXM4-40GB", 40536)),
    "a30": host(nv("NVIDIA A30", 24258)),
    # Another generation, enough memory: above 8.0 and not an RTX, or below 7.0.
    "h100": host(nv("NVIDIA H100 80GB HBM3", 81559)),
    "tesla_p40": host(P40),
    "tesla_p100": host(nv("Tesla P100-PCIE-16GB", 16280)),
    "quadro_gp100": host(nv("Quadro GP100", 16278)),
    "b300": host(nv("NVIDIA B300", 275000)),
    "quadro_p6000": host(nv("Quadro P6000", 24449)),
    "tesla_m40": host(nv("Tesla M40 24GB", 24478)),
    "v100_serialnum": {"os_name": "Linux Ubuntu", "p_model": "", "d_free": 200 * GB, "misc": "",
                       "serialnum": "[BOINC|7.24.1][CUDA|Tesla V100-SXM2-32GB|2|32510MB|53554|300]"},
    # Memory wins: too little memory is the memory notice, whatever the generation.
    "rtx_2080_ti": host(nv("NVIDIA GeForce RTX 2080 Ti", 11264)),
    "tesla_t4": host(nv("Tesla T4", 15360)),
    "titan_v": host(nv("NVIDIA TITAN V", 12288)),
    "gtx_1080_ti": host(nv("NVIDIA GeForce GTX 1080 Ti", 11264)),
    # One supported and one unsupported card: the host can get tasks, so nothing. Of two NVIDIA cards the client
    # reports the one with the highest compute capability (the 3090); a second entry is not read.
    "rtx_3090_and_v100": host(nv("NVIDIA GeForce RTX 3090", 24576), V100),
    "v100_and_amd_16gb": host(V100, RX6800),
    "amd_16gb_and_v100": host(RX6800, V100),
    "p40_and_amd_16gb": host(P40, RX6800),
    "v100_and_amd_8gb": host(V100, gpu("amd", "AMD Radeon RX 6600", 8176)),
    # An AMD card that does not fit does not help.
    "p40_and_amd_8gb": host(P40, gpu("amd", "AMD Radeon RX 6600", 8176)),
    "p40_and_amd_integrated": host(P40, gpu("amd", "AMD Radeon(TM) Graphics", 37800)),
    # The order: the system before the card, the card before the processor and the disk.
    "p40_mac": host(P40, os_name="Darwin"),
    "p40_ivy": host(P40, features=FLAGS_IVY),
    "p40_disk_short": host(P40, d_free=1 * GB, hostid=70),
    "v100_and_amd_16gb_ivy": host(V100, RX6800, features=FLAGS_IVY),        # the AMD classes ask for no CPU feature
    # A card the *_old classes take is judged like any other card after that: the processor, then the disk. (The
    # *_old classes ask for the same CPU features as the other cuda classes; old Xeons are common V100 hosts.)
    "v100_ivy": host(V100, features=FLAGS_IVY),
    "v100_ivy_features_not_recorded": host(V100, features=None),
    "v100_disk_short": host(V100, d_free=12.34 * GB, hostid=71),
}


@pytest.fixture(scope="module")
def generation(tmp_path_factory):
    return decide(tmp_path_factory.mktemp("generation"), GENERATION)


@pytest.mark.parametrize("name", ["rtx_3090", "rtx_4090", "rtx_5080", "rtx_5090", "rtx_4070_ti_super", "rtx_4080",
                                  "rtx_a5000", "rtx_2000_ada", "rtx_5000_ada", "rtx_pro_6000_blackwell", "a40", "a10",
                                  "l40s", "amd_vulkan", "amd_vulkan_16gb", "unknown_name", "rtx_3090_and_v100",
                                  "v100_and_amd_16gb", "amd_16gb_and_v100", "v100_and_amd_16gb_ivy", "p40_and_amd_16gb"])
def test_a_supported_card_never_gets_the_generation_notice(generation, name):
    assert generation[name] is None, generation[name]


@pytest.mark.parametrize("name", ["v100_x2", "v100_16gb", "v100s", "quadro_gv100", "titan_rtx", "quadro_rtx_6000",
                                  "quadro_rtx_5000", "rtx_2080_ti_22gb", "a100", "a30", "v100_serialnum",
                                  "v100_and_amd_8gb", "v100_ivy_features_not_recorded"])
def test_a_card_the_older_generations_classes_take_gets_no_notice(generation, name):
    """Compute capability 7.0 to 8.0 with 16 GB or more: cuda_big_old or cuda_std_old fits, so nothing is said."""
    assert generation[name] is None, generation[name]


def test_a_card_of_the_older_generations_is_then_judged_like_any_other(generation):
    cpu = generation["v100_ivy"]
    assert cpu["kind"] == "no_cpu" and cpu["text"] == CPU_3, "an old Xeon under a V100: the processor is the reason"
    disk = generation["v100_disk_short"]
    assert disk["kind"] == "no_disk" and disk["text"] == DISK_12


@pytest.mark.parametrize("name, card", [
    ("h100", "NVIDIA H100 80GB HBM3"),
    ("tesla_p40", "Tesla P40"), ("tesla_p100", "Tesla P100-PCIE-16GB"), ("quadro_gp100", "Quadro GP100"),
    ("b300", "NVIDIA B300"), ("quadro_p6000", "Quadro P6000"), ("tesla_m40", "Tesla M40 24GB"),
    ("p40_and_amd_8gb", "Tesla P40"), ("p40_and_amd_integrated", "Tesla P40"), ("p40_ivy", "Tesla P40"),
    ("p40_disk_short", "Tesla P40"),
])
def test_a_card_of_another_generation_with_enough_memory(generation, name, card):
    assert generation[name] == {"kind": "gpu_generation", "title": "No AIs@home tasks for " + card,
                                "text": P40_TEXT.replace("Tesla P40", card),
                                "summary": "gpu_generation|" + card}


@pytest.mark.parametrize("name, card", [
    ("rtx_2080_ti", "NVIDIA GeForce RTX 2080 Ti with 11 GB"), ("tesla_t4", "Tesla T4 with 15 GB"),
    ("titan_v", "NVIDIA TITAN V with 12 GB"), ("gtx_1080_ti", "NVIDIA GeForce GTX 1080 Ti with 11 GB"),
])
def test_memory_wins_over_the_generation(generation, name, card):
    n = generation[name]
    assert n["kind"] == "too_small"
    assert n["text"] == f"{LEAD} This computer reports {card}, so it gets no AIs@home tasks." + OTHERS


def test_the_generation_text_and_its_place_in_the_order(generation):
    assert generation["tesla_p40"]["text"] == P40_TEXT
    assert generation["p40_mac"]["kind"] == "no_platform"
    assert generation["_queries"] == ["hostid=71"], "no result query for the P40 (70): the card is said before the disk"
    for word in ("soon", "yet", "later", "will", "plan", "future"):
        assert not re.search(rf"\b{word}\b", P40_TEXT), "no promise of support"


def test_the_generation_follows_the_plan_classes(tmp_path):
    """The bounds are plan_class_spec.xml's: a class that takes an older compute capability ends the notice for it."""
    real = (FILES / "plan_class_spec.xml").read_text()
    cases = {k: GENERATION[k] for k in ("v100_x2", "titan_rtx", "a100", "h100", "rtx_3090", "v100_ivy", "tesla_t4",
                                        "tesla_p100", "tesla_p40", "quadro_rtx_5000")}
    tree = php_tree(tmp_path)
    (tree / "fixture.json").write_text(json.dumps({"hosts": {}, "users": {}, "results": {}}))
    (tree / "cases.json").write_text(json.dumps(cases))
    # Without cuda_big_old, cuda_std_old and cuda_small_old (the file before them): 7.0 to 8.0 is outside every class.
    spec, n = re.subn(r"    <plan_class>\s*<name>cuda_\w+_old</name>.*?</plan_class>\n", "", real, flags=re.S)
    assert n == 3 and "_old</name>" not in spec
    (tree / "before.xml").write_text(spec)
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../before.xml"}))
    for k in ("v100_x2", "titan_rtx", "a100", "h100", "v100_ivy", "tesla_p100", "tesla_p40", "quadro_rtx_5000"):
        assert got[k]["kind"] == "gpu_generation", k
    # Only cuda_big_old: a 16 GB card of those generations is still outside every class its memory meets.
    (tree / "big_old.xml").write_text(re.sub(r"    <plan_class>\s*<name>cuda_std_old</name>.*?</plan_class>\n", "", real, flags=re.S))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../big_old.xml"}))
    assert got["titan_rtx"] is None and got["quadro_rtx_5000"]["kind"] == "gpu_generation"
    # The engine built for Volta and up (7.0 to 8.9): V100, TITAN RTX and A100 pass, an H100 (9.0) does not.
    (tree / "older.xml").write_text(spec.replace("<min_nvidia_compcap>806</min_nvidia_compcap>",
                                                 "<min_nvidia_compcap>700</min_nvidia_compcap>"))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../older.xml"}))
    assert got["v100_x2"] is None and got["titan_rtx"] is None and got["a100"] is None and got["rtx_3090"] is None
    assert got["h100"]["kind"] == "gpu_generation"
    assert got["v100_ivy"]["kind"] == "no_cpu", "the card passes, so the processor is the reason"
    assert got["tesla_t4"]["kind"] == "too_small"
    # Only the standard classes lowered: a 32 GB V100 passes through cuda_std.
    (tree / "std.xml").write_text(re.sub(r"(<name>cuda_std</name>.*?<min_nvidia_compcap>)806", r"\g<1>700", spec, flags=re.S))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../std.xml"}))
    assert got["v100_x2"] is None and got["h100"]["kind"] == "gpu_generation"
    # A class for compute capability 6.0 alone takes a P100 (6.0), not a P40 (6.1).
    (tree / "p100.xml").write_text(re.sub(r"(<name>cuda_std</name>.*?)<min_nvidia_compcap>806</min_nvidia_compcap>(\s*)"
                                          r"<max_nvidia_compcap>809", r"\g<1><min_nvidia_compcap>600</min_nvidia_compcap>\g<2>"
                                          r"<max_nvidia_compcap>600", spec, flags=re.S))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../p100.xml"}))
    assert got["tesla_p100"] is None and got["tesla_p40"]["kind"] == "gpu_generation"
    # No bounds at all: the generation is never the reason.
    (tree / "none.xml").write_text(re.sub(r"\s*<(min|max)_nvidia_compcap>\d+</\1_nvidia_compcap>", "", spec))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../none.xml"}))
    assert got["v100_x2"] is None and got["h100"] is None and got["a100"] is None
    # NVIDIA classes only: the sentence names no AMD.
    (tree / "nvidia.xml").write_text(re.sub(r"<plan_class>\s*<name>amd_\w+</name>.*?</plan_class>", "", spec, flags=re.S))
    got = json.loads(php(tree, "decide.php", {"SPEC": "../../nvidia.xml"}))
    assert got["tesla_p40"]["text"].startswith("AIs@home tasks run on NVIDIA cards of the RTX 30, 40 and 50 series. This computer")


def test_the_named_series_are_the_plan_classes():
    """AIHOME_NVIDIA_SERIES ("RTX 30, 40 and 50 series") is written by hand: it holds while the NVIDIA plan classes
    cover compute capability 8.6 to 8.9 (RTX 30 and 40), 12.0x (RTX 50) and 7.0 to 8.0, which the sentence leaves out
    on purpose (cuda_big_old, cuda_std_old: no such card has run a task, and no card that gets the notice is one of
    them). When this fails, change the sentence in gpu_notice_aihome.inc with the plan classes (and about.php's card
    table)."""
    root = ET.parse(FILES / "plan_class_spec.xml").getroot()
    bounds = {(int(c.findtext("min_nvidia_compcap")), int(c.findtext("max_nvidia_compcap")))
              for c in root.iter("plan_class") if c.findtext("gpu_type").strip() == "nvidia"}
    assert bounds == {(700, 800), (806, 809), (1200, 1209)}
    assert 'const AIHOME_NVIDIA_SERIES = "RTX 30, 40 and 50 series";' in (FILES / "gpu_notice_aihome.inc").read_text()


AUTH = {"7": {"authenticator": "0123456789abcdef0123456789abcdef", "passwd_hash": "fedcba9876543210fedcba9876543210"},
        "8": {"authenticator": "abcdefabcdefabcdefabcdefabcdefab", "passwd_hash": "00112233445566778899aabbccddeeff"}}


def rss_auth(userid):
    import hashlib
    u = AUTH[str(userid)]
    return f"{userid}_" + hashlib.md5((u["authenticator"] + u["passwd_hash"] + "notify_rss").encode()).hexdigest()


def feed(tmp_path, host, hostid="42", auth=None, userid=7):
    tree = php_tree(tmp_path, hosts={"42": {**host, "userid": userid}}, users=AUTH)
    q = f"hostid={hostid}&auth={auth if auth is not None else rss_auth(userid)}"
    return php(tree, "host_notices_aihome.php", {"QUERY_STRING": q})


@pytest.mark.parametrize("hostid, auth", [
    ("42", "8_" + "0" * 32),          # a wrong auth
    ("42", None),                      # another account's valid auth (user 8's, for user 7's host)
    ("43", None),                      # no such host
    ("0", None), ("x", None), ("", None),
])
def test_feed_refuses_a_host_and_auth_that_do_not_belong_together(tmp_path, hostid, auth):
    out = feed(tmp_path, HOSTS["nvidia_12gb"], hostid=hostid, auth=auth if auth is not None else rss_auth(8))
    assert "<error_num>-155</error_num>" in out and "<item>" not in out and "RTX" not in out


def test_feed_database_down_is_an_xml_error(tmp_path):
    """The client keeps its notices after an XML error but drops them after a page without items."""
    tree = php_tree(tmp_path, hosts={"42": {**HOSTS["nvidia_12gb"], "userid": 7}}, users=AUTH)
    out = php(tree, "host_notices_aihome.php", {"QUERY_STRING": f"hostid=42&auth={rss_auth(7)}", "DB_DOWN": "1"})
    assert "<error_num>-138</error_num>" in out and "<html>" not in out


def item_of(out):
    channel = ET.fromstring(out).find("channel")
    assert channel.findtext("title") == "AIs@home notices for this computer"
    return channel.findall("item")


def test_feed_says_why_a_small_card_gets_no_tasks(tmp_path):
    out = feed(tmp_path, HOSTS["nvidia_12gb"])
    [item] = item_of(out)
    assert item.findtext("title") == "No AIs@home tasks for NVIDIA GeForce RTX 3060 (12 GB)"
    assert item.findtext("description") == TOO_SMALL_12
    assert item.findtext("link") == MASTER + "about.php#requirements"
    assert re.fullmatch(re.escape(MASTER) + r"_aihome_gpu_42_[0-9a-f]{12}", item.findtext("guid"))
    # The client's pubDate format (client/cs_notice.cpp parse_rss_time), the start of this week: never older than the
    # client's 30 days, the same on every fetch of the week.
    date = item.findtext("pubDate")
    assert re.fullmatch(r"[A-Z][a-z]{2}, \d{2} [A-Z][a-z]{2} \d{4} 00:00:00 GMT", date)
    age = time.time() - parsedate_to_datetime(date).timestamp()
    assert 0 <= age <= 7 * 86400 and int(parsedate_to_datetime(date).timestamp()) % (7 * 86400) == 0


def test_feed_no_gpu_and_nothing_for_a_card_that_fits(tmp_path):
    [item] = item_of(feed(tmp_path / "a", HOSTS["intel_integrated"]))
    assert item.findtext("description") == NO_GPU
    assert item_of(feed(tmp_path / "b", HOSTS["nvidia_16gb"])) == [], "an empty feed: the client removes an old notice"


def test_feed_guid_and_title_change_with_the_card(tmp_path):
    a = item_of(feed(tmp_path / "a", HOSTS["nvidia_12gb"]))[0]
    b = item_of(feed(tmp_path / "b", HOSTS["nvidia_12gb_serialnum"]))[0]
    c = item_of(feed(tmp_path / "c", {"misc": misc(gpu("nvidia", "NVIDIA GeForce RTX 3070", 8192)), "serialnum": ""}))[0]
    assert a.findtext("guid") == b.findtext("guid"), "the same card, read from misc or serialnum"
    assert a.findtext("guid") != c.findtext("guid")
    # The client tells duplicates by title, and the description without its digits (same_text()): a different card
    # must differ there, or the old notice would stay.
    assert a.findtext("title") != c.findtext("title")


def test_feed_carries_the_other_reasons(tmp_path):
    [mac] = item_of(feed(tmp_path / "a", MORE["mac_intel_amd_16gb"]))
    assert mac.findtext("title") == "No AIs@home tasks for macOS" and mac.findtext("description") == MACOS
    [cpu] = item_of(feed(tmp_path / "b", MORE["ivy_3090"]))
    assert cpu.findtext("title") == "No AIs@home tasks for " + XEON_V2 and cpu.findtext("description") == CPU_3
    # The feed's host has id 42: no results for it, so the short disk is said; with one, nothing.
    [disk] = item_of(feed(tmp_path / "c", MORE["disk_short"]))
    assert disk.findtext("description") == DISK_12
    [old] = item_of(feed(tmp_path / "e", GENERATION["tesla_p40"]))
    assert old.findtext("title") == "No AIs@home tasks for Tesla P40" and old.findtext("description") == P40_TEXT
    assert item_of(feed(tmp_path / "f", GENERATION["v100_x2"])) == [], "a V100 fits cuda_big_old: an empty feed"
    guids = {i.findtext("guid") for i in (mac, cpu, disk, old)}
    assert len(guids) == 4
    tree = php_tree(tmp_path / "d", hosts={"42": {**MORE["disk_short"], "userid": 7}}, users=AUTH)
    fixture = json.loads((tree / "fixture.json").read_text())
    (tree / "fixture.json").write_text(json.dumps({**fixture, "results": {"42": 1}}))
    assert item_of(php(tree, "host_notices_aihome.php", {"QUERY_STRING": f"hostid=42&auth={rss_auth(7)}"})) == []


def test_feed_escapes_the_card_name(tmp_path):
    name = 'NVIDIA <b>x</b> & "y" ]]> <script>z</script>'
    out = feed(tmp_path, {"misc": misc(gpu("nvidia", name, 8192)), "serialnum": ""})
    assert "<b>" not in out and "<script>" not in out and out.count("]]>") == 2
    [item] = item_of(out)
    esc = 'NVIDIA &lt;b&gt;x&lt;/b&gt; &amp; &quot;y&quot; ]]&gt; &lt;script&gt;z&lt;/script&gt;'
    assert item.findtext("title") == f"No AIs@home tasks for {esc} (8 GB)"
    assert f"This computer reports {esc} with 8 GB" in item.findtext("description")


def test_client_links_carry_the_per_host_feed():
    gui = render("gui_urls.xml.j2")
    feeds = re.findall(r"<rss_feed>\s*<url>(.*?)</url>\s*<poll_interval>(\d+)</poll_interval>\s*</rss_feed>", gui)
    assert ("<master_url/>host_notices_aihome.php?hostid=<hostid/>&auth=<rss_auth/>", "3600") in feeds
    assert len(feeds) == 3 and "<!--" not in gui, "the scheduler pastes it into every reply: no XML comment"


def test_about_names_the_notices_tab():
    about = render("about.php.j2")
    faq = about.split('Why do I get no tasks ("got 0 new tasks")?', 1)[1].split("<dt>", 1)[0]
    assert ("When the reason is your GPU, your operating system or too little free disk for a first task, BOINC"
            " Manager's Notices tab and the computer's page here say so.") in " ".join(faq.split())
    assert "processor" not in faq, "the processor notice waits for the scheduler to record CPU features"
    assert "your card is below 16 GB or of a generation this build does not support" in " ".join(faq.split())
