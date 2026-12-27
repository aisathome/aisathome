# SPDX-License-Identifier: Apache-2.0
"""Offline checks of the patched BOINC scheduler (files/scheduler; boinc/server/README.md, "The scheduler patch"):

- the patch: check_disk_stock.cpp, found once in the stock sched_check.cpp, replaced by check_disk_aihome.cpp;
- against BOINC's source at the pinned commit, when a BOINC checkout is there ($BOINC_SRC, a git checkout that has
  the commit; skipped otherwise): the stock function is in sched/sched_check.cpp once, the Makefile's cgi_sources is
  sched/Makefile.am's, the patched file compiles (-fsyntax-only, with stand-ins for configure's config.h and MySQL's
  header), and check_disk() behaves: built with BOINC's own XML parser and FILE_INFO::parse() from the pinned tree,
  everything else of the scheduler stood in for;
- the requirements page's disk figures, from node/setup/tiers.json and boinc/templates/pilot_in.xml."""

import json
import os
import pathlib
import re
import shutil
import subprocess

import pytest

from helpers import FILES, REPO, TEMPLATES

SCHED_FILES = FILES / "scheduler"
# BOINC server release 1.6.3, the release the project runs (the CI's validator job builds against the same commit).
PIN = "351ad42a102c2bbe70e33f7aa44c23ac6ac3db9c"

# The deploy reads both files as Ansible's file lookup does: the text, trailing whitespace stripped.
STOCK_FN = (SCHED_FILES / "check_disk_stock.cpp").read_text().rstrip()
OURS_FN = (SCHED_FILES / "check_disk_aihome.cpp").read_text().rstrip()


def applies(stock_file):
    """The patch applies: the stock function is there, once."""
    return stock_file.count(STOCK_FN) == 1


def patched(stock_file):
    """The patched sched_check.cpp, as the deploy writes it."""
    assert applies(stock_file)
    return stock_file.replace(STOCK_FN, OURS_FN)


def test_the_fragments_hold_nothing_jinja_would_read():
    for text in (STOCK_FN, OURS_FN):
        assert not re.search(r"\{\{|\{%|\{#", text), "nothing Jinja would read in the C++"


def stock_with_context():
    """A sched_check.cpp: the stock function between stock neighbours (the full file in the upstream tests)."""
    return ("static inline int check_memory(WORKUNIT& wu) {\n    return 0;\n}\n\n" + STOCK_FN +
            "\n\nstatic inline int check_bandwidth(WORKUNIT& wu) {\n    return 0;\n}\n")


def test_patch_replaces_the_stock_function_once_and_keeps_the_rest():
    stock = stock_with_context()
    assert applies(stock)
    out = patched(stock)
    assert out == stock.replace(STOCK_FN, OURS_FN) and STOCK_FN not in out
    assert out.startswith("static inline int check_memory(") and out.endswith("check_bandwidth(WORKUNIT& wu) {\n"
                                                                                "    return 0;\n}\n")
    assert patched(stock) == out, "the same file every run: no change, no rebuild"


@pytest.mark.parametrize("case", ["patched already", "changed upstream", "twice", "missing"])
def test_the_patch_does_not_apply_to_anything_else(case):
    stock = stock_with_context()
    text = {"patched already": patched(stock),
            "changed upstream": stock.replace("double diff = wu.rsc_disk_bound - g_wreq->disk_available;",
                                              "double diff = wu.rsc_disk_bound - g_wreq->disk_available - 1;"),
            "twice": stock + "\n" + STOCK_FN + "\n",
            "missing": "// no check_disk() here\n"}[case]
    assert not applies(text)


def upstream():
    # $BOINC_SRC: a git checkout of BOINC that has the pinned commit (none: skipped)
    path = pathlib.Path(os.environ.get("BOINC_SRC", "/nonexistent"))
    if not (path / ".git").exists() or subprocess.run(["git", "-C", str(path), "cat-file", "-e", PIN + "^{commit}"],
                                                      capture_output=True).returncode != 0:
        pytest.skip(f"no BOINC checkout with {PIN[:9]} ($BOINC_SRC)")
    return path


