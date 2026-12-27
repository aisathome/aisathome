<?php
// SPDX-License-Identifier: Apache-2.0
// Installed in the project's html/ops and run there by the deploy, as the project's user, once a moderator's BOINC
// user id is configured: gives that BOINC user (the maintainer's account) the forum flags "Volunteer
// moderator" and "Project administrator" (S_MODERATOR, S_ADMIN in html/inc/forum.inc), as the ops page
// manage_special_users.php does. Administrator is what lets the account start threads in News (is_dev_blog)
// and see reported posts. Other flags of that user and other users' flags are left alone; other special users
// are listed, so a second moderator does not go unnoticed. Prints "changed: ..." or "unchanged". CLI only.
//
//   php forum_moderator_aihome.php <BOINC user id>

$cli_only = true;
require_once("../inc/forum_db.inc");
require_once("../inc/forum.inc");
require_once("../inc/util_ops.inc");

$id = isset($argv[1]) ? (int)$argv[1] : 0;
if ($id <= 0 || (string)$id !== $argv[1]) {
    echo "usage: php forum_moderator_aihome.php <BOINC user id>\n";
    exit(2);
}

db_init();
$user = BoincUser::lookup_id($id);
if (!$user) {
    echo "no BOINC user $id\n";
    exit(1);
}
BoincForumPrefs::lookup($user);   // makes the user's forum_preferences row when it is missing
$flags = str_pad((string)$user->prefs->special_user, S_NFLAGS, "0");
$want = $flags;
$want[S_MODERATOR] = "1";
$want[S_ADMIN] = "1";
if ($want !== $flags) {
    BoincDb::get()->do_query(sprintf(
        "update forum_preferences set special_user='%s' where userid=%d", $want, $user->id
    ));
    echo "changed: user $id special_user $flags -> $want\n";
} else {
    echo "unchanged\n";
}

$others = BoincDb::get()->enum_general("StdClass",
    "select userid, special_user from forum_preferences where special_user like '%1%' and userid<>$id"
);
foreach ($others as $o) {
    echo "note: user $o->userid also has special flags $o->special_user\n";
}
?>
