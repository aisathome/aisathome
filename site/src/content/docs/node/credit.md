---
title: Credit
head:
  - tag: title
    content: "BOINC credit for GPU inference: how AIs@home counts it"
description: "How AIs@home counts credit for the GPU time a node or BOINC task gives, in BOINC's unit, what credit is not, and answers for BOINC crunchers."
---

Your node earns **credit** for the answers it computes for other people. Credit is
recognition: a number on the [network page](/network/) and in statistics files in the
format BOINC projects use. **It is not money**, there is no token, and it cannot be
exchanged for anything. AIs@home is not affiliated with or endorsed by BOINC or any BOINC
project; we only use the same unit and file format.

## How much

Credit follows the **GPU time** a node gives. It is anchored to BOINC's unit, the
cobblestone (1/200 of a day on a computer doing one billion operations a second): generating
one token of the 27-billion-parameter model takes about 54 billion operations, which is
0.125 credit.

| Per token | Credit | Why |
|---|---:|---|
| Output (generated) | 0.125 | Generating is what keeps a GPU busy: one token at a time |
| New prompt | 0.0125 | Reading a prompt goes about ten times as fast per token or more |
| Cached prompt | 0.00125 | Your node just read it for the same person and keeps it in memory |

These are the base rates. The network multiplies a model's credit by its **credit factor**:
2 for the Qwen models, 1.94 for the 24 GB and 16 GB Muse tiers and 1.16 for the 12 GB Muse
tier. When a factor changes, it applies to answers from then on; credit already granted stays
as it is.

A node that generates one answer at a time without a pause earns about its tokens a second ×
86,400 × 0.125 × the model's factor in a day, plus its prompts: an RTX 3090 writing about 46
tokens a second at factor 1 would earn roughly 500,000. Real nodes earn far less: they wait
for requests most of the time.

Credit is not comparable between projects; BOINC says the same about its own projects.

## Who counts it

For most models the **gateway** counts every token itself, with the model's own tokenizer:
the prompt it sent your node and the answer it passed on. For models whose tokenizer the
gateway does not have (Muse-Glimmer), it takes the node's own count, but never more than one
and a half times its own estimate, plus a few tokens for the model's chat template (256 on the
prompt, 32 on the answer). A prompt counts as cached up to the part your node served
the same person within the last ten minutes; the node's own claim about its cache is ignored.

Credit is for what reached the person who asked: **no credit if no value is delivered.**

- An answer the person received in full earns credit for its prompt and all of its output.
- An answer cut off on their side (they stopped it, or their connection dropped) earns
  credit for its prompt and for the output that reached them, not for the rest.
- If nothing reached them, it earns nothing, not even for the prompt: an answer they left
  before its first token, or a whole (not streamed) answer that could not be delivered.

No credit for:

- answers to your own account (your own chats and API keys on your own node);
- answers that failed, or that a safety check stopped.

## Today, total and recent average

Your [account page](/account) shows credit for today (UTC), in total, and the **recent
average**: BOINC's formula, credit per day with a half-life of one week. It follows the
rate your node earns at, and fades when the node is off.

## Public or anonymous

You are **anonymous by default**: your credit counts in the totals only, and nobody sees
your name or an id. To appear on the leaderboard and in the statistics files, set a
**username** on your account page. Setting it is your consent to show it publicly with your
credit, and as the name of your nodes on the proof pages ("served by"); clear it to disappear
again from the next update. Usernames are unique, 3 to 32
characters, and cannot be web addresses.

## Statistics files

The gateway publishes credit in BOINC's statistics format (the files BOINC's `db_dump`
writes) at [`/stats/`](/stats/): `tables.xml`, `user.gz` (volunteers with a username),
`host.gz` (their nodes and BOINC computers, by number) and `team.gz` (no teams yet). They are rebuilt at most once
an hour. BOINC statistics sites could read them; none does yet.

## Cross-project ids and Gridcoin

- **BOINC crunchers have a CPID.** Your account on our BOINC project has a BOINC cross-project
  id (CPID), as on any BOINC project, and the project's statistics files include it. The
  BOINC client links it with your other projects that use the same email address, so
  statistics sites can add up your credit. With a made-up nomail address it is ours only.
