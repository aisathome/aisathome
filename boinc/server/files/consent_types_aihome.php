<?php
// SPDX-License-Identifier: Apache-2.0
// Installed in the project's html/ops and run there by every deploy, as the project's user: sets
// the stock consent types (consent_type rows, db/content.sql at server release 1.6.3) to ours, as the ops page
// manage_consent_types.php would by hand:
//   - ENROLL on: the terms of use (project.inc's TERMSOFUSE_FILE, the project's terms_of_use.txt) are shown at web
//     sign-up with BOINC's own "Do you agree to the terms of use above?" box, sign-up refuses without it, and the
//     consent is recorded in the consent table (html/inc/account.inc, user_util.inc, create_account_action.php).
//     A BOINC client that shows the terms when it creates an account (get_project_config.php hands them out) has
//     its consent recorded the same way (create_account.php).
//   - STATSEXPORT off: the statistics exports hold every user, not only those who opt in.
// Stock code only, no change to BOINC's files. ENROLL is switched on only while the terms file is there and not
// empty: without it BOINC would ask for consent to nothing. A missing row is an error (nothing is inserted).
// Idempotent; prints one line per change, or "unchanged". CLI only.

$cli_only = true;
require_once("../inc/boinc_db.inc");
require_once("../inc/consent.inc");
require_once("../inc/util_ops.inc");

$WANT = ["ENROLL" => 1, "STATSEXPORT" => 0];

db_init();
if ($WANT["ENROLL"] && !(check_termsofuse() && trim(file_get_contents(TERMSOFUSE_FILE)) !== "")) {
    echo "the terms of use file (".TERMSOFUSE_FILE." from html/ops) is missing or empty: ENROLL stays as it is\n";
    exit(1);
}
$changes = [];
foreach ($WANT as $name => $enabled) {
    $ct = BoincConsentType::lookup(sprintf("shortname='%s'", BoincDb::escape_string($name)));
    if (!$ct) {
        echo "no consent type $name (BOINC's db/content.sql makes it)\n";
        exit(1);
    }
    if ((int)$ct->enabled !== $enabled) {
        if (!BoincConsentType::update(sprintf("enabled=%d where id=%d", $enabled, $ct->id))) {
            echo "can't set consent type $name: ".BoincDb::get()->base_error()."\n";
            exit(1);
        }
        $changes[] = "changed: consent type $name enabled $ct->enabled -> $enabled";
    }
}
echo $changes ? implode("\n", $changes)."\n" : "unchanged\n";
?>