def show(path):
    return subprocess.run(["git", "-C", str(upstream()), "show", f"{PIN}:{path}"], capture_output=True, text=True,
                          check=True).stdout


@pytest.fixture(scope="module")
def tree(tmp_path_factory):
    """The pinned release's sched/, lib/, db/, tools/, vda/ and api/, with stand-ins for configure's config.h and
    MySQL's header (the declarations sched_check.cpp's headers need, nothing to link)."""
    up = upstream()
    d = tmp_path_factory.mktemp("boinc")
    archive = subprocess.run(["git", "-C", str(up), "archive", PIN, "sched", "lib", "db", "tools", "vda", "api"],
                             capture_output=True, check=True).stdout
    subprocess.run(["tar", "-x", "-C", str(d)], input=archive, check=True)
    (d / "stub").mkdir()
    (d / "stub" / "config.h").write_text("")
    (d / "stub" / "mysql.h").write_text("typedef struct st_mysql MYSQL;\ntypedef struct st_mysql_res MYSQL_RES;\n"
                                        "typedef char **MYSQL_ROW;\n")
    return d


def test_stock_function_is_the_pinned_releases_once():
    stock = show("sched/sched_check.cpp")
    assert applies(stock)
    out = patched(stock)
    assert out.count("[aihome_disk]") == 1 and out.count("static inline int check_disk(WORKUNIT& wu) {") == 1
    # The function is still where the job checks call it.
    assert "    retval = check_disk(wu);\n    if (retval) return retval;\n" in out


def test_the_client_reports_sticky_files_and_the_scheduler_parses_them():
    client = show("client/cs_scheduler.cpp")
    assert "// report sticky files as needed" in client and "if (!fip->sticky) continue;" in client
    assert '"        <status>%d</status>\\n"' in client
    types = show("sched/sched_types.cpp")
    assert 'if (xp.match_tag("file_info")) {\n            FILE_INFO fi;\n            retval = fi.parse(xp);\n' \
           '            if (!retval) {\n                file_infos.push_back(fi);' in types
    assert "#define FILE_PRESENT        1" in show("lib/common_defs.h")
    assert "g_wreq->disk_available = max_allowable_disk();" in show("sched/sched_send.cpp")


def make(*args, **kw):
    if not shutil.which("make"):
        pytest.skip("needs make")
    return subprocess.run(["make", "-s", "-f", str(SCHED_FILES / "Makefile"), *args], capture_output=True, text=True,
                          **kw)


def test_makefile_sources_are_the_releases_cgi_sources(tree, tmp_path):
    assert make(f"BOINC={tree}", "check-sources").returncode == 0
    (tmp_path / "sched").mkdir()
    am = (tree / "sched" / "Makefile.am").read_text()
    (tmp_path / "sched" / "Makefile.am").write_text(am.replace("    sched_hr.cpp \\\n",
                                                               "    sched_hr.cpp \\\n    sched_new.cpp \\\n", 1))
    r = make(f"BOINC={tmp_path}", "check-sources")
    assert r.returncode != 0 and "a BOINC bump?" in r.stderr


