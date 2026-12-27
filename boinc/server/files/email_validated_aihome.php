<?php
// SPDX-License-Identifier: Apache-2.0
// Installed in the project's html/ops and run there by every deploy, as the project's user: marks
// accounts the bridge made before this check existed as having a validated email address, so that they can post and
// send messages with VALIDATE_EMAIL_TO_POST on (project.inc). The person behind each one signed in on aisathome.org
// (GitHub, Google or an emailed code), which is the check this stands in for. Accounts the bridge makes from now on are
// validated when it makes them (aihome_rpc_screen_name()). Two kinds, never one whose address changed later
// (email_addr_change_time 0; edit_email_action.php sets it):
//   1. the bridge's made-up addresses, b<20 hex digits>@<drop domain> (gateway/connector_requests.go until commit b71d8ed),
//      on accounts made before <made-up cut-off>, when the bridge stopped making them. They take no mail
//      (make_php_mailer() drops it), so BOINC's validation link could never arrive. Nobody else can give such an
//      address: project.inc bans the domain outside the compose network.
//   2. accounts made by the account RPC with consent source "aisathome.org" (the bridge) between <bridge from> and
//      <bridge before>: the invitation-only days, when only the bridge (and the few who had the code) could use the
//      RPC. A made-up address any time before <bridge before>; another address only from <bridge from>, since when
//      the bridge sends the person's verified address (gateway commit b71d8ed).
// Idempotent; prints "changed: N accounts" or "unchanged". Exits 1, with the reason, if the project is down or the
// database cannot be reached (BOINC's db_init() would print a page and exit 0). CLI only.
//
//   php email_validated_aihome.php <drop domain> <made-up cut-off> <bridge from> <bridge before>   (Unix times)

$cli_only = true;
require_once("../inc/boinc_db.inc");
require_once("../inc/util_ops.inc");

if ($argc != 5 || !preg_match('/^[a-z0-9.-]+\.[a-z]{2,}$/', $argv[1])
    || !ctype_digit($argv[2]) || !ctype_digit($argv[3]) || !ctype_digit($argv[4])) {
    echo "usage: php email_validated_aihome.php <drop domain> <made-up cut-off> <bridge from> <bridge before>\n";
    exit(2);
}
$domain = $argv[1];
$madeup_before = (int)$argv[2];
$bridge_from = (int)$argv[3];
$bridge_before = (int)$argv[4];

if (web_stopped()) {
    echo "the project is stopped (stop_web): nothing done\n";
    exit(1);
}
if (db_init_aux()) {
    echo "can't connect to the database: nothing done\n";
    exit(1);
}
$db = BoincDb::get();
// "b" and 20 hex digits at the domain, its dots literal ([.] keeps backslashes out of the SQL string).
$madeup = sprintf("u.email_addr regexp '^b[0-9a-f]{20}@%s$'", str_replace(".", "[.]", BoincDb::escape_string($domain)));
$where = "u.email_validated=0 and u.email_addr_change_time=0 and (
        ($madeup and u.create_time < $madeup_before)
        or (u.create_time < $bridge_before
            and ($madeup or u.create_time >= $bridge_from)
            and exists (select 1 from DBNAME.consent c join DBNAME.consent_type t on t.id=c.consent_type_id
                        where c.userid=u.id and t.shortname='ENROLL' and c.consent_flag=1 and c.source='aisathome.org'))
    )";
$res = $db->do_query("select count(*) as n from DBNAME.user u where $where");
if (!$res) {
    echo "query failed: ".$db->base_error()."\n";
    exit(1);
}
$n = (int)$res->fetch_object()->n;
if (!$n) {
    echo "unchanged\n";
    exit(0);
}
if (!$db->do_query("update DBNAME.user u set u.email_validated=1 where $where")) {
    echo "can't update: ".$db->base_error()."\n";
    exit(1);
}
echo "changed: $n accounts\n";
