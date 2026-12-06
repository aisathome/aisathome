# SPDX-License-Identifier: Apache-2.0
"""The operator's command line for a project's claim order on a gateway: campaign priorities and task orders.

    python -m aisathome_harness.queuectl --gateway https://api.aisathome.org --project prove2me \\
        --key-file ~/.config/x/project.key --by agent-1 COMMAND ...

    list                                   every campaign priority record (and the class defaults)
    show CAMPAIGN                          one campaign's priority, record or not, and its queued tasks
    set CAMPAIGN PRIORITY [--class C]      PRIORITY: an integer from -1000 to 1000 (higher is claimed first), or
                                           trial / bench / probe (that class, at its default: 0, -100, -200), or
                                           default (the campaign's class's default)
    clear CAMPAIGN                         no record: its tasks rank as before priorities (0)
    order TASK ORDER                       an open task's order (lower is claimed first)

Every change takes `--by` (who: 1-64 letters, digits, '.', '_', '-') and an optional `--reason`; the gateway logs
both and the campaign's record keeps its last changes. The claim order: requeued first, then the campaign's
priority, then the task's order, then creation (gateway/tasks_priority.go). Prints the gateway's answer as JSON;
exit 0 on 2xx, 1 otherwise. Standard library only.
"""
from __future__ import annotations

import argparse
import json
import sys

from .queue import QueueClient

CLASSES = ("trial", "bench", "probe")


def run(argv: list[str] | None = None, client: QueueClient | None = None, out=sys.stdout) -> int:
    ap = argparse.ArgumentParser(prog="python -m aisathome_harness.queuectl", description=__doc__.split("\n\n")[0])
    ap.add_argument("--gateway", required=client is None, help="the gateway's URL")
    ap.add_argument("--project", required=client is None, help="the project's id")
    ap.add_argument("--key-file", required=client is None, help="the project's key file")
    ap.add_argument("--by", default="", help="who makes the change (required for set, clear, order)")
    ap.add_argument("--reason", default="", help="why (logged with the change)")
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("list", help="every campaign priority record")
    p = sub.add_parser("show", help="one campaign's priority")
    p.add_argument("campaign")
    p = sub.add_parser("set", help="set a campaign's priority")
    p.add_argument("campaign")
    p.add_argument("priority", help="an integer (higher first), trial, bench, probe, or default")
    p.add_argument("--class", dest="cls", choices=CLASSES, help="the campaign's class")
    p = sub.add_parser("clear", help="remove a campaign's priority record")
    p.add_argument("campaign")
    p = sub.add_parser("order", help="change an open task's order")
    p.add_argument("task")
    p.add_argument("order", type=int)
    a = ap.parse_args(argv)
    if a.cmd in ("set", "clear", "order") and not a.by:
        ap.error(f"{a.cmd} needs --by")
    c = client or QueueClient(a.gateway, a.key_file, a.project, user_agent="aisathome-harness-queuectl")
    if a.cmd == "list":
        reply = c.priorities()
    elif a.cmd == "show":
        reply = c.campaign_priority(a.campaign)
    elif a.cmd == "clear":
        reply = c.clear_campaign_priority(a.campaign, a.by, a.reason)
    elif a.cmd == "order":
        reply = c.set_order(a.task, a.order, a.by, a.reason)
    else:
        cls, prio, default = a.cls or "", None, False
        if a.priority in CLASSES:
            if cls and cls != a.priority:
                ap.error(f"set {a.priority} with --class {cls}: one class")
            cls, default = a.priority, True
        elif a.priority == "default":
            default = True
        else:
            try:
                prio = int(a.priority)
            except ValueError:
                ap.error(f"priority {a.priority!r}: an integer, {', '.join(CLASSES)} or default")
        reply = c.set_campaign_priority(a.campaign, a.by, priority=prio, cls=cls, reason=a.reason, class_default=default)
    print(json.dumps(reply.body, indent=1, ensure_ascii=False), file=out)
    return 0 if reply.ok else 1


if __name__ == "__main__":
    sys.exit(run())
