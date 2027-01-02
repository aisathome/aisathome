<?php
// SPDX-License-Identifier: Apache-2.0
// Installed as the project's html/project/gpu_notice_aihome.inc. Why a host gets
// no AIs@home tasks, when we can tell from the database: one notice, the same in the client's Notices tab (the
// per-host feed, html/user/host_notices_aihome.php) and on the computer's page (show_host() in html/inc/host.inc,
// which the deploy patches to call aihome_gpu_row(); the names are from when the GPU was the only reason).
//
// BOINC's scheduler (server 1.6.3) tells the volunteer only "got 0 new tasks" when no plan class fits: its "why no
// work" messages (sched/sched_send.cpp send_user_messages()) wait on the CPU request field, which a GPU-only request
// leaves at 0, and a plan-class failure has only a generic one anyway. So this says it.
//
// One reason per host, the first that applies, in this order:
//   1. "no_platform": host.os_name is macOS ("Darwin") or Android. The project's app versions are for 64-bit Linux
//      and Windows on x86_64 only (boinc/server/templates/project.xml.j2's platforms; a test keeps the two in step).
//      Other systems (Linux or Windows on ARM, ...) are not guessed at: nothing is said for them here.
//   2. "too_small" or "no_gpu": the GPU. This mirrors boinc/bridge/hosts.go (gpuOf, classifyGPU's
//      first two steps, integrated):
//      - a host's GPUs come from host.misc's JSON "gpus" (type, model, count, ram_mb), or, when misc is not JSON (a
//        record from before server 1.6.3 wrote it), from serialnum ("[CUDA|name|count|memMB|driver|...]",
//        "[CAL|name|count|memMB|...]"). Unlike the bridge's gpuOf, misc without "gpus" means no GPU: the pinned
//        scheduler writes misc on every request and no longer updates serialnum, so a GPU that left the host would
//        otherwise still count from the stale serialnum;
//      - the plan classes come from the project's plan_class_spec.xml, read where the scheduler reads it, so the
//        numbers here are always the scheduler's: min_gpu_ram_mb (MiB) per gpu_type, "nvidia" and "amd" (or
//        BOINC's "ati"), and each class's cpu_feature list;
//      - of those, only the classes the host may get an app version of count (aihome_usable_classes()): one that
//        is not deprecated, and released, or beta when the host's owner runs test applications (project preferences'
//        allow_beta_work, as the scheduler reads it: sched/sched_version.cpp skips a beta version otherwise). A class
//        with no such version sends the host nothing, so it must not silence the notice: the 12 GB classes
//        (cuda_small, amd_small) have beta app versions only, and a 12 GB card whose owner does not run test
//        applications is still told it needs 16 GB. One query of app_version per request; the user's row only when a
//        class has beta versions alone. Without BOINC's database (BoincAppVersion not loaded) every class counts;
//      - AMD integrated graphics (a "Radeon" name that is not "Radeon RX / PRO / VII", or one with "Graphics" in it,
//        as the code's node/setup DiscreteAMD) report the machine's RAM, so they count as no GPU;
//      - when no NVIDIA or AMD card has enough memory for one of its type's plan classes: "too_small" when there is
//        such a card (the one with the most memory is named, with its own type's smallest minimum), "no_gpu" when
//        there is none (integrated graphics only, Intel or Apple, no GPU; the smallest minimum of all types).
//   3. "gpu_generation": the host's NVIDIA card has enough memory, but its compute capability is outside every NVIDIA
//      plan class its memory meets (min_nvidia_compcap and max_nvidia_compcap, major*100+minor), and no AMD card of
//      the host fits a class. The database has no compute capability (host.misc carries each GPU type's model,
//      count, memory and driver only), so it is judged from the card's name with aihome_nvidia_compcap()'s table,
//      as the bridge does (boinc/bridge/hosts.go namedCC, the same rows). The table lists only cards
//      that are not an RTX 30, 40 or 50; a name it does not know says nothing, so such a card never gets this notice.
//      The bounds are the plan classes' own: cuda_big_old and cuda_std_old take compute capability 7.0 to 8.0, so a
//      V100, a TITAN RTX or an A100 with enough memory gets no notice here, and a card below 7.0 or above 8.0 (a
//      P40, an H100) still does. The app versions count by plan class, not by system: such a card gets nothing
//      here also while its class has an app version for the other system only. (AIHOME_NVIDIA_SERIES, the sentence that
//      names what works, is written by hand; a test holds it to the plan classes.) The client reports one
//      card per GPU type, the one with the highest compute capability (client/gpu_nvidia.cpp nvidia_compare()), and
//      by default uses only that one, as the scheduler sees only that one: a host with a supported and an older
//      NVIDIA card reports the supported one and gets nothing here.
//   4. "no_cpu": every plan class whose memory the host's cards meet needs a CPU feature the host lacks, matched as
//      the scheduler does (sched/plan_class_spec.cpp at 351ad42a1, "CPU features"): " " + p_features + " ", plus
//      the part of p_model after its last "[" up to "]", lower-cased, must contain " " + feature + " " (so
//      "avx512_vbmi2" is not "bmi2"). The missing features and the processor (p_model without its bracketed part)
//      are named; "Tasks for AMD GPUs do not need it" only when the other type's classes ask for none of them.
//      The pinned server keeps no CPU features in the database (HOST.p_features is parsed from the request,
//      sched/sched_types.cpp, but db/boinc_db.cpp never writes it), so this reads host.misc's JSON "p_features",
//      which a scheduler patch has to write; until one does, and for any host without them, nothing is said.
//   5. "no_disk": host.d_free (bytes free on the disk BOINC uses) minus the scheduler's floor, config.xml's
//      default_disk_min_free_gb (GiB, BOINC's GIGA; 1 when config.xml does not set it), is less than a first task's
//      need, the pilot work unit's rsc_disk_bound (templates/pilot_in, the bridge's template). The scheduler takes
//      the larger of that floor and the volunteer's own minimum, and the smaller of what all the disk preferences
//      allow (sched/sched_send.cpp max_allowable_disk()), so this one is certain whatever the preferences say. Only
//      for a host that was never sent a task (no result row with its hostid; every app of this project is a pilot
//      app, and a later task may reuse the model already on the host). The disk preferences themselves (they may
//      be local to the client) are not modelled. The query (result's index (hostid, id desc)) runs only when the
//      disk is short. On the computer's page only its owner sees this one (aihome_gpu_row()).
// A card with enough memory, of a generation the table does not rule out, and a CPU that has the features (or unknown
// features) and room on the disk gets nothing here, also when it fails for another reason (the driver, a compute
// capability the name does not show): out of scope. When a file a reason
// needs cannot be read, that reason says nothing: no notice rather than a wrong one. Plain text: the callers escape.

