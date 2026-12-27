<?php
// SPDX-License-Identifier: Apache-2.0
// Installed in the project's html/ops. The second half of the weekly spam report (a timer on the host; the first half
// is BOINC's delete_spammers.php --test): accounts with no credit that reach other people, with what they did. It only
// reads: SELECT queries, nothing else. Deleting stays a person's decision (delete_spammers.php without --test, or the
// ops pages). CLI only.
//
//   php spam_report_aihome.php [max rows, default 200]
//   php spam_report_aihome.php --counts      one line, "counts: <table>=<rows> ...": the report service takes it before
//                                            and after delete_spammers.php --test into spam-<date>.counts, which a
//                                            check compares (no account's text can reach that file)
//
// A candidate: total_credit 0 and at least one of: a post on the boards, a private message sent, a friend request
// sent, a team founded, a URL on the account, a profile, a ban from the boards. Listed newest first with its id, age,
// whether its address is validated, hosts, posts (and how many hold a link), messages and friend requests sent, team
// founded, URL, profile and ban. No email addresses: the id is enough to look the account up on the ops pages.
// Exits 1, with the reason, if the project is down or the database cannot be reached.

$cli_only = true;
require_once("../inc/boinc_db.inc");
require_once("../inc/util_ops.inc");

if (web_stopped()) {
    echo "the project is stopped (stop_web): no report\n";
    exit(1);
}
if (db_init_aux()) {
    echo "can't connect to the database: no report\n";
    exit(1);
}
$db = BoincDb::get();

if ($argc > 1 && $argv[1] === "--counts") {
    $out = [];
    foreach (["user", "team", "host", "thread", "post", "private_messages", "friend", "profile", "forum_preferences"] as $t) {
        $res = $db->do_query("select count(*) as n from DBNAME.$t");
        if (!$res) {
            echo "query failed: ".$db->base_error()."\n";
            exit(1);
        }
        $out[] = "$t=".(int)$res->fetch_object()->n;
    }
    echo "counts: ".implode(" ", $out)."\n";
    exit(0);
}
$max = ($argc > 1 && ctype_digit($argv[1])) ? (int)$argv[1] : 200;
$q = "select u.id, u.name, u.create_time, u.email_validated, u.url, u.has_profile,
        (select count(*) from DBNAME.host h where h.userid=u.id) as hosts,
        (select count(*) from DBNAME.post p where p.user=u.id) as posts,
        (select count(*) from DBNAME.post p where p.user=u.id and p.content like '%http%') as link_posts,
        (select count(*) from DBNAME.private_messages m where m.senderid=u.id) as pms,
        (select count(*) from DBNAME.friend f where f.user_src=u.id) as friend_reqs,
        (select count(*) from DBNAME.team t where t.userid=u.id) as teams,
        (select count(*) from DBNAME.forum_preferences fp where fp.userid=u.id and fp.banished_until>0) as banished
    from DBNAME.user u
    where u.total_credit=0
    having posts>0 or pms>0 or friend_reqs>0 or teams>0 or u.url<>'' or u.has_profile<>0 or banished>0
    order by u.create_time desc
    limit ".($max + 1);
$res = $db->do_query($q);
if (!$res) {
    echo "query failed: ".$db->base_error()."\n";
    exit(1);
}
$rows = [];
while ($r = $res->fetch_object()) {
    $rows[] = $r;
}
$more = count($rows) > $max;
$rows = array_slice($rows, 0, $max);

echo "AIs@home spam candidates (no credit, and posts, messages, friend requests, a team, a URL, a profile or a ban)\n";
echo "Made ".gmdate("Y-m-d H:i")." UTC; read-only, nothing was changed or deleted.\n";
echo "candidates: ".count($rows).($more ? " (more than $max; only the newest $max listed)" : "")."\n\n";
foreach ($rows as $r) {
    $age = floor((time() - $r->create_time) / 86400);
    printf("user %d \"%s\": %d days old, email %s, %d hosts, %d posts (%d with a link), %d messages, %d friend requests, %d teams founded%s%s%s\n",
        $r->id, $r->name, $age, $r->email_validated ? "validated" : "not validated", $r->hosts, $r->posts,
        $r->link_posts, $r->pms, $r->friend_reqs, $r->teams,
        (string)$r->url !== "" ? ", URL ".$r->url : "", $r->has_profile ? ", has a profile" : "",
        $r->banished ? ", banished from the boards" : "");
}