- **Standalone nodes have none.** A node you install yourself, outside BOINC, earns credit in
  this site's ledger, and its [statistics files](#statistics-files) have no CPIDs. A typed-in
  CPID proves nothing, so we don't take one.
- **Gridcoin later, after a whitelist vote.** Gridcoin counts only projects its community has
  whitelisted in a poll, and a project needs weeks of steady credit first. AIs@home is not
  whitelisted.

## Checks of answers

Credit is for work the gateway saw pass through. Some of it is also checked:

- **Replay checks** (since v0.9.0). The gateway sends some science requests a node already
  answered again, to other volunteers' nodes with the same model, and compares the first
  32 tokens of the two answers by their probabilities. The results feed the node's model-check
  verdict. People's chats and API requests are never replayed, and the checked node gets no
  extra request.
- **Withholding is off by default.** The checks observe and record. Only once withholding is
  switched on does a node that fails lose credit and get held (see
  [held hosts](#held-hosts-and-withheld-credit)).

Credit is still not proof that an answer was right. Like any leaderboard, it can be gamed, for
example with a second account; that is one reason it stays recognition only.

## BOINC crunchers

On our [BOINC project](/node/boinc/), a task is a **pilot**: it runs the model on your GPU for about 4 hours
and answers requests from the network. Credit works as above, with a few differences.

### Why does a task show 0 credit?

A pilot earns credit only for answers it served that were delivered. When there is no work
for it, it waits and earns nothing. After **30 minutes with no request** it ends by itself, so
BOINC can run your other projects. Such a task is valid, with 0 credit.

A task also shows no credit while it waits for validation: credit becomes final **6 hours
after the pilot ends**, and BOINC grants it then.

### What if my computer never reports a task?

If your computer goes away before the BOINC client reports a task (it crashes, you reboot it
into another system, or you detach from the project), BOINC shows the task as "Timed out - no
response" (or "Abandoned") once its deadline passes, two days after it was sent. If the pilot
served answers before that, you still get its credit: shortly after the deadline, the project
grants the gateway's final number for it to the BOINC computer and account it ran on, once, and
the task shows that credit as granted. A task that served nothing, or whose credit was withheld,
gets nothing. BOINC still lowers the computer's daily task limit for the missed deadline, as it
does for any task not reported in time.

### What if a task fails or I abort it?

If a task crashes, or you abort it, after its pilot served answers, BOINC shows it as "Error
while computing" or "Aborted". You still get the credit for what it served: once that credit is
final, the project grants the gateway's final number for it to the BOINC computer and account it
ran on, once, and the task shows that credit as granted while it keeps its error status. A task
that served nothing, or whose credit was withheld, gets nothing. BOINC still counts the error
against the computer's daily task limit, as it does for any failed task.

### Is BOINC credit the same as the site's credit?

Same formula, same count: the gateway meters a pilot's answers exactly as a node's, into the
pilot's own record. When it is final, the validator grants exactly the gateway's number to your
BOINC host; BOINC computes none of its own. A task gets at most 600,000.

You see it in BOINC Manager, on the BOINC project's pages and on BOINC statistics sites. If
you linked your BOINC account on your [account page](/account), **Your nodes** lists each
computer, and its Details each BOINC task's credit and whether it is final.

### Does BOINC credit count on this site?

Yes, once it is final. Within a minute or two, the same number is added once to this site's
credit: your account's today and total, the totals on the [network page](/network/), and, if you
set a username, the leaderboard. The [statistics files](#statistics-files) have it at their next
hourly rebuild. It counts once: a
pilot's answers never also count as a node's. Credit that was withheld adds nothing.

- **Not linked yet?** Your pilots' credit counts in the anonymous totals. When you link or claim
  your BOINC account on your account page, it moves to your account.
- **Your BOINC computers** appear in `host.gz` as hosts of your account, one per BOINC computer,
  with this site's own number, not BOINC's host id.
- **Counted when final.** It counts on the day it becomes final, like BOINC's credit on the day
  a task is validated.
- **The site and BOINC count the same work.** BOINC grants a pilot's credit for a task that came
  back successfully, that your computer never reported
  ([above](#what-if-my-computer-never-reports-a-task)), or that failed or was aborted after it
  served answers ([above](#what-if-a-task-fails-or-i-abort-it)). The two can still differ for a
  while: BOINC grants a little after the credit is final here, and a task whose deadline passed
  more than 14 days ago is no longer granted in BOINC.

### What runs on my machine?

- **A card big enough for the model.** The 24 GB tier needs a 24 GB card (18,500 MiB free);
  the 16 GB tier a 16 GB card (14,300 MiB free). The model is Qwen3.8 27B.
- **About 15 GB to download, once.** The first task on a machine downloads the app (about
  0.5 GB) and the model from Hugging Face: about 14.3 GB for the 24 GB tier, about 13.1 GB for
  the 16 GB tier. While it downloads, the task can look stuck for 5 to 30 minutes, depending on
  your connection. BOINC keeps the files, so later tasks start in about a minute. A 24 GB card
  can also get 16 GB tier tasks; the first of those downloads that tier's model too.
- **Disk:** BOINC lets a task use up to about 17.5 GB, so leave that much free for it.
- **A checked model file.** Before the engine starts, the pilot checks the file against its
  pinned SHA-256. Any other file ends the task.
- **A new enough NVIDIA driver** for your card, before the model loads. On Windows, cards older
  than the RTX 30 series need 551.78 or newer. Below it the task says which driver it found and
  which it needs, and is postponed for 6 hours: update the driver and restart the computer.
- **A speed test** before it first serves on a card: at least 12 tokens a second after a
  32,000-token prompt. A pass is remembered for 7 days. A card below that is not tested again for
  6 hours. On Linux, BOINC shows its task as postponed meanwhile, with the reason. We cancel a
  postponed task after about 2 hours, and BOINC may then fetch another, which is postponed too.
  A cancelled task does not lower the number of tasks your computer may get.
- **Enough free GPU memory when the model loads.** If the engine runs out of the card's memory
  while it loads the model, the task is postponed for an hour, so that you can close the programs
  that use it (a game, a browser, another GPU task). On an NVIDIA card it says how much memory they
  hold.
- **A confined engine.** On Linux, where the kernel has Landlock (Linux 5.13 and later), the
  engine can read only its own program, the system's libraries, the model and the GPU's device
  files, and write only a scratch folder: not your files, nor the BOINC client's folder with your
  account keys. On Windows it runs at low integrity: it can write no file outside its scratch
  folder and cannot read the BOINC client's files with your account keys. The pilot runs on **Linux and Windows 10 or 11**.
- **It gives the GPU back.** It quits within seconds when BOINC suspends it (your activity,
  under your BOINC preferences, or a suspend), when another project's deadline needs the GPU,
  and at its 4-hour limit. When it is idle, it lets BOINC switch to your other projects.
- **Science only by default.** Pilots serve the network's science work. They serve chat only
  if you switch it on on your account page.

### How much per hour, and how does it compare?

Credit follows the work done: the tokens your GPU generated and read for delivered answers,
not the hours it ran. The RTX 3090 example [above](#how-much) is one card writing one answer
at a time without a pause; a real pilot's rate depends on how much work it gets, and one that
waits for requests earns less. Two identical cards can earn different amounts, because work
goes where there is capacity at that moment.

Don't compare it with other projects' credit per hour: BOINC says credit is not comparable
between projects, and the same holds here.

### Held hosts and withheld credit

When a safety check stops one of a pilot's answers, or the model check fails it while
withholding is on, the pilot is **held**:

- **Its credit is withheld.** In BOINC the task is marked **invalid**, with nothing granted.
  An invalid task counts against the host in BOINC, as on any project.
- **The host is held too**, for 72 hours by default. Its other running pilots end. Tasks BOINC
  sends it meanwhile cannot connect, end without serving and are invalid as well.
- **Your account page says so** if your BOINC account is linked: which host is held, until
  when, and why, in plain words.

A hold is not a ban: a person looks, and a false alarm is cleared. If you think it is a
mistake, write to contact@aisathome.org with your BOINC user id and the computer or task.
Bans are decided by a person, never by a machine alone, and can be appealed within 30 days;
the BOINC project's
[terms of use](https://boinc.aisathome.org/aisathome/info.php#terms-of-use) say how, and the
[terms](/about/terms/) say what leads to one.