// The plan classes' GPU types, memory minimums, CPU features and NVIDIA compute capability bounds (0: no bound):
// [["name" => string, "type" => "nvidia"|"amd", "min_ram_mb" => float, "features" => [string, ...], "min_cc" => int, "max_cc" => int], ...].
function aihome_gpu_classes($path = null) {
    static $cache = [];
    if ($path === null) {
        $path = project_dir()."/plan_class_spec.xml";
    }
    if (array_key_exists($path, $cache)) {
        return $cache[$path];
    }
    $out = [];
    $x = is_readable($path) ? @simplexml_load_file($path) : false;
    if ($x !== false) {
        foreach ($x->plan_class as $c) {
            $t = strtolower(trim((string)$c->gpu_type));
            if ($t === "ati") {
                $t = "amd";
            }
            if ($t === "nvidia" || $t === "amd") {
                $features = [];
                foreach ($c->cpu_feature as $f) {
                    $features[] = trim((string)$f);
                }
                $out[] = ["name" => trim((string)$c->name), "type" => $t, "min_ram_mb" => (float)trim((string)$c->min_gpu_ram_mb), "features" => $features,
                          "min_cc" => $t === "nvidia" ? (int)trim((string)$c->min_nvidia_compcap) : 0,
                          "max_cc" => $t === "nvidia" ? (int)trim((string)$c->max_nvidia_compcap) : 0];
            }
        }
    }
    return $cache[$path] = $out;
}