def test_makefile_compiles_our_sched_check_and_links_like_the_validator(tree, tmp_path):
    (tmp_path / "src").mkdir()
    (tmp_path / "src" / "sched_check.cpp").write_text("// ours\n")
    r = make(f"BOINC={tree}", f"SRC={tmp_path / 'src'}", "MYSQL_CONFIG=true", "-n", "cgi", cwd=tmp_path)
    lines = r.stdout.splitlines()
    assert any(f"-o sched_check.o {tmp_path}/src/sched_check.cpp" in s for s in lines)
    assert not any(f"{tree}/sched/sched_check.cpp" in s for s in lines), "never the stock file"
    assert any(f"-o sched_vda.o {tree}/vda/sched_vda.cpp" in s for s in lines)
    link = [s for s in lines if " -o cgi " in s]
    assert len(link) == 1 and link[0].endswith(
        f"{tree}/sched/.libs/libsched.a {tree}/lib/.libs/libboinc_crypt.a {tree}/lib/.libs/libboinc.a  "
        "-lssl -lcrypto -lz -pthread")
    # Without our file, nothing is built (no fallback to the stock one through vpath).
    (tmp_path / "src" / "sched_check.cpp").unlink()
    r = make(f"BOINC={tree}", f"SRC={tmp_path / 'src'}", "MYSQL_CONFIG=true", "cgi", cwd=tmp_path)
    assert r.returncode != 0 and "are needed" in r.stderr


def gxx():
    cxx = shutil.which("g++")
    if not cxx:
        pytest.skip("needs g++")
    return cxx


def includes(tree):
    return [f"-I{tree}/stub"] + [f"-I{tree}/{d}" for d in ("", "lib", "db", "sched", "tools", "vda", "api")]


def test_patched_file_compiles(tree, tmp_path):
    f = tmp_path / "sched_check.cpp"
    f.write_text(patched((tree / "sched" / "sched_check.cpp").read_text()))
    r = subprocess.run([gxx(), "-std=c++17", "-fsyntax-only", "-Wall", "-Wextra", *includes(tree), str(f)],
                       capture_output=True, text=True)
    assert r.returncode == 0, r.stderr[-3000:]
    assert "aihome" not in r.stderr, "no warning in our code"


# The scheduler around check_disk() (sched_check.cpp's callers and globals), stood in for. FILE_INFO and its parse()
# are the pinned release's (FILE_INFO_SOURCE), and so are XML_PARSER and MIOFILE (lib/).
HARNESS = r"""
#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <vector>
#include "parse.h"
#include "common_defs.h"
#include "error_numbers.h"
#include "util.h"

FILE_INFO_SOURCE

struct WORKUNIT { unsigned long id; char name[256]; int appid; double rsc_disk_bound; char xml_doc[65536]; };
struct { std::vector<FILE_INFO> file_infos; } request, *g_request = &request;
struct RSC_DESC { double needed = 0; void set_insufficient(double x) { needed = x; } };
struct { double disk_available; RSC_DESC disk; } wreq, *g_wreq = &wreq;
struct { struct { unsigned long id; } host; } reply, *g_reply = &reply;
const int MSG_NORMAL = 4;
const int INFEASIBLE_DISK = 102;
struct { void printf(int kind, const char* fmt, ...) {
    va_list ap; va_start(ap, fmt); std::printf("LOG %d ", kind); std::vprintf(fmt, ap); va_end(ap);
} } log_messages;
void add_no_work_message(const char* m) { std::printf("MSG %s\n", m); }
const char* find_user_friendly_name(int) { return "AIs@home pilot"; }
double dtime() { return 0; }
extern "C" FILE* boinc_fopen(const char* p, const char* m) { return std::fopen(p, m); }

#include "check_disk_aihome.cpp"

// argv: rsc_disk_bound, disk_available, then the host's files as name:nbytes:status; the job's xml_doc on stdin.
int main(int argc, char** argv) {
    static WORKUNIT wu;
    wu.id = 7; strcpy(wu.name, "pilot_wu"); wu.rsc_disk_bound = atof(argv[1]);
    fread(wu.xml_doc, 1, sizeof(wu.xml_doc) - 1, stdin);
    wreq.disk_available = atof(argv[2]);
    reply.host.id = 42;
    for (int i = 3; i < argc; i++) {
        FILE_INFO fi; memset(&fi, 0, sizeof(fi));
        sscanf(argv[i], "%255[^:]:%lf:%d", fi.name, &fi.nbytes, &fi.status);
        fi.sticky = true;
        request.file_infos.push_back(fi);
    }
    for (int i = 0; i < 2; i++) {
        int ret = check_disk(wu);
        std::printf("RET %d %.0f\n", ret, g_wreq->disk.needed);
    }
}
"""


