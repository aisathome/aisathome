---
title: Run AIs@home in BOINC
description: "AIs@home is a BOINC project: attach https://boinc.aisathome.org/aisathome/ in BOINC Manager and your NVIDIA or AMD GPU (16 GB+) runs Qwen3.8 27B for science."
head:
  - tag: title
    content: "AIs@home BOINC project: run an open LLM on your GPU in BOINC"
---

AIs@home is also a **BOINC project**. If you already run BOINC, attach the project URL

```text
https://boinc.aisathome.org/aisathome/
```

in BOINC Manager (**Add project**) and your GPU gets AIs@home tasks next to your other
projects. The project is in **alpha, and anyone can join**. Its own pages have the details:
[about the project](https://boinc.aisathome.org/aisathome/about.php) (requirements, how to join,
FAQ) and the [rules and policies](https://boinc.aisathome.org/aisathome/info.php).

## What a task does

A task is a **pilot**: it loads the open-weight model Qwen3.8 27B on your GPU, connects outward to
the AIs@home gateway and answers the requests the gateway sends it. It ends after 4 hours, after 30
minutes with no request, or within seconds when BOINC suspends it, so your other projects get the
GPU back.

- **Science only by default.** Today the work is [prove2me](/science/prove2me/): the model writes
  Lean 4 proofs of lemmas from research papers, and Lean checks every proof by machine. Only the
  model runs on your computer; Lean and the agent run on the project's servers. Pilots answer
  people's chats only if you switch that on on your [account page](/account), and chats are
  hardened, not confidential.
- **No open ports.** The task only connects outward.
- **Credit in BOINC's unit,** granted 6 hours after a task ends, for the answers it served:
  [credit for BOINC crunchers](/node/credit/#boinc-crunchers). Recognition, not money; there is
  no token.

## What you need

- An **NVIDIA GPU with 16 GB or more** (RTX 30, 40 or 50 series class). 24 GB cards run the model
  at 4 bits with long context; 16 GB cards at 3 bits with about 80,000 tokens of context. A card
  must pass a speed test once: at least 12 tokens a second after a 32,000-token prompt.
- **64-bit Linux** (x86_64, glibc 2.34 or newer: Ubuntu 22.04, Debian 12 or newer) **or 64-bit
  Windows 10 or 11.** Intel and Apple GPUs and macOS are not supported yet.
- **AMD cards with 16 GB or more: new**, since app version 1.13, in BOINC only. The model runs
  through Vulkan, and BOINC must find the card, which it does through OpenCL. One card has passed
  the speed test so far, a Radeon Pro VII on Linux. None has passed on Windows yet: the one card
  measured there was far below the floor, with part of the model in system RAM while other
  programs held memory on the card. A machine with several AMD cards runs tasks only when they are
  identical (the same model and memory); integrated graphics do not count.
- **BOINC 7.20 or newer.** Older clients read every NVIDIA card as 4 GB and get no work. Ubuntu
  22.04's own package is too old: install a current release from boinc.berkeley.edu.
- **Disk:** the first task downloads the app (about 0.5 GB) and the model (about 14.3 GB for the
  24 GB tier, 13.1 GB for the 16 GB tier); leave about 17.5 GB free.

BOINC's default settings run GPU work only while you are not using the computer. The project's
[requirements](https://boinc.aisathome.org/aisathome/about.php) say how to change that, and list
the driver versions.

## How to join

1. In BOINC Manager choose **Add project** (in the Tools menu of the advanced view) and enter
   `https://boinc.aisathome.org/aisathome/`.
2. Read the terms of use, agree, choose **No, new user**, and give your email address and a
   password. Use the same email address as on your other BOINC projects, so your credit combines
   across projects.

Or start on aisathome.org: sign in on your [account page](/account), choose **Run on BOINC**, and
attach with the line it shows. Either way you end with an account on the BOINC project and the
same credit. Without a desktop, `boinccmd` works too:
[how to join](https://boinc.aisathome.org/aisathome/about.php).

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
| When it runs | tasks of up to 4 hours, when BOINC schedules them; shares the GPU with your other projects | while the node runs, until you stop it |
| Account | a BOINC account on the project | none to start (science only); link one for chats and credit |
| Credit | BOINC credit with a cross-project id, also counted on this site | this site's credit, no cross-project id |
| Status | alpha | early experiment |

Already run the standalone node and BOINC on one GPU? Let BOINC step aside while the node serves:
[Running BOINC on the same GPU](/node/operate/#running-boinc-on-the-same-gpu).

How the BOINC application was built, and what was measured: [dev log #6](/devlog/6-local-llm-inference-set-up-in-boinc/).