// The plan classes' app versions that are not deprecated: [plan_class => true when one is released, false when all
// are beta], or null when the database cannot be asked (the helper loaded without BOINC's boinc_db.inc). A failed
// query is BOINC's error_page() (an XML error in the feed).
function aihome_class_versions() {
    static $done = false, $out = null;
    if ($done) {
        return $out;
    }
    $done = true;
    if (!class_exists("BoincAppVersion")) {
        return $out = null;
    }
    $rows = BoincAppVersion::enum("deprecated=0");
    if (!is_array($rows)) {
        return $out = null;   // a failed query: as without the database, not as no versions (which says nothing)
    }
    $out = [];
    foreach ($rows as $av) {
        $pc = (string)$av->plan_class;
        $out[$pc] = ($out[$pc] ?? false) || !(int)$av->beta;
    }
    return $out;
}

// The project preferences of the host's venue, as the scheduler takes them (lib/parse.cpp extract_venue()): the
// <venue name="..."> section of the host's venue when there is one, else the preferences without any venue section.
function aihome_venue_prefs($prefs, $venue) {
    $venue = (string)$venue;
    $open = "<venue name=\"$venue\">";
    $p = $venue !== "" ? strpos($prefs, $open) : false;
    if ($p !== false) {
        $rest = substr($prefs, $p + strlen($open));
        $e = strpos($rest, "</venue");
        return $e === false ? $rest : substr($rest, 0, $e);
    }
    return preg_replace('#<venue.*?</venue>#s', '', $prefs);
}

// Whether the host's owner runs test applications on this host: allow_beta_work in the preferences of the host's
// venue, as the scheduler parses it (sched/sched_types.cpp PROJECT_PREFS::parse, parse_bool: <allow_beta_work/> or a
// number other than 0). False when the owner cannot be found.
function aihome_allows_beta($host) {
    if (!class_exists("BoincUser") || !isset($host->userid)) {
        return false;
    }
    $u = BoincUser::lookup_id((int)$host->userid);
    $prefs = $u ? aihome_venue_prefs((string)($u->project_prefs ?? ""), $host->venue ?? "") : "";
    return (bool)preg_match('#<allow_beta_work\s*/>|<allow_beta_work>\s*-?0*[1-9]#', $prefs);
}

// $classes without those the host may get no app version of (the header, "of those"). $versions and $beta are for
// tests; by default they come from the database.
function aihome_usable_classes($classes, $host, $versions = null, $beta = null) {
    $versions = $versions ?? aihome_class_versions();
    if ($versions === null) {
        return $classes;
    }
    $need_beta = false;
    foreach ($classes as $c) {
        $need_beta = $need_beta || (isset($versions[$c["name"]]) && !$versions[$c["name"]]);
    }
    if ($need_beta && $beta === null) {
        $beta = aihome_allows_beta($host);
    }
    return array_values(array_filter($classes, function ($c) use ($versions, $beta) {
        return isset($versions[$c["name"]]) && ($versions[$c["name"]] || $beta);
    }));
}

// What a first task needs on the disk: ["bound" => rsc_disk_bound in bytes, "min_free_gb" => the scheduler's floor
// in GiB], or null when the template or config.xml cannot be read or has no bound.
function aihome_disk_need($template = null, $config = null) {
    static $cache = [];
    $template = $template ?? project_dir()."/templates/pilot_in";
    $config = $config ?? project_dir()."/config.xml";
    $key = "$template\n$config";
    if (array_key_exists($key, $cache)) {
        return $cache[$key];
    }
    $t = is_readable($template) ? @simplexml_load_file($template) : false;
    $c = is_readable($config) ? @simplexml_load_file($config) : false;
    $bound = $t !== false && isset($t->workunit->rsc_disk_bound) ? (float)trim((string)$t->workunit->rsc_disk_bound) : 0;
    if ($c === false || $bound <= 0) {
        return $cache[$key] = null;
    }
    // sched/sched_config.cpp: 1 unless config.xml sets it.
    $min = isset($c->config->default_disk_min_free_gb) ? (float)trim((string)$c->config->default_disk_min_free_gb) : 1.0;
    return $cache[$key] = ["bound" => $bound, "min_free_gb" => $min];
}