BIG, STD = "jf_54db94b16b77e3fe024faa893cc4b80d", "jf_94b7722b2439cb2ada0211ac56bc67f8"


MB = 1024 * 1024


def xml_doc(model, nbytes):
    """A pilot work unit's xml_doc as create_work writes it (tools/process_input_template.cpp: the template's flags,
    then a remote file's name, URL, MD5 and size), with boinc/templates/pilot_in.xml."""
    return f"""<file_info>
<sticky/>
<no_delete/>
<report_on_rpc/>
    <name>{model}</name>
    <url>https://huggingface.co/example/model.gguf</url>
    <md5_cksum>{model[3:]}</md5_cksum>
    <nbytes>{nbytes}</nbytes>
</file_info>
<file_info>
    <name>pilot_wu_credential</name>
    <url>https://boinc.example/aisathome/download/1a/pilot_wu_credential</url>
    <md5_cksum>0123456789abcdef0123456789abcdef</md5_cksum>
    <nbytes>64</nbytes>
</file_info>
<workunit>
    <file_ref>
        <file_name>{model}</file_name>
        <open_name>model.gguf</open_name>
    </file_ref>
    <file_ref>
        <file_name>pilot_wu_credential</file_name>
        <open_name>credential</open_name>
    </file_ref>
</workunit>
"""


@pytest.fixture(scope="module")
def harness(tree, tmp_path_factory):
    cxx = gxx()
    d = tmp_path_factory.mktemp("harness")
    h = (tree / "sched" / "sched_types.h").read_text()
    cpp = (tree / "sched" / "sched_types.cpp").read_text()
    struct = re.search(r"^struct FILE_INFO \{\n.*?^\};\n", h, re.S | re.M).group(0)
    parse = re.search(r"^int FILE_INFO::parse\(XML_PARSER& xp\) \{\n.*?^\}\n", cpp, re.S | re.M).group(0)
    (d / "harness.cpp").write_text(HARNESS.replace("FILE_INFO_SOURCE", struct + parse))
    shutil.copy(SCHED_FILES / "check_disk_aihome.cpp", d)
    lib = [str(tree / "lib" / f) for f in ("parse.cpp", "miofile.cpp", "mfile.cpp", "str_util.cpp")]
    r = subprocess.run([cxx, "-std=c++17", "-Wall", *includes(tree), "-o", str(d / "harness"), str(d / "harness.cpp"),
                        *lib], capture_output=True, text=True)
    assert r.returncode == 0, r.stderr[-3000:]

    def run(bound, available, doc, *host_files):
        out = subprocess.run([str(d / "harness"), repr(bound), repr(available), *host_files], input=doc,
                             capture_output=True, text=True, check=True).stdout
        return out.splitlines()
    return run


# 17.5e9: boinc/templates/pilot_in.xml's rsc_disk_bound; the two tiers' model sizes (node/setup/tiers.json).
BOUND, BIG_BYTES, STD_BYTES = 17.5e9, 14252845984, 13146393504


def test_a_host_with_the_model_gets_the_next_pilot(harness):
    # The case seen on a live host: 14.73 GB (BOINC's GB) left after the first pilot, the model on the host.
    avail = 14.73 * 1024 * MB
    assert harness(BOUND, avail, xml_doc(BIG, BIG_BYTES), f"{BIG}:{BIG_BYTES}:1") == ["RET 0 0", "RET 0 0"]
    # The stock check refused it: 17.5e9 is more than 14.73 GB.
    assert BOUND > avail


