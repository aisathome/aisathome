<?php
// SPDX-License-Identifier: Apache-2.0
// Installed as the project's html/user/host_notices_aihome.php. A notices feed
// for one computer (gui_urls.xml's third rss_feed, host_notices_aihome.php?hostid=<hostid/>&auth=<rss_auth/>, which
// the scheduler fills in for each host): one RSS item when the computer gets no AIs@home tasks for a reason the
// database shows (its system, its GPU's memory or generation, its processor's features, or too little free disk for a
// first task), none
// otherwise. The notice is html/project/gpu_notice_aihome.inc's, the same as on the computer's page. Two row lookups,
// the project's app versions (not deprecated; a few rows), the owner's row again only when a plan class has beta
// versions alone, and the host's results (by index) only when the disk is short.
//
// Auth as BOINC's html/user/notices.php: <rss_auth/> is "<userid>_<notify_rss_auth(user)>" (sched/sched_types.cpp
// get_rss_auth()), here for the host's owner, so a host id with another account's auth, or a wrong one, gets an XML
// error (-155), as an unknown host does. What the item says is on the computer's public page already, except the
// free disk space of a disk notice, which that page shows only to the owner, as stock BOINC does.
//
// Why a feed and not a scheduler message (msg_to_host, sched/handle_request.cpp handle_msgs_to_host()): the client
// clears a scheduler notice at its next scheduler reply that carries none (client/cs_scheduler.cpp,
// REMOVE_SCHEDULER_MSG), which is within 5 minutes here (next_rpc_delay 300). A feed item stays as long as the feed
// has it.
//
// How the client handles the items (client/cs_notice.cpp at the pinned 351ad42a1):
//   - it skips items whose pubDate is older than 30 days and drops notices older than that, so the pubDate is the
//     start of the current week (UTC, from the Unix epoch): never more than 7 days old, the same on every fetch;
//   - duplicates are told by title and description (same_text(), the description compared without digits); the guid
//     check is compiled out (#if 0). A repeated fetch in the same week is the same notice, shown once. Each new week
//     the newer pubDate replaces it, so the notice comes back once a week (as BOINC repeats a scheduler notice at most
//     weekly). The card and its memory, the processor or the system are in the title, so a different card is a
//     different notice; a disk notice whose numbers changed is the same notice (only digits differ) and keeps its
//     first numbers until the week turns;
//   - after each fetch it removes this feed's notices that the feed no longer has (unkeep()). A card upgrade that
//     passes: the next fetch (within poll_interval, 3600 s) has no item and the old notice goes. A changed card that is
//     still too small: the old one goes and the new one shows. A failed fetch (an XML error) leaves the notices as
//     they were;
//   - the guid (host id and a hash of the notice's summary: its kind and subject) is there for other readers of the
//     feed: it changes when what the item says changes.
// Title and description are HTML in BOINC Manager: escaped, then in CDATA (escaping leaves no "]]>").

require_once("../inc/util.inc");
require_once("../inc/boinc_db.inc");
require_once("../inc/notify.inc");
require_once("../project/gpu_notice_aihome.inc");

// A database that cannot be reached, or the project stopped (stop_web), is an XML error too (BoincDb::get()), not
// an HTML page: the client keeps its notices after an error, but would drop them after a page with no items.
$generating_xml = true;

$t = gmdate("D, d M Y H:i:s", time())." GMT";
header("Content-Type: application/xml; charset=utf-8");
header("Cache-Control: no-cache");
header("Last-Modified: $t");

$hostid = isset($_GET["hostid"]) && ctype_digit((string)$_GET["hostid"]) ? (int)$_GET["hostid"] : 0;
$auth = isset($_GET["auth"]) ? (string)$_GET["auth"] : "";
$host = $hostid > 0 ? BoincHost::lookup_id($hostid) : null;
$user = $host ? BoincUser::lookup_id($host->userid) : null;
if (!$user || !hash_equals($user->id."_".notify_rss_auth($user), $auth)) {
    xml_error(-155, "Invalid authenticator");
}

$n = aihome_gpu_notice($host);
$base = secure_url_base();
echo '<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0">
<channel>
<title>'.htmlspecialchars(PROJECT).' notices for this computer</title>
<link>'.htmlspecialchars($base).'</link>
<description>Why this computer gets no AIs@home tasks, when the project can tell</description>
<lastBuildDate>'.$t.'</lastBuildDate>
';
if ($n) {
    $week = 7 * 86400;
    echo '<item>
<title><![CDATA['.htmlspecialchars($n["title"]).']]></title>
<link>'.htmlspecialchars($base."about.php#requirements").'</link>
<guid>'.htmlspecialchars($base."_aihome_gpu_".$host->id."_".substr(md5($n["summary"]), 0, 12)).'</guid>
<description><![CDATA['.htmlspecialchars($n["text"]).']]></description>
<pubDate>'.gmdate("D, d M Y H:i:s", intdiv(time(), $week) * $week).' GMT</pubDate>
</item>
';
}
echo '</channel>
</rss>
';
