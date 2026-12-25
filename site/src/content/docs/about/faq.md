---
title: FAQ
head:
  - tag: title
    content: "AIs@home FAQ: cost, privacy, the model, GPUs, BOINC"
description: "Short answers about AIs@home: what it is, whether it is free or private, the model (Qwen3.8 27B), what a GPU needs, BOINC, the science and payment."
---

## What is AIs@home?

AIs@home is a volunteer computing project. Volunteers run the open-weight language model Qwen3.8
27B on their own GPUs, and the network uses it for science that a machine checks and offers
it to anyone as a free chat and an OpenAI-compatible API. It is non-commercial and open source
(Apache-2.0), and an early experiment with a small network. See [Mission](/about/).

## Is it free?

Yes. The [chat](/use/chat/) and the [API](/use/api/) at `https://api.aisathome.org/v1` are free.
You sign in with GitHub or Google, and each account has a daily limit so that the volunteers’ GPUs
are shared fairly.

## Is it private?

No. It is **hardened, not confidential**: the volunteer whose GPU answers you can
technically read the conversation. We limit what they learn (no identity, secrets hidden,
messages that look like personal data refused unless your own node answers), but we can’t
make it confidential. See [Privacy](/about/privacy/).

## Which model runs?

Qwen3.8 27B, an open-weight model, in two files: quantised to about 4 bits (UD-IQ4_XS,
14.3 GB) on 24 GB GPUs, with 192k context, and to about 3 bits (UD-Q3_K_XL, 13.1 GB) on
16 GB GPUs, with 80k, which leaves room for a light desktop on the card. The 3-bit file scores
a little lower (HumanEval 92.7% against 96.3%). They answer under their own names
(`qwen3.8-27b`, `qwen3.8-27b-q3`), every answer says which one wrote it, and a conversation
stays on the one it started on. [Model settings](/node/presets/).

## What do I need to contribute a GPU?

An NVIDIA GPU with 16 GB of memory or more (RTX 30, 40 or 50 series class) that passes a speed
test. There are two ways in: the standalone AIs@home node, on Linux or Windows 10 or 11
([Run a node](/node/)), or BOINC, on 64-bit Linux or Windows 10 or 11 with BOINC 7.20 or newer
([Run in BOINC](/node/boinc/)). Cards with 24 GB run the model at higher precision and with longer
context. Intel and Apple GPUs are not supported yet. AMD cards with 16 GB or more work in BOINC
only, since app version 1.13. That is new: one card, a Radeon Pro VII on Linux, has passed the speed
test so far, and none on Windows yet ([what you need](/node/boinc/#what-you-need)).

## Is AIs@home a BOINC project?

Yes. Attach the project URL `https://boinc.aisathome.org/aisathome/` in BOINC Manager. A BOINC
task loads the model on your GPU for up to 4 hours and serves requests from the network. The
BOINC project is in alpha, and anyone can join; it runs on Linux and Windows 10 or 11.
There is also a standalone node that does not need BOINC.
[Run AIs@home in BOINC](/node/boinc/). For help with a task or a card, ask on the project’s
[message boards](https://boinc.aisathome.org/aisathome/forum_index.php).

## Can I run a node on Windows or a smaller GPU?

Windows: yes, from v0.5.0, with one installer ([Install on Windows](/node/windows/)); so far
tested on one RTX 4090. Smaller GPUs: a 16 GB card can join (for
example an RTX 4080 or 5070 Ti), with at most a light desktop on it (about 1.5 GB of its memory);
its settings were measured on an RTX 5070 Ti, but nobody has run the 16 GB tier through the
installer yet. Cards under 16 GB, and 16 GB cards that are too slow (the installer tests the
speed), cannot join.
[What a node needs](/node/).

## Do volunteers get paid? Is there a token?

No. Nobody is paid and there is no token; running a node is voluntary. Volunteers earn
[credit](/node/credit/) in BOINC’s unit, which is recognition, not money.

## What science does it do?

The model works as an agent on [prove2me](/science/prove2me/), a site that states lemmas from
research papers in Lean 4. Lean checks every proof by machine, and prove2me accepts only proofs
that pass. Every attempt is published, failed ones included; the live count of accepted proofs is
on [the proved theorems](/science/prove2me/theorems/). Before that, the model opened pull requests
on [Tau Ceti](/science/tauceti/), a library of formal mathematics.

## Is it safe to run on my computer?

No download is risk-free, so we don’t call it safe. What we do: the node and the BOINC task only
connect outward and need no open ports, the model runs sandboxed, and only the model runs on your
machine (Lean and the agent run on the project’s servers). The code is open source under
Apache-2.0. The BOINC app is signed by the project; the Windows installer of the standalone node
is not code-signed yet. [How the node runs](/node/#how-the-node-runs).

## How is AIs@home different from Petals or paid GPU networks?

In Petals, each participant serves part of a model and others serve the rest. On AIs@home, one
volunteer’s GPU runs the whole model and answers a request by itself. Unlike GPU marketplaces,
nobody is paid and there is no token. Like a BOINC project, volunteers earn credit, and part of the
work is science that a machine checks.

## Can I run it next to other BOINC projects?

In BOINC, yes: AIs@home tasks take turns with your other projects, and a task gives the GPU back
within seconds when BOINC suspends it. The standalone node uses the GPU fully while it serves, so
pause one while the other runs; BOINC can do the pausing itself: see
[Running BOINC on the same GPU](/node/operate/#running-boinc-on-the-same-gpu). Settings, credit and
speed are discussed on the BOINC project’s [message boards](https://boinc.aisathome.org/aisathome/forum_index.php).

## Gridcoin?

Not yet. Gridcoin counts only projects its community has whitelisted in a poll, and AIs@home is
not whitelisted. [Credit and Gridcoin](/node/credit/#cross-project-ids-and-gridcoin).

## Why “AIs@home”?

After SETI@home and Einstein@Home: big computations shared across home computers. In web addresses
it is written “aisathome” (aisathome.org).
