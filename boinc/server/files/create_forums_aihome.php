<?php
// SPDX-License-Identifier: LGPL-3.0-or-later
// Installed in the project's html/ops and run there by the deploy, as the project's user, while the message boards
// are on. A modified copy of BOINC's html/ops/create_forums.php (server release 1.6.3; BOINC is Copyright University
// of California, LGPL-3.0-or-later), without its die() and with our three boards:
//   - News (is_dev_blog: only project administrators start threads; stock notices.php puts its threads into
//     every client's notices) and Number crunching, in the category without a heading;
//   - Problems and questions, in a help-desk category (people without credit may post only there, stock
//     NEED_CREDIT_TO_POST_EXCEPT_HELP).
// Idempotent: a category or board that exists (looked up by name, as the stock script does; the database has
// unique keys on both) is left alone, apart from its order, description and is_dev_blog, which are set to the
// values here. Boards that are not listed here are never touched. Prints one line per change, or "unchanged".
// CLI only.

$cli_only = true;
require_once("../inc/forum_db.inc");
require_once("../inc/util_ops.inc");

$BOARDS = [
    // [category order, category name, help desk, [[board order, title, description, is_dev_blog], ...]]
    [0, "", 0, [
        [0, "News", "News from AIs@home: new app versions, outages, changes announced in advance", 1],
        [1, "Number crunching", "Credit, performance, GPUs and settings", 0],
    ]],
    [1, "Help", 1, [
        [0, "Problems and questions", "Attaching, tasks that fail, anything that does not work", 0],
    ]],
];

function q($s) {
    return BoincDb::escape_string($s);
}

db_init();
$db = BoincDb::get();
$changes = [];

foreach ($BOARDS as [$corder, $cname, $helpdesk, $forums]) {
    $cat = BoincCategory::lookup(sprintf("name='%s' and is_helpdesk=%d", q($cname), $helpdesk));
    if (!$cat) {
        $ok = $db->insert("category", sprintf(
            "(orderID, lang, name, is_helpdesk) values (%d, 1, '%s', %d)", $corder, q($cname), $helpdesk
        ));
        $cat = $ok ? BoincCategory::lookup_id($db->insert_id()) : null;
        if (!$cat) {
            echo "can't create category '$cname': ".$db->base_error()."\n";
            exit(1);
        }
        $changes[] = "created category '$cname'";
    } else if ((int)$cat->orderID != $corder) {
        $db->do_query(sprintf("update category set orderID=%d where id=%d", $corder, $cat->id));
        $changes[] = "category '$cname': order $corder";
    }
    foreach ($forums as [$order, $title, $desc, $devblog]) {
        $forum = BoincForum::lookup(sprintf("parent_type=0 and category=%d and title='%s'", $cat->id, q($title)));
        if (!$forum) {
            $id = BoincForum::insert(sprintf(
                "(category, orderID, title, description, is_dev_blog) values (%d, %d, '%s', '%s', %d)",
                $cat->id, $order, q($title), q($desc), $devblog
            ));
            if (!$id) {
                echo "can't create board '$title': ".$db->base_error()."\n";
                exit(1);
            }
            $changes[] = "created board '$title'";
        } else if ((int)$forum->orderID != $order || $forum->description != $desc || (int)$forum->is_dev_blog != $devblog) {
            $forum->update(sprintf("orderID=%d, description='%s', is_dev_blog=%d", $order, q($desc), $devblog));
            $changes[] = "board '$title': order, description, is_dev_blog";
        }
    }
}

echo $changes ? implode("\n", $changes)."\n" : "unchanged\n";
?>
