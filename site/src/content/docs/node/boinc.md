---
title: Run AIs@home in BOINC
description: "AIs@home is a BOINC project: attach https://boinc.aisathome.org/aisathome/ in BOINC Manager and your NVIDIA or AMD GPU (16 GB+) runs Qwen3.8 27B for science."
head:
  - tag: title
    content: "AIs@home BOINC project: run an open LLM on your GPU in BOINC"
---

AIs@home is also a **BOINC project**, in **alpha, and anyone can join**. Attach it like any other
project and it shares your GPU with the rest.

## How to join

1. **Add the project.** In BOINC Manager choose **Add project** (in the Tools menu of the advanced
   view) and enter

   ```text
   https://boinc.aisathome.org/aisathome/
   ```

2. **Make an account.** Read the terms of use, agree, choose **No, new user**, and give your email
   address and a password. Use the same email address as on your other BOINC projects, so your
   credit combines across projects.
3. **Let it use the GPU.** BOINC's default settings run GPU work only while you are not using the
   computer. The project's [requirements](https://boinc.aisathome.org/aisathome/about.php) say how
   to change that, and list the driver versions.

Or start on aisathome.org: sign in on your [account page](/account), choose **Run on BOINC**, and
attach with the line it shows. Either way you end with an account on the BOINC project and the
same credit. Without a desktop, `boinccmd` works too:
[how to join](https://boinc.aisathome.org/aisathome/about.php).

## What a task does

A BOINC task (the BOINC site calls it a **pilot**) loads the open-weight model Qwen3.8 27B on your
GPU, connects outward to the AIs@home gateway and answers the requests the gateway sends it. It
serves for about 4 hours: after 4 hours it takes no new request and lets the ones in flight
finish, for up to 10 minutes. It also ends after 30 minutes with no request, or within seconds
when BOINC suspends it, so your other projects get the GPU back.

- **Science only by default.** Today the work is [prove2me](/science/prove2me/): the model writes
  Lean 4 proofs of lemmas from research papers, and Lean checks every proof by machine. Only the
  model runs on your computer; Lean and the agent run on the project's servers. Tasks answer
  people's chats only if you switch that on on your [account page](/account), and chats are
  hardened, not confidential.
- **No open ports.** The task only connects outward.
- **Credit in BOINC's unit,** granted 6 hours after a task ends, for the answers it served:
  [credit for BOINC crunchers](/node/credit/#boinc-crunchers). Recognition, not money; there is
  no token.

## What you need

<div class="need-table">

| Your card | In BOINC | Good to know |
|---|---|---|
| **NVIDIA, 24 GB or more**<br/>RTX 3090, 4090, 5090 class | Yes | The model at 4 bits, with long context |
| **NVIDIA, 16 GB**<br/>RTX 4080, 5070 Ti class | Yes | The model at 3 bits, with about 80,000 tokens of context. The slowest card that passes is the RTX 5060 Ti |
| **Older NVIDIA, 16 GB or more**<br/>Tesla V100, TITAN RTX, Quadro RTX, A100 | New, Linux only | Not on Windows so far |
| **AMD, 16 GB or more** | New | Since app version 1.13, in BOINC only, on Linux and Windows; the first card to pass the speed test was a Radeon Pro VII on Linux. The model runs through Vulkan, and BOINC must find the card, which it does through OpenCL. Several AMD cards in one machine run tasks only when they are identical (the same model and memory); integrated graphics do not count |
| **Under 16 GB, Intel, Apple** | No | The model does not fit, or the card is not supported yet. macOS is not supported yet |

</div>

- **Speed:** a card must pass a speed test once: at least 12 tokens a second after a 32,000-token
  prompt.
- **BOINC 7.20 or newer.** Older clients read every NVIDIA card as 4 GB and get no work. Ubuntu
  22.04's own package is too old: install a current release from boinc.berkeley.edu.
- **System:** 64-bit Linux (x86_64, glibc 2.34 or newer: Ubuntu 22.04, Debian 12 or newer) or
  64-bit Windows 10 or 11.
- **Disk:** the first task downloads the app (about 0.5 GB) and the model (about 14.3 GB for the
  24 GB tier, 13.1 GB for the 16 GB tier); leave about 17.5 GB free.

The project's own pages have the rest: [about the project](https://boinc.aisathome.org/aisathome/about.php)
(requirements, how to join, FAQ) and the
[rules and policies](https://boinc.aisathome.org/aisathome/info.php).

## Help and message boards

The project's [message boards](https://boinc.aisathome.org/aisathome/forum_index.php) are the place for help with a task or a card, and for
comparing credit, speed and settings; outages and new app versions are announced there under News.
They are on the BOINC site, and posting needs your account on the BOINC project. The other places
to talk are on the [community page](/community/).

## BOINC or the standalone node

The same model and the same network, through two pieces of software. You need only one.

| | In BOINC | The standalone node |
|---|---|---|
| Software | the BOINC client (7.20 or newer) you may already run | the AIs@home node: [one command on Linux](/node/install/) or [an installer on Windows](/node/windows/) |
| System | 64-bit Linux (glibc 2.34+) or Windows 10/11 | Linux (x86_64, systemd, glibc 2.35+) or Windows 10/11 |
| GPU | NVIDIA, 16 GB or more; AMD, 16 GB or more (new) | NVIDIA, 16 GB or more |
| When it runs | tasks of about 4 hours, when BOINC schedules them; shares the GPU with your other projects | while the node runs, until you stop it |
| Account | a BOINC account on the project | none to start (science only); link one for chats and credit |
| Credit | BOINC credit with a cross-project id, also counted on this site | this site's credit, no cross-project id |
| Status | alpha | early experiment |

Already run the standalone node and BOINC on one GPU? Let BOINC step aside while the node serves:
[Running BOINC on the same GPU](/node/operate/#running-boinc-on-the-same-gpu).

How the BOINC application was built, and what was measured: [dev log #6](/devlog/6-local-llm-inference-set-up-in-boinc/).
