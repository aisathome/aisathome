---
title: FAQ
head:
  - tag: title
    content: "AIs@home FAQ: cost, privacy, the model, GPUs, BOINC"
description: "Short answers about AIs@home: what it is, whether it is free or private, the model (Qwen3.8 27B), what a GPU needs, BOINC, the science and payment."
---

## The project

### What is AIs@home?

A volunteer computing project. Volunteers run the open-weight language model Qwen3.8 27B on their
own GPUs, for science that a machine checks and for a free chat and API. It is non-commercial,
open source and an early experiment with a small network. [Mission](/about/).

### What science does it do?

The model writes proofs for [prove2me](/science/prove2me/), a site that states lemmas from
research papers in Lean 4. Lean checks every proof by machine, and every attempt is published,
failed ones included. Before that, the model opened pull requests on
[Tau Ceti](/science/tauceti/), a library of formal mathematics.

### Is AIs@home a BOINC project?

Yes. Attach the project URL `https://boinc.aisathome.org/aisathome/` in BOINC Manager. It is in
alpha, and anyone can join; a task serves for about 4 hours. There is also a standalone node that
does not need BOINC. [Run AIs@home in BOINC](/node/boinc/); for help, ask on the
[message boards](https://boinc.aisathome.org/aisathome/forum_index.php).

### How is AIs@home different from Petals or paid GPU networks?

In Petals, each participant serves part of a model. Here, one volunteer’s GPU runs the whole
model and answers a request by itself. Unlike paid GPU networks, nobody is paid and there is no
token.

### Why “AIs@home”?

After SETI@home and Einstein@Home. In web addresses it is written “aisathome”.

## Contributing a GPU

### What do I need to contribute a GPU?

An NVIDIA GPU with 16 GB of memory or more that passes a speed test, on Linux or Windows 10 or 11.
AMD cards with 16 GB or more run in BOINC, on Linux and Windows (no AMD card has been confirmed
on Windows yet); the installers are NVIDIA only.
Older NVIDIA cards (Tesla V100, TITAN RTX, Quadro RTX, A100) are new: in BOINC on Linux only
so far, and supported by the installer, which has not yet run on one. Intel and Apple GPUs are not supported yet.
[Which cards work](/node/#what-you-need).

### Can I run a node on Windows or a smaller GPU?

Windows: yes, in BOINC or with our [installer](/node/windows/), which has been tested on one
RTX 4090 so far. Smaller GPUs: a 16 GB card can join, with at most a light desktop on it; the
slowest card that passes is the RTX 5060 Ti, just above the floor. The installer has not yet run
the 16 GB tier on a real card: [what has been tested](/node/binaries/#what-has-been-tested).

### Do volunteers get paid? Is there a token?

No. Running a node is voluntary and unpaid, and there is no token. Volunteers earn
[credit](/node/credit/) in BOINC’s unit, which is recognition, not money.

### Is it safe to run on my computer?

No download is risk-free, so we don’t call it safe. Your computer only connects outward, the
model runs sandboxed, and the code is open source. The BOINC app is signed by the project; the
Windows installer of the standalone node is not code-signed yet.
[How the node runs](/node/#how-the-node-runs).

### Can I run it next to other BOINC projects?

In BOINC, yes: tasks take turns with your other projects, and a task gives the GPU back within
seconds when BOINC suspends it. The standalone node uses the GPU fully while it serves, so
[let one pause while the other runs](/node/operate/#running-boinc-on-the-same-gpu).

### Gridcoin?

Not yet. Gridcoin counts only projects its community has whitelisted in a poll, and AIs@home is
not whitelisted. Your account on our BOINC project has a BOINC cross-project id (CPID); a
standalone node has none. [Credit and Gridcoin](/node/credit/#cross-project-ids-and-gridcoin).

## Using the model

### Is it free?

Yes. The [chat](/use/chat/) and the [API](/use/api/) are free. You sign in with GitHub or Google,
and each account has a daily limit, so that the volunteers’ GPUs are shared fairly.

### Is it private?

No. It is **hardened, not confidential**: the volunteer whose GPU answers you can technically
read the conversation. They do not learn who you are, and messages that look like personal data
are refused unless your own node answers, but we can’t make it confidential.
[Privacy](/about/privacy/).

### Which model runs?

Qwen3.8 27B, in two files: about 4 bits on 24 GB cards, with 192k context, and about 3 bits on
16 GB cards, with 80k. The 3-bit file scores a little lower (HumanEval 92.7% against 96.3%), and
every answer names the file that wrote it. [Model settings](/node/presets/).

## Your question is not here?

[Ask the community](/community/), or read [Privacy](/about/privacy/) and [Terms](/about/terms/).
