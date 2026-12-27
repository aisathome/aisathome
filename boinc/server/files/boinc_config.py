#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Set our values in the BOINC project's config.xml, idempotently (run by the deploy on the host).

    boinc_config.py CONFIG_XML SETTINGS_JSON [--check]

SETTINGS_JSON is {"config": {tag: value, ...}, "daemons": [cmd, ...], "tasks_disabled": {cmd_prefix: 0|1},
"tasks_period": {cmd_prefix: period}}.
- config: each tag under <config> is set to its value (created when missing). A value of None
  removes the tag. Booleans that BOINC reads as present/absent tags are written as 0/1, which
  BOINC's parser also accepts (parse_bool).
- daemons: each command is present once under <daemons> (never removed: daemons the stock
  project has stay). An entry is a command, or {"cmd": ..., "output": ..., "pid_file": ...}: BOINC's
  bin/start names a daemon's log and pid file after its program, so a second daemon of the same
  program (an assimilator per app) needs its own, or it never starts ("already running").
- tasks_disabled: the <disabled> flag of each task whose <cmd> starts with the prefix.
- tasks_period: its <period>, as bin/start reads it ("1 hour").

Prints "changed" or "unchanged"; with --check it changes nothing. Standard library only (the
host's python3). The file keeps its owner and mode (written in place).
"""
import json
import sys
import xml.etree.ElementTree as ET


def text(v):
    if isinstance(v, bool):
        return "1" if v else "0"
    return str(v)


def main(argv):
    if len(argv) < 3:
        sys.exit(__doc__)
    path, settings, check = argv[1], json.loads(open(argv[2]).read()), "--check" in argv[3:]
    tree = ET.parse(path)
    root = tree.getroot()
    cfg = root.find("config")
    if cfg is None:
        sys.exit(f"{path}: no <config> element")
    changed = []
    for tag, value in settings.get("config", {}).items():
        el = cfg.find(tag)
        if value is None:
            if el is not None:
                cfg.remove(el)
                changed.append(f"-{tag}")
            continue
        if el is None:
            el = ET.SubElement(cfg, tag)
            el.text = text(value)
            changed.append(f"+{tag}")
        elif (el.text or "").strip() != text(value):
            el.text = text(value)
            changed.append(f"~{tag}")
    daemons = root.find("daemons")
    if daemons is None:
        daemons = ET.SubElement(root, "daemons")
    have = {(d.findtext("cmd") or "").strip(): d for d in daemons.findall("daemon")}
    for entry in settings.get("daemons", []):
        if isinstance(entry, str):
            entry = {"cmd": entry}
        cmd = entry["cmd"]
        d = have.get(cmd)
        if d is None:
            d = ET.SubElement(daemons, "daemon")
            ET.SubElement(d, "cmd").text = cmd
            have[cmd] = d
            changed.append(f"+daemon {cmd.split()[0]}")
        for tag in ("output", "pid_file"):
            if tag in entry:
                el = d.find(tag)
                if el is None:
                    el = ET.SubElement(d, tag)
                if (el.text or "").strip() != entry[tag]:
                    el.text = entry[tag]
                    changed.append(f"~daemon {cmd.split()[0]} {tag}")
    tasks = root.find("tasks")
    for key, tag in (("tasks_disabled", "disabled"), ("tasks_period", "period")):
        for prefix, value in settings.get(key, {}).items():
            for t in (tasks.findall("task") if tasks is not None else []):
                if (t.findtext("cmd") or "").strip().startswith(prefix):
                    el = t.find(tag)
                    if el is None:
                        el = ET.SubElement(t, tag)
                    if (el.text or "").strip() != text(value):
                        el.text = text(value)
                        changed.append(f"~task {prefix}" + (" period" if tag == "period" else ""))
    if changed and not check:
        ET.indent(tree, space="    ")
        with open(path, "r+b") as f:  # in place: keeps owner and mode
            f.truncate(0)
            tree.write(f, encoding="utf-8", xml_declaration=False)
            f.write(b"\n")
    print(("changed: " + ", ".join(changed)) if changed else "unchanged")


if __name__ == "__main__":
    main(sys.argv)