// Whether the host was ever sent a task: true, false, or null when the database cannot be asked (the helper loaded
// without BOINC's boinc_db.inc). A failed query is BOINC's error_page() (an XML error in the feed).
function aihome_host_had_task($host) {
    if (!class_exists("BoincResult") || !isset($host->id)) {
        return null;
    }
    return BoincResult::count("hostid=".(int)$host->id) > 0;
}

// The host's GPUs by type ("nvidia", "amd", "intel", "apple", ...): ["model" => string, "ram_mb" => int]. BOINC
// reports the best card of a type and how many there are; a type with count 0 is left out.
function aihome_host_gpus($misc, $serialnum) {
    $m = json_decode((string)$misc, true);
    if (is_array($m)) {
        $out = [];
        foreach (is_array($m["gpus"] ?? null) ? $m["gpus"] : [] as $g) {
            if (!is_array($g) || !isset($g["type"]) || (int)($g["count"] ?? 0) <= 0) {
                continue;
            }
            $t = (string)$g["type"];
            if (!isset($out[$t])) {
                $out[$t] = ["model" => trim((string)($g["model"] ?? "")), "ram_mb" => (int)($g["ram_mb"] ?? 0)];
            }
        }
        return $out;
    }
    $out = [];
    $serial = ["nvidia" => '/\[CUDA\|([^|\]]*)\|(\d+)\|(\d+)MB\|(\d+)/', "amd" => '/\[CAL\|([^|\]]*)\|(\d+)\|(\d+)MB\|([^|\]]*)/'];
    foreach ($serial as $t => $re) {
        if (preg_match($re, (string)$serialnum, $g) && (int)$g[2] > 0) {
            $out[$t] = ["model" => trim($g[1]), "ram_mb" => (int)$g[3]];
        }
    }
    return $out;
}

// The host's CPU features as the scheduler matches them (" feature feature ... "), or null when none are recorded.
function aihome_cpu_words($host) {
    $m = json_decode((string)($host->misc ?? ""), true);
    $features = is_array($m) && is_string($m["p_features"] ?? null) ? $m["p_features"] : "";
    if (trim($features) === "") {
        return null;
    }
    $buf = " $features ";
    $model = (string)($host->p_model ?? "");
    $p = strrpos($model, "[");
    if ($p !== false) {
        $b = " ".substr($model, $p + 1);
        $e = strpos($b, "]");
        $buf .= ($e === false ? $b : substr($b, 0, $e))." ";
    }
    return strtolower($buf);
}

// The processor as the volunteer knows it: p_model without BOINC's bracketed part ("[Family 6 Model 62 ...]").
function aihome_cpu_name($p_model) {
    $p = strpos((string)$p_model, "[");
    return trim($p === false ? (string)$p_model : substr($p_model, 0, $p));
}

// The system the host runs, when the project has no app version for it; null otherwise (also when unsure).
function aihome_unsupported_os($os_name) {
    if (strpos((string)$os_name, "Darwin") !== false) {
        return "macOS";
    }
    if (stripos((string)$os_name, "Android") !== false) {
        return "Android";
    }
    return null;
}

// An AMD name that is integrated graphics' (node/setup DiscreteAMD, bridge integrated()). A name it does
// not know ("gfx1201") counts as a card.
function aihome_integrated_amd($model) {
    $discrete = preg_match('/\bradeon\b.*\b(RX|PRO|VII)\b/i', $model) && !preg_match('/\bgraphics\b/i', $model);
    return stripos($model, "radeon") !== false && !$discrete;
}

// The NVIDIA cards the "gpu_generation" notice names as running tasks: the generations that have served (8.6 to 8.9:
// RTX 30 and 40; 12.0: RTX 50). The plan classes also take compute capability 7.0 to 8.0 (cuda_big_old,
// cuda_std_old), which the sentence leaves out: no such card has run a task, and the cards that still get the notice
// (below 7.0, 9.0 and above) are not among them, so it stays true for them. Change it with plan_class_spec.xml's
// min_nvidia_compcap and max_nvidia_compcap; boinc/server/tests/test_gpu_notice.py fails when the bounds change.
const AIHOME_NVIDIA_SERIES = "RTX 30, 40 and 50 series";

