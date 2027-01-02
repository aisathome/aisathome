# SPDX-License-Identifier: Apache-2.0
"""The plan classes (files/plan_class_spec.xml) against the node's tiers (node/setup/tiers.json) and the apps
(templates/project.xml.j2)."""

import json
import re
import xml.etree.ElementTree as ET

from helpers import FILES, REPO, TEMPLATES

TIER_OF = {"cuda_std": "standard", "cuda_std_bw": "standard", "cuda_std_old": "standard", "amd_std": "standard",
           "cuda_big": "big", "cuda_big_bw": "big", "cuda_big_old": "big", "amd_big": "big",
           # The 12 GB classes, for the Muse family's pilot_muse_small (its other two apps use the big and std ones).
           "cuda_small": "muse-small", "cuda_small_bw": "muse-small", "cuda_small_old": "muse-small",
           "amd_small": "muse-small"}


def test_each_plan_class_admits_exactly_the_cards_of_its_tier():
    # MiB, as nvidia-smi and BOINC count: a lower minimum sends work units to cards the node refuses.
    tiers = {t["name"]: t for t in json.loads((REPO / "node" / "setup" / "tiers.json").read_text())["tiers"]}
    spec = ET.parse(FILES / "plan_class_spec.xml").getroot()
    got = {pc.findtext("name"): int(pc.findtext("min_gpu_ram_mb")) for pc in spec.iter("plan_class")}
    assert set(got) == set(TIER_OF), "a new plan class needs its tier here"
    for plan, tier in TIER_OF.items():
        assert got[plan] == tiers[tier]["min_total_mib"], (plan, got[plan])


def test_amd_classes_name_amd():
    # The scheduler takes an app version's GPU type from its plan class's name (plan_class_to_proc_type).
    spec = ET.parse(FILES / "plan_class_spec.xml").getroot()
    for pc in spec.iter("plan_class"):
        assert ("amd" in pc.findtext("name")) == (pc.findtext("gpu_type") != "nvidia")


def test_every_staging_app_has_its_production_app():
    # A work unit picks its app and an app version's job.xml names its gateway: staging and production never share
    # an app, and each staging app mirrors a production one.
    xml = re.sub(r"\{#.*?#\}", "", (TEMPLATES / "project.xml.j2").read_text(), flags=re.S)
    apps = [a.findtext("name") for a in ET.fromstring(xml).iter("app")]
    assert {"pilot", "pilot_std", "pilot_muse_big", "pilot_muse_std", "pilot_muse_small"} <= set(apps)
    assert len(apps) == len(set(apps))
    for app in apps:
        if app.endswith("_staging"):
            assert app.removesuffix("_staging") in apps, app