def test_a_host_without_the_model_still_needs_the_whole_bound(harness):
    avail = 14.73 * 1024 * MB
    out = harness(BOUND, avail, xml_doc(BIG, BIG_BYTES))
    assert out[0] == ("MSG AIs@home pilot needs %0.2fMB more disk space.  You currently have %0.2f MB available and "
                      "it needs %0.2f MB." % ((BOUND - avail) / MB, avail / MB, BOUND / MB))
    assert out[1] == "LOG 4 [aihome_disk] [HOST#42] [WU#7 pilot_wu] needs %.0f MB, %.0f MB available, 0 MB of its " \
                     "sticky files on the host" % (BOUND / MB, avail / MB)
    assert out[2] == "RET 102 %.0f" % (BOUND - avail)
    # Once a request: the second job refused in the same request adds the (deduplicated) message, no second line.
    assert [s for s in out if s.startswith("LOG")] == [out[1]] and out[-1].startswith("RET 102")


@pytest.mark.parametrize("model, nbytes", [(BIG, BIG_BYTES), (STD, STD_BYTES)])
def test_with_the_model_on_the_host_a_pilot_needs_the_rest_of_the_bound(harness, model, nbytes):
    rest = BOUND - nbytes
    assert harness(BOUND, rest + 1, xml_doc(model, nbytes), f"{model}:{nbytes}:1")[-1] == "RET 0 0"
    out = harness(BOUND, rest - 1e6, xml_doc(model, nbytes), f"{model}:{nbytes}:1")
    assert out[1] == "LOG 4 [aihome_disk] [HOST#42] [WU#7 pilot_wu] needs %.0f MB, %.0f MB available, %.0f MB of " \
                     "its sticky files on the host" % (rest / MB, (rest - 1e6) / MB, nbytes / MB)
    assert out[-1] == "RET 102 1000000"


@pytest.mark.parametrize("host_file", [
    f"{BIG}:{BIG_BYTES}:0",               # still downloading (FILE_NOT_PRESENT)
    f"{BIG}:{BIG_BYTES}:-120",            # a failed download
    f"{STD}:{STD_BYTES}:1",               # the other tier's model
    f"pilot_wu_credential:64:1",          # a file of the job that is not sticky
])
def test_only_the_jobs_sticky_files_present_on_the_host_count(harness, host_file):
    avail = 4e9
    out = harness(BOUND, avail, xml_doc(BIG, BIG_BYTES), host_file)
    assert out[-1] == "RET 102 %.0f" % (BOUND - avail)
    assert "0 MB of its sticky files on the host" in out[1]


def test_about_page_disk_figures_follow_the_work_unit_and_the_models():
    tiers_file, tmpl = REPO / "node" / "setup" / "tiers.json", REPO / "boinc" / "templates" / "pilot_in.xml"
    bound = float(re.search(r"<rsc_disk_bound>([^<]+)</rsc_disk_bound>", tmpl.read_text()).group(1))
    # The pilot tiers by name: the file also holds tiers no pilot runs (other model families), which the page does
    # not describe.
    by_name = {t["name"]: t for t in json.loads(tiers_file.read_text())["tiers"]}
    sizes = [by_name["standard"]["model"]["size"], by_name["big"]["model"]["size"]]
    about = (TEMPLATES / "about.php.j2").read_text()
    para = about.split("<p><b>Disk and download:</b>", 1)[1].split("</p>", 1)[0]
    gb = lambda x: f"{x / 1e9:.1f}"
    assert f"about {gb(sizes[1])} GB for the 24 GB tier, about {gb(sizes[0])} GB for the 16 GB tier" in para
    assert f"{bound / 1e9:g} GB" in para
    # Later tasks: the bound less the model on the host, the larger rest (the 16 GB tier's) rounded up.
    rest = max(bound - s for s in sizes)
    assert f"about {-(-rest // 0.5e9) * 0.5:g} GB" in para