// The compute capability (major*100+minor, as plan_class_spec.xml counts it) of an NVIDIA card known by its name
// not to be an RTX 30, 40 or 50 (boinc/bridge/hosts.go namedCC), or null for every other name: RTX 30,
// 40 and 50, their workstation and data-centre siblings (RTX A, A10, A40, L4, L40, "Ada", "Blackwell"), and any name
// not listed.
// Null means "do not know", and nothing is said. Each row: a pattern on the model as BOINC reports it, and the
// compute capability of the cards it matches (the highest, where a pattern covers several). The first match counts.
// To change the rule, change a row; a card whose compute capability the plan classes cover needs no change here.
// Names as nvidia-smi and BOINC show them: "Tesla V100-SXM2-32GB", "Tesla V100S-PCIE-32GB", "Quadro GV100",
// "NVIDIA TITAN RTX", "Quadro RTX 6000", "NVIDIA GeForce RTX 2080 Ti", "Tesla T4", "NVIDIA A100-SXM4-40GB",
// "NVIDIA H100 80GB HBM3", "Tesla P40", "Quadro P6000", "Tesla M40 24GB".
function aihome_nvidia_compcap($model) {
    // "NVIDIA RTX 2000 Ada Generation" and "NVIDIA RTX 5000 Ada Generation" are 8.9, RTX PRO Blackwell cards 12.0.
    if (preg_match('/\b(Ada|Blackwell)\b/i', $model)) {
        return null;
    }
    $table = [
        ['/\b(B100|B200|B300|GB200|GB300)\b/i', 1000],               // Blackwell data-centre
        ['/\b(H100|H200|H800|GH200)\b/i', 900],                      // Hopper
        ['/\b(A100|A30|A800)\b/i', 800],                             // Ampere data-centre (A10 and A40 are 8.6)
        ['/\b(TITAN RTX|Quadro RTX|RTX 20[6-8]0|T4)\b/i', 705],      // Turing
        ['/\b(G?V100S?|TITAN V)\b/i', 700],                          // Volta
        ['/\bG?P100\b/i', 600],                                      // Pascal: Tesla P100, Quadro GP100
        ['/\b(P40|Quadro P[0-9]+|Tesla P[0-9]+)\b/i', 601],          // Pascal
        ['/\bGTX\b/i', 705],                                         // GTX 16 is 7.5, the others lower
        ['/\b(Quadro [KM][0-9]+|Tesla [KM][0-9]+)\b/i', 502],        // Maxwell and Kepler
    ];
    foreach ($table as $row) {
        if (preg_match($row[0], $model)) {
            return $row[1];
        }
    }
    return null;
}

// Whether compute capability $cc (null: not known) is outside plan class $c's bounds.
function aihome_cc_outside($cc, $c) {
    return $cc !== null && (($c["min_cc"] > 0 && $cc < $c["min_cc"]) || ($c["max_cc"] > 0 && $cc > $c["max_cc"]));
}

// MiB as the volunteer reads a card's size: whole GB (GiB, as BOINC and the vendors count), MB below 1 GB.
function aihome_gpu_size($mib) {
    return $mib >= 512 ? sprintf("%d GB", round($mib / 1024)) : sprintf("%d MB", $mib);
}

// "A", "A and B", "A, B and C".
function aihome_and($words) {
    $last = array_pop($words);
    return $words ? implode(", ", $words)." and $last" : $last;
}

// Bytes as GB (10^9, as the about page counts disk), one decimal, rounded down ($up: up), no ".0".
function aihome_disk_gb($bytes, $up = false) {
    $x = sprintf("%.1f", ($up ? ceil($bytes / 1e8) : floor($bytes / 1e8)) / 10);
    return substr($x, -2) === ".0" ? substr($x, 0, -2) : $x;
}

// The notice for $host (a host row: os_name, p_model, d_free, misc, serialnum, id), or null when there is nothing
// to say. ["kind" => "no_platform"|"too_small"|"no_gpu"|"gpu_generation"|"no_cpu"|"no_disk", "title" => ...,
// "text" => ..., "summary" => ...]; summary names what the text is about (the kind and its subject: the system, the
// card and its memory, the card of another generation, the processor and the missing features, the disk's numbers),
// for the feed's guid. $classes, $disk and
// $had_task (a function of the host) are for tests; by default they come from the project's files and database.
function aihome_gpu_notice($host, $classes = null, $disk = null, $had_task = null) {
    $others = "Your other BOINC projects are not affected.";
    $os = aihome_unsupported_os($host->os_name ?? "");
    if ($os !== null) {
        return ["kind" => "no_platform", "title" => "No AIs@home tasks for $os",
                "text" => "AIs@home has tasks only for 64-bit Windows and Linux on Intel or AMD processors. This"
                          ." computer runs $os, so it gets no AIs@home tasks. $others",
                "summary" => "no_platform|$os"];
    }
    if ($classes === null) {
        $classes = aihome_gpu_classes();
    }
    if ($classes) {
        $classes = aihome_usable_classes($classes, $host);
    }
    if (!$classes) {
        return null;
    }
    $need = [];   // the smallest minimum per type, MiB
    foreach ($classes as $c) {
        $need[$c["type"]] = min($need[$c["type"]] ?? INF, $c["min_ram_mb"]);
    }
    $types = $need;
    $gpus = aihome_host_gpus($host->misc ?? "", $host->serialnum ?? "");
    $small = null;
    $fit = [];    // the plan classes whose memory one of the host's cards meets
    foreach (["nvidia", "amd"] as $t) {
        if (empty($types[$t]) || !isset($gpus[$t])) {
            continue;
        }
        $g = $gpus[$t];
        if ($t === "amd" && aihome_integrated_amd($g["model"])) {
            continue;
        }
        foreach ($classes as $c) {
            if ($c["type"] === $t && $g["ram_mb"] >= $c["min_ram_mb"]) {
                $fit[] = $c;
            }
        }
        if ($small === null || $g["ram_mb"] > $small["ram_mb"]) {
            $small = $g + ["type" => $t];
        }
    }
    if (!$fit) {
        // The requirement as the volunteer reads it: 15500 MiB is "16 GB" (a card that shows 16 GB, 15,872 MiB or
        // more, always passes it).
        $vendors = !empty($types["nvidia"]) && !empty($types["amd"]) ? "NVIDIA, or AMD through Vulkan"
            : (!empty($types["nvidia"]) ? "NVIDIA" : "AMD through Vulkan");
        $lead = sprintf("AIs@home needs a GPU with at least %d GB of memory (%s).",
                        ceil(($small === null ? min($need) : $need[$small["type"]]) / 1024), $vendors);
        if ($small === null) {
            return ["kind" => "no_gpu", "title" => "No AIs@home tasks for this computer",
                    "text" => "$lead This computer reports no such GPU, so it gets no AIs@home tasks. $others",
                    "summary" => "no_gpu"];
        }
        $name = $small["model"] !== "" ? $small["model"] : ($small["type"] === "nvidia" ? "an NVIDIA GPU" : "an AMD GPU");
        $card = $small["ram_mb"] > 0 ? sprintf("%s with %s", $name, aihome_gpu_size($small["ram_mb"])) : $name;
        $title = $small["ram_mb"] > 0 ? sprintf("No AIs@home tasks for %s (%s)", $name, aihome_gpu_size($small["ram_mb"]))
            : "No AIs@home tasks for $name";
        return ["kind" => "too_small", "title" => $title,
                "text" => "$lead This computer reports $card, so it gets no AIs@home tasks. $others",
                "summary" => "too_small|".$small["type"]."|".$small["model"]."|".$small["ram_mb"]];
    }
    // The generation: drop the NVIDIA classes whose compute capability bounds the card is known to be outside. An AMD
    // card that fits keeps its classes, so such a host gets nothing here.
    $cc = isset($gpus["nvidia"]) ? aihome_nvidia_compcap($gpus["nvidia"]["model"]) : null;
    $fit = array_values(array_filter($fit, function ($c) use ($cc) {
        return $c["type"] !== "nvidia" || !aihome_cc_outside($cc, $c);
    }));
    if (!$fit) {
        $name = $gpus["nvidia"]["model"];
        $works = "NVIDIA cards of the ".AIHOME_NVIDIA_SERIES.(!empty($types["amd"]) ? ", or on AMD cards through Vulkan" : "");
        return ["kind" => "gpu_generation", "title" => "No AIs@home tasks for $name",
                "text" => "AIs@home tasks run on $works. This computer reports $name, an NVIDIA card of another"
                          ." generation, so it gets no AIs@home tasks. $others",
                "summary" => "gpu_generation|$name"];
    }
    $words = aihome_cpu_words($host);
    if ($words !== null) {
        $missing = [];
        $failed = [];   // the types whose fitting classes all lack a feature
        $ok = false;
        foreach ($fit as $c) {
            $lacks = array_values(array_filter($c["features"], function ($f) use ($words) {
                return strpos($words, " $f ") === false;
            }));
            if (!$lacks) {
                $ok = true;
                break;
            }
            $missing = array_values(array_unique(array_merge($missing, $lacks)));
            $failed[$c["type"]] = true;
        }
        if (!$ok) {
            $label = ["nvidia" => "NVIDIA GPUs", "amd" => "AMD GPUs"];
            $named = aihome_and(array_map("strtoupper", $missing));
            $it = count($missing) > 1 ? "them" : "it";
            $for = count($failed) === 1 ? " for ".$label[array_key_first($failed)] : "";
            $text = "AIs@home tasks$for need a processor with $named.";
            $cpu = aihome_cpu_name($host->p_model ?? "");
            $text .= $cpu !== "" ? " This computer reports $cpu, which lacks $it, so it gets no AIs@home tasks."
                : " This computer's processor lacks $it, so it gets no AIs@home tasks.";
            foreach ($label as $t => $l) {
                $theirs = array_filter($classes, function ($c) use ($t) { return $c["type"] === $t; });
                if (isset($failed[$t]) || !$theirs) {
                    continue;
                }
                $asks = false;
                foreach ($theirs as $c) {
                    $asks = $asks || array_intersect($c["features"], $missing);
                }
                if (!$asks) {
                    $text .= " Tasks for $l do not need $it.";
                }
            }
            return ["kind" => "no_cpu",
                    "title" => $cpu !== "" ? "No AIs@home tasks for $cpu" : "No AIs@home tasks for this processor",
                    "text" => "$text $others",
                    "summary" => "no_cpu|".implode(",", array_keys($failed))."|".implode(",", $missing)."|$cpu"];
        }
    }
    $free = (float)($host->d_free ?? 0);
    if ($free < 0 || ($free == 0 && (float)($host->d_total ?? 0) <= 0)) {
        return null;   // not reported (a full disk reports d_free 0 with its d_total)
    }
    if ($disk === null) {
        $disk = aihome_disk_need();
    }
    if (!$disk || $free - $disk["min_free_gb"] * 1024 * 1024 * 1024 >= $disk["bound"]) {
        return null;
    }
    $had = $had_task === null ? aihome_host_had_task($host) : $had_task($host);
    if ($had !== false) {
        return null;
    }
    $bound = aihome_disk_gb($disk["bound"], true);
    $has = aihome_disk_gb($free);
    // The floor is GiB (BOINC's GIGA); shown, like the rest, in GB, rounded up: 1 GiB is "1.1 GB".
    $floor = $disk["min_free_gb"] > 0
        ? sprintf(", and BOINC leaves at least %s GB free", aihome_disk_gb($disk["min_free_gb"] * 1024 * 1024 * 1024, true)) : "";
    return ["kind" => "no_disk", "title" => "No AIs@home tasks for this computer",
            "text" => "A first AIs@home task needs $bound GB of disk space$floor. This computer reports $has GB free on"
                      ." the disk BOINC uses, so it gets no AIs@home tasks. $others",
            "summary" => "no_disk|$bound|".$disk["min_free_gb"]."|$has"];
}

// The row on the computer's page, after "Coprocessors" (show_host() in html/inc/host.inc, patched by the deploy). The
// page is public; the disk notice names the free disk space, which stock show_host() shows only to the computer's
// owner (show_host_detail.php's get_logged_in_user() check), so it is shown only to the owner too.
function aihome_gpu_row($host) {
    $n = aihome_gpu_notice($host);
    if ($n && $n["kind"] === "no_disk") {
        $viewer = function_exists("get_logged_in_user") ? get_logged_in_user(false) : null;
        if (!$viewer || $viewer->id != $host->userid) {
            return;
        }
    }
    if ($n) {
        row2("AIs@home tasks", htmlspecialchars($n["text"]));
    }
}
